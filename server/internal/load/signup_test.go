package load

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

// signupSUT records each signup request body and mints a unique token per call so
// a test can assert each index provisioned a distinct account.
type signupSUT struct {
	mu     sync.Mutex
	bodies []string
	n      int64
}

func newSignupSUT() (*httptest.Server, *signupSUT) {
	rec := &signupSUT{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(b)
		rec.mu.Lock()
		rec.bodies = append(rec.bodies, string(b))
		rec.mu.Unlock()
		n := atomic.AddInt64(&rec.n, 1)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"accessToken": "tok-" + strconv.FormatInt(n, 10),
			"id":          "acct-" + strconv.FormatInt(n, 10),
		})
	}))
	return srv, rec
}

// signupFlowFixture is a one-step compiled signup flow that captures the token and
// subject from the response.
func signupFlowFixture() SignupFlow {
	return SignupFlow{
		Graph: domain.ScenarioGraph{
			ID:    "signup",
			Nodes: []domain.Node{{ID: "register", APITemplateID: "t_register"}},
		},
		Templates: map[domain.ID]domain.APITemplate{
			"t_register": {
				Method:          "POST",
				Path:            "/signup",
				PayloadTemplate: `{"name":"{{.userIndex}} is {{.visitor}}"}`,
				Extract:         map[string]string{"token": "accessToken", "uid": "id"},
			},
		},
		Start:      "register",
		TokenVar:   "token",
		SubjectVar: "uid",
	}
}

// TestNewSignupRunnerProvisionsCredential walks the signup flow once and confirms
// the captured token becomes the credential's secret and the captured subject its
// (non-sensitive) subject.
func TestNewSignupRunnerProvisionsCredential(t *testing.T) {
	sut, _ := newSignupSUT()
	defer sut.Close()

	r := NewRunner(NewRESTAdapter(2*time.Second), sut.URL, signupFlowFixture().Templates)
	signup, err := NewSignupRunner(r, signupFlowFixture(), 1)
	if err != nil {
		t.Fatalf("new signup runner: %v", err)
	}
	cred, err := signup(context.Background(), 0)
	if err != nil {
		t.Fatalf("signup: %v", err)
	}
	if cred.Secret != "tok-1" {
		t.Errorf("secret = %q, want tok-1", cred.Secret)
	}
	if cred.Subject != "acct-1" {
		t.Errorf("subject = %q, want acct-1", cred.Subject)
	}
	if !cred.Made || cred.Unsure || cred.Visitor == "" {
		t.Errorf("the run has made this account for a visitor: %+v", cred)
	}
}

// TestNewSignupRunnerWalksOncePerIndex confirms each index walks the flow once and
// each render sees its own {{.userIndex}}.
func TestNewSignupRunnerWalksOncePerIndex(t *testing.T) {
	sut, rec := newSignupSUT()
	defer sut.Close()

	r := NewRunner(NewRESTAdapter(2*time.Second), sut.URL, signupFlowFixture().Templates)
	signup, err := NewSignupRunner(r, signupFlowFixture(), 1)
	if err != nil {
		t.Fatalf("new signup runner: %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, err := signup(context.Background(), i); err != nil {
			t.Fatalf("signup %d: %v", i, err)
		}
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.bodies) != 3 {
		t.Fatalf("signup requests = %d, want 3 (one walk per index)", len(rec.bodies))
	}
	for i, b := range rec.bodies {
		want := `{"name":"` + strconv.Itoa(i) + ` is ` + strconv.Itoa(i) + `-signup"}`
		if b != want {
			t.Errorf("signup body[%d] = %q, want %q", i, b, want)
		}
	}
}

// TestNewSignupRunnerIsFindingsIsolated proves the signup walk never touches the
// runner's result/event sinks (the load-bearing findings-isolation invariant,
// reused from the login path, not re-derived).
func TestNewSignupRunnerIsFindingsIsolated(t *testing.T) {
	sut, _ := newSignupSUT()
	defer sut.Close()

	var sinkCalls, eventCalls int64
	r := NewRunner(NewRESTAdapter(2*time.Second), sut.URL, signupFlowFixture().Templates,
		WithResultSink(func(StepResult) { atomic.AddInt64(&sinkCalls, 1) }),
		WithEventSink(func(StepEvent) { atomic.AddInt64(&eventCalls, 1) }),
	)
	signup, err := NewSignupRunner(r, signupFlowFixture(), 1)
	if err != nil {
		t.Fatalf("new signup runner: %v", err)
	}
	if _, err := signup(context.Background(), 0); err != nil {
		t.Fatalf("signup: %v", err)
	}
	if n := atomic.LoadInt64(&sinkCalls); n != 0 {
		t.Errorf("signup hit the result sink %d times, want 0 (findings isolation)", n)
	}
	if n := atomic.LoadInt64(&eventCalls); n != 0 {
		t.Errorf("signup hit the event sink %d times, want 0 (findings isolation)", n)
	}
}

