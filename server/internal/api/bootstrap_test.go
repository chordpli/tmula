package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/safety"
)

// bootstrapSignupSUT mints a unique account per signup call and records the bodies.
type bootstrapSignupSUT struct {
	mu     sync.Mutex
	bodies []string
	n      int64
	peak   int64
	cur    int64
}

func newBootstrapSignupSUT() (*httptest.Server, *bootstrapSignupSUT) {
	rec := &bootstrapSignupSUT{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := atomic.AddInt64(&rec.cur, 1)
		for {
			peak := atomic.LoadInt64(&rec.peak)
			if cur <= peak || atomic.CompareAndSwapInt64(&rec.peak, peak, cur) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond) // widen the concurrency window
		atomic.AddInt64(&rec.cur, -1)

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

// signupPool builds a bootstrap-signup pool with a one-step signup flow capturing
// token and subject, and an optional teardown step.
func signupPool(withTeardown bool) *domain.CredentialPool {
	flow := &domain.SignupFlow{
		Steps: []domain.SignupStep{{
			ID: "register", Method: "POST", Path: "/signup",
			Body:    `{"name":"{{.visitor}}"}`,
			Extract: map[string]string{"token": "accessToken", "uid": "id"},
		}},
		Start:   "register",
		Capture: domain.SignupCapture{Token: "token", Subject: "uid"},
	}
	if withTeardown {
		flow.Teardown = []domain.SignupStep{{ID: "remove", Method: "DELETE", Path: "/accounts/{{.subject}}"}}
		flow.TeardownStart = "remove"
	}
	return &domain.CredentialPool{ID: "p", Strategy: domain.CredBootstrapSignup, SignupFlow: flow}
}

// bootstrapSpec wires a bootstrap-signup pool onto the single-node auth-echo spec.
func bootstrapSpec(sutURL string, userCount int, maxConcurrency int) RunSpec {
	spec := specAuth(sutURL, userCount, signupPool(true))
	spec.TargetEnv.RateCap.MaxConcurrency = maxConcurrency
	return spec
}

// aRun is as much of a run as its logins need.
func aRun(guard *safety.Guard) *runState {
	return &runState{exec: domain.RunExecution{ID: "run"}, guard: guard}
}

func newGuardFor(t *testing.T, spec RunSpec) *safety.Guard {
	t.Helper()
	g, err := safety.NewGuardForEnv(spec.TargetEnv, nil, false)
	if err != nil {
		t.Fatalf("guard: %v", err)
	}
	return g
}

// TestBootstrapAuthForProvisionsPerIndex confirms the orchestrator compiles the
// signup flow, builds a bootstrap provider, and Acquire(i) provisions a distinct
// account whose captured token becomes the credential secret.
func TestBootstrapAuthForProvisionsPerIndex(t *testing.T) {
	sut, _ := newBootstrapSignupSUT()
	defer sut.Close()

	spec := bootstrapSpec(sut.URL, 3, 1000)
	boot, err := (&Server{adapter: load.NewRESTAdapter(2 * time.Second)}).bootstrapAuthFor(aRun(newGuardFor(t, spec)), spec)
	if err != nil {
		t.Fatalf("bootstrapAuthFor: %v", err)
	}
	if boot == nil {
		t.Fatal("bootstrapAuthFor returned nil for a bootstrap pool")
	}
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		cred, err := boot.provider.Acquire(context.Background(), i)
		if err != nil {
			t.Fatalf("acquire %d: %v", i, err)
		}
		if cred.Secret == "" {
			t.Fatalf("acquire %d returned no secret", i)
		}
		if seen[cred.Secret] {
			t.Errorf("acquire %d reused secret %q", i, cred.Secret)
		}
		seen[cred.Secret] = true
	}
}

// TestBootstrapAuthForNonBootstrapIsNil confirms the helper returns (nil,nil) for a
// non-bootstrap pool so callers can branch on it.
func TestBootstrapAuthForNonBootstrapIsNil(t *testing.T) {
	spec := specAuth("http://127.0.0.1:1", 1, twoEntryPool())
	boot, err := (&Server{adapter: load.NewRESTAdapter(time.Second)}).bootstrapAuthFor(aRun(newGuardFor(t, spec)), spec)
	if err != nil {
		t.Fatalf("bootstrapAuthFor: %v", err)
	}
	if boot != nil {
		t.Fatal("bootstrapAuthFor should return nil for a non-bootstrap pool")
	}
}

// TestBootstrapPrewarmRespectsConcurrencyCap proves the prewarm burst never exceeds
// min(RateCap.MaxConcurrency, bootstrap cap): with MaxConcurrency=2 the signup SUT
// never sees more than 2 in-flight provisions at once, even prewarming many.
func TestBootstrapPrewarmRespectsConcurrencyCap(t *testing.T) {
	sut, rec := newBootstrapSignupSUT()
	defer sut.Close()

	spec := bootstrapSpec(sut.URL, 12, 2)
	boot, err := (&Server{adapter: load.NewRESTAdapter(2 * time.Second)}).bootstrapAuthFor(aRun(newGuardFor(t, spec)), spec)
	if err != nil {
		t.Fatalf("bootstrapAuthFor: %v", err)
	}
	if err := boot.Prewarm(context.Background(), 12); err != nil {
		t.Fatalf("prewarm: %v", err)
	}
	if peak := atomic.LoadInt64(&rec.peak); peak > 2 {
		t.Errorf("prewarm peak concurrency = %d, want <= 2 (the rate cap)", peak)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.bodies) != 12 {
		t.Errorf("prewarm provisioned %d accounts, want 12", len(rec.bodies))
	}
}

// teardownSUT records signups and deletes. /signup mints accounts; /accounts/{id}
// DELETE records the torn-down id.
type teardownSUT struct {
	mu       sync.Mutex
	signups  int
	deleted  []string
	failOnID string // a DELETE for this account id 500s (partial-failure test)
}

func newTeardownSUT() (*httptest.Server, *teardownSUT) {
	rec := &teardownSUT{}
	mux := http.NewServeMux()
	mux.HandleFunc("/signup", func(w http.ResponseWriter, _ *http.Request) {
		rec.mu.Lock()
		rec.signups++
		id := "acct-" + strconv.Itoa(rec.signups)
		rec.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"accessToken": "tok-" + id, "id": id})
	})
	mux.HandleFunc("/accounts/", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Path[len("/accounts/"):]
		rec.mu.Lock()
		fail := id == rec.failOnID
		if !fail {
			rec.deleted = append(rec.deleted, id)
		}
		rec.mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return httptest.NewServer(mux), rec
}