// TestNewSignupRunnerErrorsWithoutToken makes a signup that captured no token a
// loud error, so the caller fails rather than authenticating as nobody.
func TestNewSignupRunnerErrorsWithoutToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"acct-1"}`)) // no accessToken
	}))
	defer srv.Close()

	r := NewRunner(NewRESTAdapter(2*time.Second), srv.URL, signupFlowFixture().Templates)
	signup, err := NewSignupRunner(r, signupFlowFixture(), 1)
	if err != nil {
		t.Fatalf("new signup runner: %v", err)
	}
	if _, err := signup(context.Background(), 0); err == nil {
		t.Fatal("signup that captured no token should error")
	}
}

// TestNewSignupRunnerAllowsEmptyTokenVar accepts a flow with no explicit token
// capture: an empty TokenVar means "auto-detect", so construction must succeed (the
// token is resolved from the response at provision time, not rejected up front).
func TestNewSignupRunnerAllowsEmptyTokenVar(t *testing.T) {
	flow := signupFlowFixture()
	flow.TokenVar = ""
	r := NewRunner(NewRESTAdapter(2*time.Second), "http://127.0.0.1:1", flow.Templates)
	if _, err := NewSignupRunner(r, flow, 1); err != nil {
		t.Fatalf("empty TokenVar means auto-detect and must build: %v", err)
	}
}

// TestNewSignupRunnerRequiresStart still rejects a flow missing a start node — the
// one piece auto-detection cannot supply.
func TestNewSignupRunnerRequiresStart(t *testing.T) {
	flow := signupFlowFixture()
	flow.Start = ""
	r := NewRunner(NewRESTAdapter(2*time.Second), "http://127.0.0.1:1", flow.Templates)
	if _, err := NewSignupRunner(r, flow, 1); err == nil {
		t.Fatal("a signup flow with no start node should be rejected")
	}
}

// flakySignupSUT 500s (or 429s) the first failFirst signup calls, then succeeds —
// to exercise bounded backoff. A 409 path is toggled separately.
type flakySignupSUT struct {
	mu        sync.Mutex
	failFirst int
	failCode  int
	calls     int
	conflict  bool // when true, always answer 409 with a token in the body
	noToken   bool // when true, the 409 body carries no token
}

func newFlakySignupSUT(failFirst, failCode int) (*httptest.Server, *flakySignupSUT) {
	rec := &flakySignupSUT{failFirst: failFirst, failCode: failCode}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rec.mu.Lock()
		rec.calls++
		n := rec.calls
		conflict := rec.conflict
		noToken := rec.noToken
		fail := n <= rec.failFirst
		rec.mu.Unlock()

		switch {
		case conflict:
			w.WriteHeader(http.StatusConflict)
			if noToken {
				_, _ = w.Write([]byte(`{"error":"exists"}`))
			} else {
				_ = json.NewEncoder(w).Encode(map[string]string{"accessToken": "tok-existing", "id": "acct-existing"})
			}
		case fail:
			w.WriteHeader(rec.failCode)
		default:
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"accessToken": "tok-ok", "id": "acct-ok"})
		}
	}))
	return srv, rec
}

// fakeClock records the durations a backoff slept, so a test can assert bounded,
// growing backoff without real waiting.
type fakeClock struct {
	mu     sync.Mutex
	slept  []time.Duration
	cancel bool
}

func (c *fakeClock) sleep(ctx context.Context, d time.Duration) bool {
	c.mu.Lock()
	c.slept = append(c.slept, d)
	cancel := c.cancel
	c.mu.Unlock()
	if cancel {
		return false // simulate a cancelled context during backoff
	}
	return true
}

func (c *fakeClock) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.slept)
}

// TestSignupRetriesOn5xxWithInjectedClock proves a signup that 500s twice then
// succeeds is retried with bounded backoff measured on the injected clock (no real
// sleeping), and ultimately returns the minted credential.
func TestSignupRetriesOn5xxWithInjectedClock(t *testing.T) {
	sut, _ := newFlakySignupSUT(2, http.StatusInternalServerError)
	defer sut.Close()

	clk := &fakeClock{}
	r := NewRunner(NewRESTAdapter(2*time.Second), sut.URL, signupFlowFixture().Templates)
	signup, err := NewSignupRunner(r, signupFlowFixture(), 1, WithSignupRetry(SignupRetry{MaxAttempts: 5, BaseDelay: 10 * time.Millisecond, Sleep: clk.sleep}))
	if err != nil {
		t.Fatalf("new signup runner: %v", err)
	}
	cred, err := signup(context.Background(), 0)
	if err != nil {
		t.Fatalf("signup: %v", err)
	}
	if cred.Secret != "tok-ok" {
		t.Errorf("secret = %q, want tok-ok after retries", cred.Secret)
	}
	if clk.count() != 2 {
		t.Errorf("backoff slept %d times, want 2 (one per 5xx before success)", clk.count())
	}
}

// TestSignupRetriesOn429 confirms 429 (rate limited) is treated as retryable just
// like a 5xx.
func TestSignupRetriesOn429(t *testing.T) {
	sut, _ := newFlakySignupSUT(1, http.StatusTooManyRequests)
	defer sut.Close()

	clk := &fakeClock{}
	r := NewRunner(NewRESTAdapter(2*time.Second), sut.URL, signupFlowFixture().Templates)
	signup, err := NewSignupRunner(r, signupFlowFixture(), 1, WithSignupRetry(SignupRetry{MaxAttempts: 4, BaseDelay: time.Millisecond, Sleep: clk.sleep}))
	if err != nil {
		t.Fatalf("new signup runner: %v", err)
	}
	if _, err := signup(context.Background(), 0); err != nil {
		t.Fatalf("signup: %v", err)
	}
	if clk.count() != 1 {
		t.Errorf("backoff slept %d times, want 1 (one 429 before success)", clk.count())
	}
}

// TestSignupBackoffIsBounded proves a persistently failing signup gives up after
// MaxAttempts (not forever) and returns an error.
func TestSignupBackoffIsBounded(t *testing.T) {
	sut, _ := newFlakySignupSUT(100, http.StatusBadGateway)
	defer sut.Close()

	clk := &fakeClock{}
	r := NewRunner(NewRESTAdapter(2*time.Second), sut.URL, signupFlowFixture().Templates)
	signup, err := NewSignupRunner(r, signupFlowFixture(), 1, WithSignupRetry(SignupRetry{MaxAttempts: 3, BaseDelay: time.Millisecond, Sleep: clk.sleep}))
	if err != nil {
		t.Fatalf("new signup runner: %v", err)
	}
	if _, err := signup(context.Background(), 0); err == nil {
		t.Fatal("a persistently failing signup should error after MaxAttempts")
	}
	// 3 attempts => 2 backoffs between them.
	if clk.count() != 2 {
		t.Errorf("backoff slept %d times, want 2 for 3 bounded attempts", clk.count())
	}
}

// TestSignupBackoffIsCancellable proves a cancelled context during backoff stops the
// retry loop promptly with an error rather than continuing to retry.
func TestSignupBackoffIsCancellable(t *testing.T) {
	sut, _ := newFlakySignupSUT(100, http.StatusInternalServerError)
	defer sut.Close()

	clk := &fakeClock{cancel: true} // the first backoff "cancels"
	r := NewRunner(NewRESTAdapter(2*time.Second), sut.URL, signupFlowFixture().Templates)
	signup, err := NewSignupRunner(r, signupFlowFixture(), 1, WithSignupRetry(SignupRetry{MaxAttempts: 10, BaseDelay: time.Millisecond, Sleep: clk.sleep}))
	if err != nil {
		t.Fatalf("new signup runner: %v", err)
	}
	if _, err := signup(context.Background(), 0); err == nil {
		t.Fatal("a cancelled backoff should return an error")
	}
	if clk.count() != 1 {
		t.Errorf("cancelled backoff slept %d times, want 1 (it stops promptly)", clk.count())
	}
}

// TestSignup409IsSuccess is the idempotency contract: a deterministic 409 (account
// already exists) is treated as success and the token is captured from the 409
// response body.
func TestSignup409IsSuccess(t *testing.T) {
	sut, rec := newFlakySignupSUT(0, 0)
	rec.conflict = true
	defer sut.Close()

	r := NewRunner(NewRESTAdapter(2*time.Second), sut.URL, signupFlowFixture().Templates)
	signup, err := NewSignupRunner(r, signupFlowFixture(), 1)
	if err != nil {
		t.Fatalf("new signup runner: %v", err)
	}
	cred, err := signup(context.Background(), 0)
	if err != nil {
		t.Fatalf("409 signup should succeed: %v", err)
	}
	if cred.Secret != "tok-existing" {
		t.Errorf("secret = %q, want tok-existing (captured from 409)", cred.Secret)
	}
	if cred.Made {
		t.Error("the account was there before, so it isn't the run's to delete")
	}
}

// TestWhoseAccountItIs: what the run has made is deleted afterwards, and nothing else, so it
// has to know. A sign-up is two requests here, the account and the token. A run once deleted
// 69 accounts that a server had answered 200 for, because they were there.
func TestWhoseAccountItIs(t *testing.T) {
	const made = `{"id":"acct-1"}`
	const token = `{"accessToken":"tok"}`
	const newName, number = `{"mail":"{{.visitor}}@example.com"}`, `{"mail":"user{{.userIndex}}@example.com"}`
	type answer struct {
		status int
		body   string // "hang" for none at all
	}
	for name, c := range map[string]struct {
		register, token []answer // one after the other
		tries           int
		want            string // what comes of it: "made acct-1" and the like, "" for no account
		works           bool
		requests        int
		sends           string // with the first request
	}{
		"both work": {[]answer{{201, made}}, []answer{{200, token}}, 1, "made acct-1", true, 2, ""},
		"it was there before, and there is a token for it": {
			[]answer{{409, `{"error":"exists"}`}}, []answer{{200, token}}, 1, "found", true, 2, ""},
		"it was there before, no token": {[]answer{{409, `{}`}}, []answer{{403, `{}`}}, 1, "", false, 2, ""},
		"turned down":                   {[]answer{{400, `{}`}}, nil, 3, "", false, 1, ""},
		"busy, nothing was done":        {[]answer{{503, `{}`}}, nil, 1, "", false, 1, ""},
		"too many requests":             {[]answer{{429, `{}`}}, nil, 1, "", false, 1, ""},
		"broken, who knows":             {[]answer{{500, `{}`}}, nil, 1, "unsure", false, 1, ""},
		"no answer, who knows":          {[]answer{{0, "hang"}}, nil, 1, "unsure", false, 1, ""},
		"broken, then it is there": {
			[]answer{{500, `{}`}, {409, `{}`}}, []answer{{200, token}}, 2, "unsure", true, 3, ""},
		"broken, then made": {[]answer{{500, `{}`}, {201, made}}, []answer{{200, token}}, 2, "made acct-1", true, 3, ""},
		"made, but no token": {
			[]answer{{201, made}}, []answer{{500, `{}`}, {500, `{}`}}, 2, "made acct-1", false, 3, ""},
		"made, and the token at the second try": {
			[]answer{{201, made}}, []answer{{503, `{}`}, {200, token}}, 2, "made acct-1", true, 3, ""},
		"made, but nobody says which": {[]answer{{201, `<html>oops</html>`}}, nil, 1, "made", false, 1, ""},
		"made, and the answer to the token says nothing": {
			[]answer{{201, made}}, []answer{{200, `{}`}}, 1, "made acct-1", false, 2, ""},
		"made, and nobody may log in yet": {[]answer{{201, made}}, []answer{{403, `{}`}}, 1, "made acct-1", false, 2, newName},

		"a new name":                         {[]answer{{200, made}}, []answer{{200, token}}, 1, "made acct-1", true, 2, newName},
		"handed out, new or not":             {[]answer{{200, made}}, []answer{{200, token}}, 1, "found", true, 2, ""},
		"handed out, new or not, no token":   {[]answer{{200, made}}, []answer{{500, `{}`}}, 1, "unsure", false, 2, ""},
		"a number may be somebody":           {[]answer{{201, made}}, []answer{{200, token}}, 1, "found", true, 2, number},
		"a code was sent, then no account":   {[]answer{{200, `{"id":""}`}}, []answer{{422, `{}`}}, 1, "unsure", false, 2, newName},
		"a code was sent, then who knows":    {[]answer{{201, `{"id":""}`}}, []answer{{500, `{}`}}, 1, "unsure", false, 2, newName},
		"a code was sent to who was there":   {[]answer{{200, `{"id":""}`}}, []answer{{422, `{}`}}, 1, "unsure", false, 2, number},
		"it was there, and the token is new": {[]answer{{409, `{}`}}, []answer{{201, token}}, 1, "found", true, 2, newName},

		// Later steps may run into something else that is there already.
		"made, then a team that is there": {[]answer{{201, made}}, []answer{{409, token}}, 1, "made acct-1", true, 2, ""},
		"made, then a profile whose answer got lost": {
			[]answer{{201, made}}, []answer{{502, `{}`}, {409, token}}, 2, "made acct-1", true, 3, newName},
		"a code was sent, then it is there": {[]answer{{200, `{"id":""}`}}, []answer{{409, token}}, 1, "found", true, 2, newName},
		"a number, then a team":             {[]answer{{201, made}}, []answer{{409, token}}, 1, "found", true, 2, number},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			requests, left := 0, map[string][]answer{"/signup": c.register, "/token": c.token}
			sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				requests++
				if len(left[r.URL.Path]) == 0 {
					mu.Unlock()
					t.Errorf("%s was not expected", r.URL.Path)
					return
				}
				a := left[r.URL.Path][0]
				left[r.URL.Path] = left[r.URL.Path][1:]
				mu.Unlock()
				if a.body == "hang" {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(a.status)
				_, _ = w.Write([]byte(a.body))
			}))
			defer sut.Close()
			flow := SignupFlow{
				Graph: domain.ScenarioGraph{ID: "signup",
					Nodes: []domain.Node{{ID: "register", APITemplateID: "r"}, {ID: "token", APITemplateID: "t"}},
					Edges: []domain.Edge{{From: "register", To: "token", Weight: 1}}},
				Templates: map[domain.ID]domain.APITemplate{
					"r": {Method: "POST", Path: "/signup", PayloadTemplate: c.sends, Extract: map[string]string{"account": "id"}},
					"t": {Method: "POST", Path: "/token"},
				},
				Start: "register", SubjectVar: "account",
			}
			patience := 10 * time.Second
			if slices.ContainsFunc(c.register, func(a answer) bool { return a.body == "hang" }) {
				patience = 300 * time.Millisecond
			}
			r := NewRunner(NewRESTAdapter(patience), sut.URL, flow.Templates)
			signup, err := NewSignupRunner(r, flow, 1, WithSignupRetry(SignupRetry{MaxAttempts: c.tries, Sleep: (&fakeClock{}).sleep}))
			if err != nil {
				t.Fatal(err)
			}
			cred, err := signup(context.Background(), 0)
			if (err == nil) != c.works {
				t.Fatalf("it went %v", err)
			}
			var half interface{ MadeAccount() domain.Credential }
			if err != nil && errors.As(err, &half) {
				cred = half.MadeAccount()
			}
			got := ""
			switch {
			case cred.Made:
				got = strings.TrimSpace("made " + cred.Subject)
			case cred.Unsure:
				got = "unsure"
			case err == nil:
				got = "found"
			}
			if got != c.want {
				t.Errorf("%q, want %q", got, c.want)
			}
			if got != "" && cred.Visitor == "" {
				t.Error("and nobody knows whose it is")
			}
			mu.Lock()
			defer mu.Unlock()
			if requests != c.requests {
				t.Errorf("%d requests, want %d: what has worked must not be sent again", requests, c.requests)
			}
		})
	}
}

// TestWhoseAccountALongSignUpIsAbout: every step of a sign-up answers something, and only
// some of it is about the account. Whoever takes a 201 for a cart or the id of a team for
// that deletes somebody else.
func TestWhoseAccountALongSignUpIsAbout(t *testing.T) {
	const visitor, number = `{"login":"{{.visitor}}"}`, `{"login":"user{{.userIndex}}"}`
	const address, team = `{"email":"{{.visitor}}@example.com"}`, `{"email":"qa@corp.example","password":"pw"}`
	const phone = `{"phone":"01012345678"}`
	const bearer = "Authorization: Bearer {{.token}}"
	type step struct {
		call   string // such as "POST /users"
		sends  string
		status int
		says   string // what is in it goes on to the next steps: id as {{.account}}, code as {{.code}} (it is x), and the token
		header string
	}
	for name, c := range map[string]struct {
		steps []step
		want  string // the account to delete, "" for none, and "?" if it has no name
	}{
		"a team that is there": {[]step{
			{"POST /users", "", 201, `{"id":"7"}`, ""}, {"POST /teams", "", 409, `{"id":"theirs"}`, ""}}, "7"},
		"a guest who was there, then a cart": {[]step{
			{"POST /guest", "", 200, `{"id":"7"}`, ""}, {"POST /carts", "", 201, `{}`, ""}}, ""},
		"a guest who was there, then a cart, then who it is": {[]step{
			{"POST /guest", "", 200, `{"code":"x"}`, ""}, {"POST /carts", "", 201, `{}`, ""}, {"GET /me?code={{.code}}", "", 200, `{"id":"7"}`, ""}}, ""},
		"a login as somebody, then a new thing": {[]step{
			{"POST /login", `{"login":"kim"}`, 200, `{"id":"7"}`, ""}, {"POST /orders", visitor, 201, `{}`, ""}}, ""},
		"a session, then a login as somebody": {[]step{
			{"POST /sessions", "", 201, `{}`, ""}, {"POST /login", `{"login":"kim"}`, 200, `{"id":"7"}`, ""}}, ""},
		"a number, then a new thing, then who it is": {[]step{
			{"POST /users", number, 200, `{"token":"t"}`, ""}, {"POST /orders", visitor, 201, `{}`, bearer}, {"GET /me", "", 200, `{"id":"7"}`, bearer}}, ""},
		"a session, then a number with it": {[]step{
			{"POST /sessions", "", 201, `{"code":"x"}`, ""}, {"POST /users", `{"login":"user{{.userIndex}}","password":"pw","code":"{{.code}}"}`, 200, `{"id":"7"}`, ""}}, ""},
		"a new name, then a look at a number": {[]step{
			{"POST /users", visitor, 201, `{}`, ""}, {"GET /find?login=user{{.userIndex}}", "", 200, `{"id":"7"}`, ""}}, ""},
		"a number, and the new name only in a header": {[]step{
			{"POST /users", number, 200, `{"id":"7"}`, "X-Trace: {{.visitor}}"}}, ""},
		"a guest who was there, then a nickname": {[]step{
			{"POST /guest", "", 200, `{}`, ""}, {"PATCH /me", visitor, 200, `{"id":"7"}`, ""}}, ""},
		"a guest who was there, then a cart, then a nickname": {[]step{
			{"POST /guest", "", 200, `{}`, ""}, {"POST /carts", "", 201, `{}`, ""}, {"PATCH /me", visitor, 200, `{"id":"7","name":"0-signup"}`, ""}}, ""},
		"a guest who was there, then a nickname another way": {[]step{
			{"POST /guest", "", 200, `{"id":"7"}`, ""}, {"POST /me/name", visitor, 200, `{"id":"7"}`, ""}}, ""},
		"it was there, then a login with a new name": {[]step{
			{"POST /users", visitor, 409, `{}`, ""}, {"POST /login", visitor, 200, `{"id":"7"}`, ""}}, ""},

		"a new guest, then a nickname": {[]step{
			{"POST /guest", "", 201, `{"token":"t"}`, ""}, {"PATCH /me", visitor, 200, `{"id":"7"}`, bearer}}, "7"},
		"a number that is no name": {[]step{
			{"POST /users", "", 201, `{"id":"7"}`, "X-Forwarded-For: 10.0.0.{{.userIndex}}"}}, "7"},
		"nothing but GET": {[]step{
			{"GET /register?login={{.visitor}}", "", 200, `{"code":"x"}`, ""}, {"GET /me?code={{.code}}", "", 200, `{"id":"7"}`, ""}}, "7"},
		"a team with a number of its own, then a new name": {[]step{
			{"POST /teams", "", 200, `{"id":"3"}`, ""}, {"POST /users", visitor, 200, `{"id":"7"}`, ""}}, "7"},
		"a new name, then who it is": {[]step{
			{"POST /users", visitor, 200, `{"token":"t"}`, ""}, {"GET /me", "", 200, `{"id":"7"}`, bearer}}, "7"},
		"a new name, then a numbered team, then who it is": {[]step{
			{"POST /users", visitor, 201, `{"token":"t"}`, ""}, {"POST /teams", number, 201, `{}`, bearer}, {"GET /me", "", 200, `{"id":"7"}`, bearer}}, "7"},
		// Whoever has shown that a phone is theirs may have been there before, whatever they are
		// called from now on. If they choose a password, they are new.
		"a code to a number, then a new name": {[]step{
			{"POST /codes", number, 200, `{}`, ""}, {"POST /users", visitor, 201, `{"id":"7"}`, ""}}, ""},
		"a code to a phone, then a new address": {[]step{
			{"POST /codes", phone, 200, `{}`, ""}, {"POST /users", `{"email":"{{.visitor}}@example.com","code":"000000"}`, 201, `{"id":"7"}`, ""}}, ""},
		"a code to a phone, then a new address and a password": {[]step{
			{"POST /codes", phone, 200, `{}`, ""}, {"POST /users", `{"email":"{{.visitor}}@example.com","code":"000000","password":"pw"}`, 200, `{"id":"7"}`, ""}}, "7"},
		"a code to a new phone, then a new address": {[]step{
			{"POST /codes", `{"phone":"010{{.visitor}}"}`, 200, `{}`, ""}, {"POST /users", `{"email":"{{.visitor}}@example.com","code":"000000"}`, 200, `{"id":"7"}`, ""}}, "7"},
		"another service knows them, then a new address": {[]step{
			{"POST /auth/kakao", `{"providerId":"test"}`, 200, `{"code":"x"}`, ""}, {"POST /users", `{"email":"{{.visitor}}@example.com","code":"{{.code}}"}`, 201, `{"id":"7"}`, ""}}, ""},
		"another service knows them, then a nickname": {[]step{
			{"POST /auth/kakao", `{"providerId":"test"}`, 200, `{}`, ""}, {"POST /profiles", `{"nickname":"{{.visitor}}"}`, 201, `{"id":"7"}`, ""}}, ""},
		"the same device, then a new name and a password, then who it is": {[]step{
			{"POST /devices", `{"deviceId":"qa-device"}`, 201, `{}`, ""}, {"POST /users", `{"login":"{{.visitor}}","password":"pw"}`, 200, `{"token":"t"}`, ""},
			{"GET /me", "", 200, `{"id":"7"}`, bearer}}, "7"},
		"the admin asks for a token, then makes a user": {[]step{
			{"POST /tokens", "", 200, `{"token":"t"}`, "Authorization: Basic a2ltOnB3"}, {"POST /users", address, 200, `{"id":"7"}`, bearer}}, "7"},
		"a code, then a new name, then who it is": {[]step{
			{"POST /codes", "", 200, `{}`, ""}, {"POST /users", visitor, 200, `{"token":"t"}`, ""}, {"GET /me", "", 200, `{"id":"7"}`, bearer}}, "7"},
		"the login of the admin, then a user": {[]step{
			{"POST /login", team, 200, `{}`, ""}, {"POST /users", "", 201, `{"id":"7"}`, ""}}, "7"},
		"the login of the admin, then a user with a new address": {[]step{
			{"POST /login", team, 200, `{"token":"t"}`, ""}, {"POST /users", address, 200, `{"id":"7"}`, bearer}}, "7"},
		"the admin asks for the user": {[]step{
			{"POST /login", team, 200, `{"token":"t"}`, ""}, {"POST /users", address, 201, `{"code":"x"}`, bearer}, {"GET /users/{{.code}}", "", 200, `{"id":"7"}`, bearer}}, "7"},
		"a name of the server, then a login with it": {[]step{
			{"POST /users", "", 201, `{"code":"x"}`, ""}, {"POST /login", `{"code":"{{.code}}"}`, 200, `{"id":"7"}`, ""}}, "7"},

		// Whose token somebody has, that account is there. What a later step runs into is another thing.
		"a token, then a team that is there": {[]step{
			{"POST /users", visitor, 201, `{"token":"t"}`, ""}, {"POST /teams", "", 409, `{}`, ""}}, "?"},
		"a token without a name, then a team that is there": {[]step{
			{"POST /guest", "", 201, `{"token":"t"}`, ""}, {"POST /teams", "", 409, `{}`, ""}}, "?"},
		"a token, then a team that is there, then who it is": {[]step{
			{"POST /users", visitor, 200, `{"token":"t"}`, ""}, {"POST /teams", "", 409, `{}`, bearer}, {"GET /me", "", 200, `{"id":"7"}`, bearer}}, "7"},
		"a token, then who is in a team that is there": {[]step{
			{"POST /users", visitor, 201, `{"id":"7","token":"t"}`, ""}, {"POST /teams", "", 409, `{"code":"x"}`, bearer}, {"GET /team?code={{.code}}", "", 200, `{"id":"8"}`, bearer}}, ""},
		"a token of who was there, then a team that is there": {[]step{
			{"POST /guest", "", 200, `{"token":"t"}`, ""}, {"POST /teams", "", 409, `{}`, ""}}, ""},
		"no token, then it is there": {[]step{
			{"POST /codes", visitor, 200, `{}`, ""}, {"POST /users", "", 409, `{"token":"t"}`, ""}}, ""},
		"a token for the device, then the account is there": {[]step{
			{"POST /devices", visitor, 201, `{"token":"d"}`, ""}, {"POST /users", "", 409, `{"token":"t"}`, ""}}, ""},
		"it was there, then a token": {[]step{
			{"POST /users", visitor, 409, `{"token":"t"}`, ""}, {"POST /teams", "", 409, `{}`, ""}}, ""},
		"a new nickname for a number": {[]step{
			{"POST /users", `{"phone":"010{{.userIndex}}","nick":"{{.visitor}}"}`, 200, `{"id":"7"}`, ""}}, ""},
		"a new password for somebody": {[]step{
			{"POST /users", `{"login":"kim","password":"{{.visitor}}"}`, 200, `{"id":"7"}`, ""}}, ""},

		// Something is new here, but not the account. Some servers answer 201 to every POST.
		"an account that is lent": {[]step{
			{"POST /test-accounts/lease", `{"holder":"{{.visitor}}"}`, 200, `{"id":"7","token":"t"}`, ""}}, ""},
		"a new device, then an account that is lent": {[]step{
			{"POST /devices", `{"deviceId":"{{.visitor}}"}`, 201, `{}`, ""},
			{"POST /test-accounts/lease", `{"holder":"{{.visitor}}"}`, 200, `{"id":"7","token":"t","holder":"0-signup"}`, ""}}, ""},
		"a PIN on a new device": {[]step{
			{"POST /staff/login", `{"pin":"1000","device":"{{.visitor}}"}`, 201, `{"id":"7","token":"t"}`, ""}}, ""},
		"who it is stands in a header": {[]step{
			{"POST /members", `{"nickname":"{{.visitor}}"}`, 201, `{"id":"7","token":"t"}`, "X-User-Id: 7"}}, ""},
		"everybody is the same one, on a new device": {[]step{
			{"POST /login", `{"email":"qa@corp.example","deviceId":"{{.visitor}}"}`, 201, `{"token":"t"}`, ""}}, ""},
		"a new device, then everybody is the same one": {[]step{
			{"POST /devices", `{"deviceId":"{{.visitor}}"}`, 201, `{"code":"d"}`, ""},
			{"POST /login", `{"email":"qa@corp.example","password":"pw","device":"{{.code}}"}`, 201, `{"id":"7","token":"t"}`, ""}}, ""},
		"the same, and only a token says who it is": {[]step{
			{"POST /devices", `{"deviceId":"{{.visitor}}"}`, 201, `{"code":"d"}`, ""},
			{"POST /login", `{"email":"qa@corp.example","password":"pw","device":"{{.code}}"}`, 201, `{"token":"t"}`, ""}}, ""},
		"a code to somebody, then a nickname with it": {[]step{
			{"POST /codes", `{"phone":"01012345678"}`, 201, `{"code":"x"}`, ""}, {"POST /verify", `{"code":"{{.code}}","nickname":"{{.visitor}}"}`, 201, `{"id":"7"}`, ""}}, ""},
		"a code to somebody, then a name with it": {[]step{
			{"POST /codes", `{"phone":"01012345678"}`, 201, `{"code":"x"}`, ""}, {"POST /verify", `{"code":"{{.code}}","name":"{{.visitor}}"}`, 201, `{"id":"7"}`, ""}}, ""},
		"somebody another service knows, and a new name": {[]step{
			{"POST /auth/kakao", `{"providerId":"test","name":"{{.visitor}}"}`, 201, `{"id":"7"}`, ""}}, ""},
		"an address that is lent": {[]step{
			{"GET /test-users/next", "", 200, `{"code":"x"}`, ""}, {"POST /login", `{"email":"{{.code}}","password":"pw"}`, 201, `{"id":"7","token":"t"}`, ""}}, ""},
		"a new account under an address that this run has made": {[]step{
			{"POST /addresses", "", 201, `{"code":"x"}`, ""}, {"POST /users", `{"email":"{{.code}}","password":"pw"}`, 200, `{"id":"7","token":"t"}`, ""}}, "7"},
		"a guest with a new name": {[]step{
			{"POST /guests", `{"name":"{{.visitor}}"}`, 201, `{"id":"7"}`, ""}}, "7"},
		"a guest with a new name, and no more is said": {[]step{
			{"POST /guests", `{"name":"{{.visitor}}"}`, 200, `{"id":"7"}`, ""}}, "7"},
		"a guest who was there, then a name with their token": {[]step{
			{"POST /guest", "", 200, `{"token":"t"}`, ""}, {"POST /me", `{"name":"{{.visitor}}"}`, 200, `{"id":"7"}`, bearer}}, ""},
		"somebody signs in, then a nickname": {[]step{
			{"POST /login", team, 200, `{"token":"t"}`, ""}, {"POST /me", `{"nickname":"{{.visitor}}"}`, 201, `{"id":"7"}`, bearer}}, ""},

		// Whoever looks for the account may get all of them.
		"the first of all": {[]step{
			{"POST /users", address, 201, `{"token":"t"}`, ""}, {"GET /users?email={{.visitor}}@example.com", "", 200, `{"items":[{"id":"1"}]}`, ""}}, ""},
		"the same with their addresses": {[]step{
			{"POST /users", address, 201, `{}`, ""},
			{"GET /users?email={{.visitor}}@example.com", "", 200, `{"items":[{"id":"1","email":"kim@example.com"},{"id":"7","email":"0-signup@example.com"}]}`, ""}}, ""},
		"the one that was looked for": {[]step{
			{"POST /users", address, 201, `{}`, ""},
			{"GET /users?email={{.visitor}}@example.com", "", 200, `{"items":[{"id":"7","profile":{"email":"0-Signup@Example.com"}}]}`, ""}}, "7"},
		"the admin looks for it": {[]step{
			{"POST /login", team, 200, `{"token":"t"}`, ""}, {"POST /users", address, 200, `{}`, bearer},
			{"GET /users?email={{.visitor}}@example.com", "", 200, `{"id":"7","email":"0-signup@example.com"}`, bearer}}, "7"},
		"somebody, and it doesn't say who": {[]step{
			{"POST /users", address, 201, `{}`, ""}, {"GET /user?email={{.visitor}}@example.com", "", 200, `{"id":"7"}`, ""}}, ""},
		"the newest": {[]step{
			{"POST /users", address, 201, `{"token":"t"}`, ""}, {"GET /users/newest", "", 200, `{"id":"7"}`, "X-Admin-Key: k"}}, ""},
		"the newest, by name": {[]step{
			{"POST /users", address, 201, `{"token":"t"}`, ""}, {"GET /users/newest", "", 200, `{"id":"7","email":"0-signup@example.com"}`, "X-Admin-Key: k"}}, "7"},
		"the newest, then a look at it": {[]step{
			{"POST /users", address, 201, `{"token":"t"}`, ""}, {"GET /users/newest", "", 200, `{"code":"x"}`, ""}, {"GET /users/{{.code}}", "", 200, `{"id":"7"}`, ""}}, ""},
		"the newest, then a look at it, by name": {[]step{
			{"POST /users", address, 201, `{"token":"t"}`, ""}, {"GET /users/newest", "", 200, `{"code":"x"}`, ""}, {"GET /users/{{.code}}", "", 200, `{"id":"7","email":"0-signup@example.com"}`, ""}}, "7"},
		"a search by POST": {[]step{
			{"POST /search", address, 201, `{"items":[{"id":"1"}]}`, ""}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			answers := make(map[string]step)
			flow := SignupFlow{Graph: domain.ScenarioGraph{ID: "signup"}, Templates: map[domain.ID]domain.APITemplate{}}
			for i, s := range c.steps {
				method, path, _ := strings.Cut(s.call, " ")
				id := domain.ID(path)
				at, _, _ := strings.Cut(path, "?")
				answers[method+" "+strings.ReplaceAll(at, "{{.code}}", "x")] = s
				takes := map[string]string{}
				if strings.Contains(s.says, `"id"`) {
					takes["account"], flow.SubjectVar = "id", "account"
				}
				if strings.Contains(s.says, `"items"`) {
					takes["account"] = "items.0.id"
				}
				if strings.Contains(s.says, `"code"`) {
					takes["code"] = "code"
				}
				if strings.Contains(s.says, `"token"`) {
					takes["token"], flow.TokenVar = "token", "token"
				}
				flow.Templates[id] = domain.APITemplate{Method: method, Path: path, PayloadTemplate: s.sends, Extract: takes}
				if header, text, any := strings.Cut(s.header, ": "); any {
					tmpl := flow.Templates[id]
					tmpl.Headers = map[string]string{header: text}
					flow.Templates[id] = tmpl
				}
				flow.Graph.Nodes = append(flow.Graph.Nodes, domain.Node{ID: id, APITemplateID: id})
				if i == 0 {
					flow.Start = id
				} else {
					flow.Graph.Edges = append(flow.Graph.Edges, domain.Edge{From: flow.Graph.Nodes[i-1].ID, To: id, Weight: 1})
				}
			}
			sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Set-Cookie", "session=tok")
				answer := answers[r.Method+" "+r.URL.Path]
				w.WriteHeader(answer.status)
				_, _ = w.Write([]byte(answer.says))
			}))
			defer sut.Close()
			signup, err := NewSignupRunner(NewRunner(NewRESTAdapter(5*time.Second), sut.URL, flow.Templates), flow, 1)
			if err != nil {
				t.Fatal(err)
			}
			cred, err := signup(context.Background(), 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := cmp.Or(cred.Subject, "?"); cred.Made != (c.want != "") || cred.Made && got != c.want {
				t.Errorf("made %v, called %q, want %q", cred.Made, got, c.want)
			}
		})
	}
}

// TestWhoseTokenItIs: without a name an account is deleted by its token, and when the flow
// doesn't say which one that is, it comes from the last answer.
func TestWhoseTokenItIs(t *testing.T) {
	for name, c := range map[string]struct {
		sends []string // with POST /1, POST /2 and so on, which all answer 201 and a token
		want  bool
	}{
		"a new address":                       {[]string{`{"email":"{{.visitor}}@example.com"}`}, true},
		"a new device, then the same login":   {[]string{`{"device":"{{.visitor}}"}`, `{"email":"qa@corp.example","password":"pw"}`}, false},
		"the login of the admin, then a user": {[]string{`{"email":"qa@corp.example","password":"pw"}`, `{"email":"{{.visitor}}@example.com"}`}, true},
	} {
		flow := SignupFlow{Graph: domain.ScenarioGraph{ID: "signup"}, Templates: map[domain.ID]domain.APITemplate{}, Start: "1"}
		for i, body := range c.sends {
			id := domain.ID(strconv.Itoa(i + 1))
			flow.Templates[id] = domain.APITemplate{Method: "POST", Path: "/" + string(id), PayloadTemplate: body}
			flow.Graph.Nodes = append(flow.Graph.Nodes, domain.Node{ID: id, APITemplateID: id})
			if i > 0 {
				flow.Graph.Edges = append(flow.Graph.Edges, domain.Edge{From: flow.Graph.Nodes[i-1].ID, To: id, Weight: 1})
			}
		}
		sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"accessToken":"tok"}`))
		}))
		defer sut.Close()
		signup, err := NewSignupRunner(NewRunner(NewRESTAdapter(5*time.Second), sut.URL, flow.Templates), flow, 1)
		if err != nil {
			t.Fatal(err)
		}
		if cred, err := signup(context.Background(), 0); err != nil || cred.Made != c.want || cred.Secret != "tok" {
			t.Errorf("%s: %+v, %v, want made %v", name, cred, err, c.want)
		}
	}
}