func (r *teardownSUT) deletedSet() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]bool{}
	for _, d := range r.deleted {
		out[d] = true
	}
	return out
}

// TestTeardownDeprovisionsThroughCompiledFlow drives the full orchestrator wiring:
// provision 3 accounts, then runTeardown walks the compiled DELETE journey for each,
// removing exactly the provisioned subjects.
func TestTeardownDeprovisionsThroughCompiledFlow(t *testing.T) {
	sut, rec := newTeardownSUT()
	defer sut.Close()

	spec := bootstrapSpec(sut.URL, 3, 1000)
	srv := &Server{adapter: load.NewRESTAdapter(2 * time.Second)}
	boot, err := srv.bootstrapAuthFor(aRun(newGuardFor(t, spec)), spec)
	if err != nil {
		t.Fatalf("bootstrapAuthFor: %v", err)
	}
	if err := boot.Prewarm(context.Background(), 3); err != nil {
		t.Fatalf("prewarm: %v", err)
	}
	boot.runTeardown(&runState{live: newLiveView(time.Now)})

	del := rec.deletedSet()
	for i := 1; i <= 3; i++ {
		if !del["acct-"+strconv.Itoa(i)] {
			t.Errorf("account acct-%d was not deprovisioned (deleted=%v)", i, rec.deleted)
		}
	}
}

// TestTeardownFiresOnFreshContextAfterCancel is critic must-have (b): provision under
// a run context, cancel it mid-flight, and assert teardown STILL fires for every
// provisioned account because runTeardown uses a fresh context.Background(), not the
// (now-cancelled) run context.
func TestTeardownFiresOnFreshContextAfterCancel(t *testing.T) {
	sut, rec := newTeardownSUT()
	defer sut.Close()

	spec := bootstrapSpec(sut.URL, 3, 1000)
	srv := &Server{adapter: load.NewRESTAdapter(2 * time.Second)}

	runCtx, cancel := context.WithCancel(context.Background())
	boot, err := srv.bootstrapAuthFor(aRun(newGuardFor(t, spec)), spec)
	if err != nil {
		t.Fatalf("bootstrapAuthFor: %v", err)
	}
	if err := boot.Prewarm(runCtx, 3); err != nil {
		t.Fatalf("prewarm: %v", err)
	}
	// The run is killed mid-flight: cancel the run context BEFORE teardown.
	cancel()

	// Teardown must still deprovision every account — it runs on a fresh context.
	boot.runTeardown(&runState{live: newLiveView(time.Now)})

	del := rec.deletedSet()
	if len(del) != 3 {
		t.Fatalf("after a cancelled run, teardown deprovisioned %d accounts, want 3 (fresh context)", len(del))
	}
}

// TestTeardownSurvivesPartialFailureThroughOrchestrator: account 2 can't be deleted. The
// others are, and the report names the one that is left.
func TestTeardownSurvivesPartialFailureThroughOrchestrator(t *testing.T) {
	sut, rec := newTeardownSUT()
	rec.failOnID = "acct-2"
	defer sut.Close()

	spec := bootstrapSpec(sut.URL, 3, 1000)
	srv := &Server{adapter: load.NewRESTAdapter(2 * time.Second)}
	boot, err := srv.bootstrapAuthFor(aRun(newGuardFor(t, spec)), spec)
	if err != nil {
		t.Fatalf("bootstrapAuthFor: %v", err)
	}
	if err := boot.Prewarm(context.Background(), 3); err != nil {
		t.Fatalf("prewarm: %v", err)
	}
	rs := &runState{live: newLiveView(time.Now)}
	boot.runTeardown(rs)

	del := rec.deletedSet()
	if !del["acct-1"] || !del["acct-3"] {
		t.Errorf("the surviving accounts were not torn down despite acct-2 failing (deleted=%v)", rec.deleted)
	}
	want := domain.Text{
		"en": "1 of the 3 accounts made for this run could not be deleted and is still there (acct-2). The first one because of: DELETE /accounts/{subject} answered 500.",
		"ko": "시험하려고 만든 계정 3개 중 1개를 지우지 못해서 그대로 남아 있어요 (acct-2). 처음 실패한 이유: DELETE /accounts/{subject} 요청에 서버가 이렇게 답했어요: 500.",
	}
	if len(rs.staticNotes) != 1 || !maps.Equal(rs.staticNotes[0], want) {
		t.Errorf("the report says %v", rs.staticNotes)
	}
}

// TestNotesHaveNoSecrets: some servers take the login in the address, and what net/http
// says when one hangs up has the whole address in it. The note is in shared results, too.
func TestNotesHaveNoSecrets(t *testing.T) {
	for fine, left := range map[int]string{0: "(acct-1, acct-2).", tried: "(acct-3). The first one because of: DELETE /accounts/{subject}: "} {
		var made, deleted atomic.Int64
		sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost:
				w.WriteHeader(http.StatusCreated)
				n := made.Add(1)
				_, _ = fmt.Fprintf(w, `{"accessToken":"SECRET-%d","id":"acct-%d"}`, n, n)
			case r.Method == http.MethodDelete && int(deleted.Add(1)) > fine:
				c, _, _ := w.(http.Hijacker).Hijack()
				_ = c.Close()
			}
		}))
		pool := signupPool(true)
		pool.SignupFlow.Teardown[0].Path += "?access_token={{.token}}"
		rep := runBootstrapE2E(t, specAuth(sut.URL, 1, pool))
		sut.Close()
		if told, _ := json.Marshal(rep); len(rep.Notes) != 1 || !strings.Contains(rep.Notes[0]["en"], "still there "+left) || strings.Contains(string(told), "SECRET-") ||
			(rep.Run.Status == domain.RunFailed) != (fine == 0) {
			t.Errorf("%d could be deleted: %s", fine, told)
		}
	}
}