// TestAskingMakesNoAccount: many a sign-up fetches something first. If the rest fails there
// is no account, but on a server that signs people up by GET there is.
func TestAskingMakesNoAccount(t *testing.T) {
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/signup" {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer sut.Close()
	for method, want := range map[string]bool{"POST": false, "GET": true} {
		flow := SignupFlow{
			Graph: domain.ScenarioGraph{ID: "signup",
				Nodes: []domain.Node{{ID: "form", APITemplateID: "f"}, {ID: "register", APITemplateID: "r"}},
				Edges: []domain.Edge{{From: "form", To: "register", Weight: 1}}},
			Templates: map[domain.ID]domain.APITemplate{"f": {Method: "GET", Path: "/form"}, "r": {Method: method, Path: "/signup"}},
			Start:     "form",
		}
		signup, err := NewSignupRunner(NewRunner(NewRESTAdapter(2*time.Second), sut.URL, flow.Templates), flow, 1)
		if err != nil {
			t.Fatal(err)
		}
		_, err = signup(context.Background(), 0)
		var half interface{ MadeAccount() domain.Credential }
		if got := errors.As(err, &half); got != want {
			t.Errorf("GET /form worked, %s /signup did not. An account: %v, want %v (%v)", method, got, want, err)
		}
	}
}

// TestSignup409WithoutTokenErrors proves a 409 that carries no token (and no
// recover step in the flow) is a clear error, not a silent empty credential.
func TestSignup409WithoutTokenErrors(t *testing.T) {
	sut, rec := newFlakySignupSUT(0, 0)
	rec.conflict = true
	rec.noToken = true
	defer sut.Close()

	r := NewRunner(NewRESTAdapter(2*time.Second), sut.URL, signupFlowFixture().Templates)
	signup, err := NewSignupRunner(r, signupFlowFixture(), 1)
	if err != nil {
		t.Fatalf("new signup runner: %v", err)
	}
	if _, err := signup(context.Background(), 0); err == nil {
		t.Fatal("a 409 with no recoverable token should error clearly")
	}
}