func TestOnlyAFewOfTheAccountsThatAreLeftAreNamed(t *testing.T) {
	var left []domain.Credential
	for _, id := range []string{"a", "", "b", "c", "d", "e"} {
		left = append(left, domain.Credential{Subject: id})
	}
	note := leftNote(left, 90, errors.New("no answer"))
	if !strings.Contains(note["en"], "still there (a, b, c and 3 more). ") || !strings.Contains(note["ko"], "남아 있어요 (a, b, c 외 3개). ") {
		t.Errorf("%v", note)
	}
	if note = leftNote(left[1:2], 90, errors.New("no answer")); !strings.Contains(note["en"], "is still there. The first") || !strings.Contains(note["ko"], "남아 있어요. 처음") {
		t.Errorf("without an id: %v", note)
	}
}

// TestAStoppedRunLeavesNoAccounts: stopping a run used to stop the deleting as well, and
// the accounts whose sign-up was just under way were never heard of again.
func TestAStoppedRunLeavesNoAccounts(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	there, made := map[string]bool{}, 0
	mux := http.NewServeMux()
	mux.HandleFunc("POST /signup", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		made++
		id := "acct-" + strconv.Itoa(made)
		there[id] = true
		mu.Unlock()
		time.Sleep(150 * time.Millisecond) // it is there before anybody hears of it
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"accessToken": "tok-" + id, "id": id})
	})
	mux.HandleFunc("GET /a", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("DELETE /accounts/{id}", func(_ http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		delete(there, r.PathValue("id"))
		mu.Unlock()
	})
	sut := httptest.NewServer(mux)
	defer sut.Close()

	spec := specAuth(sut.URL, 1, signupPool(true))
	spec.Workload = &domain.WorkloadModel{
		Kind: domain.WorkloadOpen, DurationSeconds: 60,
		Arrival: domain.ArrivalProfile{Shape: domain.RateConstant, PeakRate: 60},
	}
	s := NewServer(load.NewRESTAdapter(10 * time.Second))
	run := begin(t, s, spec)
	accounts := func() int { mu.Lock(); defer mu.Unlock(); return made }
	for wait := time.Now().Add(20 * time.Second); accounts() < 60; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(wait) {
			t.Fatalf("only %d accounts were made", accounts())
		}
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://localhost/runs/"+string(run)+"/kill", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("kill: %d %s", rec.Code, rec.Body)
	}
	rep := finish(t, s, run)
	mu.Lock()
	defer mu.Unlock()
	if len(there) > 0 {
		t.Errorf("%d of %d accounts are still there", len(there), made)
	}
	if strings.Contains(fmt.Sprint(rep.Notes), "still there") {
		t.Errorf("but the report says %v", rep.Notes)
	}
}

// TestKeepAccountsSkipsTeardown proves --keep-accounts builds a provider with no
// teardown func and runTeardown is a no-op: the provisioned accounts are left alive.
func TestKeepAccountsSkipsTeardown(t *testing.T) {
	sut, rec := newTeardownSUT()
	defer sut.Close()

	spec := bootstrapSpec(sut.URL, 2, 1000)
	spec.CredentialPool.KeepAccounts = true
	srv := &Server{adapter: load.NewRESTAdapter(2 * time.Second)}
	boot, err := srv.bootstrapAuthFor(aRun(newGuardFor(t, spec)), spec)
	if err != nil {
		t.Fatalf("bootstrapAuthFor: %v", err)
	}
	if err := boot.Prewarm(context.Background(), 2); err != nil {
		t.Fatalf("prewarm: %v", err)
	}
	boot.runTeardown(&runState{live: newLiveView(time.Now)})

	if del := rec.deletedSet(); len(del) != 0 {
		t.Errorf("keep-accounts run deprovisioned %d accounts, want 0 (left alive)", len(del))
	}
}
