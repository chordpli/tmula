package load

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

// TestRunOnceCapturesVariables walks a one-node login flow once and confirms the
// captured response field is returned as an extracted variable.
func TestRunOnceCapturesVariables(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "minted-xyz"})
	}))
	defer srv.Close()

	g := domain.ScenarioGraph{
		ID:    "login",
		Nodes: []domain.Node{{ID: "login", APITemplateID: "tlogin"}},
	}
	tmpls := map[domain.ID]domain.APITemplate{
		"tlogin": {
			Method:          "POST",
			Path:            "/login",
			PayloadTemplate: `{"u":"alice"}`,
			Extract:         map[string]string{"token": "access_token"},
		},
	}
	r := NewRunner(NewRESTAdapter(2*time.Second), srv.URL, tmpls)

	nodeTmpl, err := r.ResolveNodeTemplates(g)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	vars, _, err := r.RunOnceCapture(context.Background(), g, nodeTmpl, "login", 4, VirtualUser{ID: "login-0"}, 1)
	if err != nil {
		t.Fatalf("runOnce: %v", err)
	}
	if vars["token"] != "minted-xyz" {
		t.Errorf("captured token = %q, want %q", vars["token"], "minted-xyz")
	}
}

// TestRunOnceIsFindingsIsolated proves the helper never touches the runner's
// result/event sinks: even with both wired, walking a login flow produces zero
// observations and zero events. This is the load-bearing findings-isolation
// invariant the login/refresh path relies on.
func TestRunOnceIsFindingsIsolated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"tok":"v"}`))
	}))
	defer srv.Close()

	var sinkCalls, eventCalls int64
	g := domain.ScenarioGraph{ID: "login", Nodes: []domain.Node{{ID: "login", APITemplateID: "t"}}}
	tmpls := map[domain.ID]domain.APITemplate{
		"t": {Method: "POST", Path: "/login", Extract: map[string]string{"token": "tok"}},
	}
	r := NewRunner(NewRESTAdapter(2*time.Second), srv.URL, tmpls,
		WithResultSink(func(StepResult) { atomic.AddInt64(&sinkCalls, 1) }),
		WithEventSink(func(StepEvent) { atomic.AddInt64(&eventCalls, 1) }),
	)

	nodeTmpl, err := r.ResolveNodeTemplates(g)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if _, _, err := r.RunOnceCapture(context.Background(), g, nodeTmpl, "login", 4, VirtualUser{ID: "login-0"}, 1); err != nil {
		t.Fatalf("runOnce: %v", err)
	}
	if n := atomic.LoadInt64(&sinkCalls); n != 0 {
		t.Errorf("runOnce hit the result sink %d times, want 0 (findings isolation)", n)
	}
	if n := atomic.LoadInt64(&eventCalls); n != 0 {
		t.Errorf("runOnce hit the event sink %d times, want 0 (findings isolation)", n)
	}
}

// TestRunOnceErrorsOnNon2xx surfaces a failed login (a non-2xx status on a flow
// step) as an error rather than silently returning empty variables, so the caller
// (the login transport) can fail the run instead of authenticating as nobody.
func TestRunOnceErrorsOnNon2xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	g := domain.ScenarioGraph{ID: "login", Nodes: []domain.Node{{ID: "login", APITemplateID: "t"}}}
	tmpls := map[domain.ID]domain.APITemplate{"t": {Method: "POST", Path: "/login"}}
	r := NewRunner(NewRESTAdapter(2*time.Second), srv.URL, tmpls)

	nodeTmpl, err := r.ResolveNodeTemplates(g)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if _, _, err := r.RunOnceCapture(context.Background(), g, nodeTmpl, "login", 4, VirtualUser{ID: "login-0"}, 1); err == nil {
		t.Fatal("runOnce should error on a non-2xx login status")
	}
}

// TestRunOnceCarriesCredentialVars proves the seed credential and per-user vars
// render into the login request, so a login flow can template the principal it is
// minting for (e.g. {{.subject}} in the body).
func TestRunOnceCarriesCredentialVars(t *testing.T) {
	var gotBody atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b := make([]byte, req.ContentLength)
		_, _ = req.Body.Read(b)
		gotBody.Store(string(b))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"tok":"v"}`))
	}))
	defer srv.Close()

	g := domain.ScenarioGraph{ID: "login", Nodes: []domain.Node{{ID: "login", APITemplateID: "t"}}}
	tmpls := map[domain.ID]domain.APITemplate{
		"t": {Method: "POST", Path: "/login", PayloadTemplate: `{"who":"{{.subject}}"}`, Extract: map[string]string{"token": "tok"}},
	}
	r := NewRunner(NewRESTAdapter(2*time.Second), srv.URL, tmpls)

	nodeTmpl, err := r.ResolveNodeTemplates(g)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	user := VirtualUser{ID: "login-3", Cred: domain.Credential{Subject: "bob"}}
	if _, _, err := r.RunOnceCapture(context.Background(), g, nodeTmpl, "login", 4, user, 1); err != nil {
		t.Fatalf("runOnce: %v", err)
	}
	if got, _ := gotBody.Load().(string); got != `{"who":"bob"}` {
		t.Errorf("login body = %q, want the subject rendered", got)
	}
}

// mayUse reports whether a teardown may delete what stands at an address, after a step has brought
// the {{.no}} in it with this answer.
func mayUse(request, path, answer, address, subject string) bool {
	parts := strings.SplitN(request+" ", " ", 3)
	step := domain.APITemplate{Method: parts[0], Path: parts[1], PayloadTemplate: strings.TrimSpace(parts[2]), Extract: map[string]string{"no": path}}
	by := NewRunner(NewRESTAdapter(time.Second), "http://localhost", nil).newSender("run-1-3", "token", nil)
	by.subject, by.own["subject"], by.own["token"] = subject, subject != "", true
	by.saw(step, RenderedRequest{}, []byte(answer), brought{})
	found, _ := ExtractVariables([]byte(answer), step.Extract)
	return by.may(context.Background(), "bye", domain.APITemplate{Method: "DELETE", Path: address}, nil, RenderedRequest{vars: found}) == nil
}

// TestOnlyTheirs: a teardown looked for its accounts with GET /admin/users?q={{.visitor}}. The server
// didn't know the q and answered with everybody, and 16 of 100 accounts that had been there before
// were gone. The answer has to show the visitor next to what is taken from it.
func TestOnlyTheirs(t *testing.T) {
	const theirs = `[{"id":7,"email":"Run-1-3@example.com"},{"id":8,"email":"old@example.com"}]`
	const others = `[{"id":8,"email":"old@example.com"},{"id":7,"email":"run-1-3@example.com"}]`
	for name, c := range map[string]struct {
		request, path, answer string
		fine                  bool
	}{
		"the first one":              {"GET /users?q={{.visitor}}", "0.id", theirs, true},
		"the first one is another":   {"GET /users?q={{.visitor}}", "0.id", others, false},
		"further down":               {"GET /users?email={{.visitor}}@example.com", "data.items.0.user.id", `{"data":{"items":[{"user":{"id":7},"mail":{"to":["run-1-3@example.com"]}}]}}`, true},
		"in the answer, elsewhere":   {"GET /users?q={{.visitor}}", "items.0.id", `{"q":"run-1-3","items":[{"id":8}]}`, false},
		"by a body":                  {`POST /search {"q":"{{ .visitor }}"}`, "0.id", others, false},
		"by a number":                {"GET /orders?user={{.subject}}", "0.id", `[{"id":12,"user":1234567890123456789}]`, true},
		"by a number, another":       {"GET /orders?user={{.subject}}", "0.id", `[{"id":12,"user":12345678901234567890}]`, false},
		"by a number in quotes":      {"GET /orders?user={{.subject}}", "0.id", `[{"id":12,"user":{"id":"1234567890123456789"}}]`, true},
		"nobody is named":            {"GET /orders?user={{.subject}}", "0.id", `[{"id":12}]`, false},
		"no list":                    {"GET /users/find?q={{.visitor}}", "id", `{"id":7,"email":"run-1-3@example.com"}`, true},
		"no list, somebody else":     {"GET /users/find?q={{.visitor}}", "id", `{"id":8,"email":"old@example.com"}`, false},
		"no list, and the question":  {"GET /users/find?q={{.visitor}}", "user.id", `{"q":"run-1-3","user":{"id":8}}`, false},
		"no list, nobody is named":   {"GET /users/find?q={{.visitor}}", "id", `{"id":7}`, false},
		"no list, the last one":      {"GET /admin/users/latest", "id", `{"id":8}`, false},
		"no list, by a body":         {`POST /users/find {"email":"{{.visitor}}@example.com"}`, "id", `{"id":8}`, false},
		"no list, by the number":     {"GET /users/find?no={{.subject}}", "id", `{"id":1234567890123456789}`, true},
		"whoever is there":           {"GET /admin/users?limit=1", "0.id", others, false},
		"the newest":                 {"GET /admin/member/list.do?sort=new", "0.id", theirs, true},
		"their own":                  {"GET /users/me/cards", "0.id", `[{"id":12}]`, true},
		"no people":                  {"GET /coupons?page=1", "0.id", `[{"id":12}]`, true},
		"at an address of their own": {"GET /users/{{.subject}}/orders?page=1", "0.id", `[{"id":12}]`, true},
		"whoever asks":               {"GET /me/orders?status=open", "0.id", `[{"id":12}]`, true},
	} {
		if mayUse(c.request, c.path, c.answer, "/things/{{.no}}", "1234567890123456789") != c.fine {
			t.Errorf("%s: %v", name, !c.fine)
		}
	}
	if mayUse("GET /users?id={{.subject}}", "0.id", `[{"id":8,"nick":""}]`, "/things/{{.no}}", "") {
		t.Error("nobody knows what the account is called, and somebody without a nickname was taken for it")
	}
	// What belongs to whoever asks is theirs. A person on a list isn't.
	if !mayUse("GET /member/friends", "0.id", `[{"id":12}]`, "/friends/{{.no}}", "7") || mayUse("GET /member/friends", "0.id", `[{"id":12}]`, "/users/{{.no}}", "7") {
		t.Error("a friend of the visitor was deleted, or stayed one")
	}

	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path)
		_, _ = w.Write([]byte(others))
	}))
	defer srv.Close()
	g := domain.ScenarioGraph{Nodes: []domain.Node{{ID: "find", APITemplateID: "find"}, {ID: "bye", APITemplateID: "bye"}}, Edges: []domain.Edge{{From: "find", To: "bye", Weight: 1}}}
	steps := map[domain.ID]domain.APITemplate{
		"find": {Method: "GET", Path: "/users?q={{.visitor}}", Extract: map[string]string{"no": "0.id"}},
		"bye":  {Method: "DELETE", Path: "/users/{{.no}}"},
	}
	r, u := NewRunner(NewRESTAdapter(2*time.Second), srv.URL, nil), VirtualUser{ID: "u", Vars: map[string]string{VisitorVar: "run-1-3"}}
	err := r.Teardown(context.Background(), g, steps, "find", 4, u, 1)
	if err == nil || strings.Join(asked, " ") != "GET /users" {
		t.Errorf("%v: %v", asked, err)
	}
	if said := domain.InWords(err); !strings.HasPrefix(said["en"], "GET /users: the visitor's e-mail address or login isn't next to what it has found, so that may be somebody else's. ") ||
		!strings.HasPrefix(said["ko"], "GET /users: 찾은 값 옆에 방문자의 이메일이나 아이디가 없어서 다른 사람의 것일 수 있어요. ") {
		t.Errorf("%q", said)
	}
	if !shows([]byte(others), "1.id", "Run-1-3") {
		t.Error("some servers keep an address in lower case")
	}
	// Signing in deletes nothing.
	if vars, _, err := r.RunOnceCapture(context.Background(), g, steps, "find", 4, u, 1); err != nil || vars["no"] != "8" {
		t.Errorf("%v, %v", vars, err)
	}

	// A sign-up had brought the token of an admin, but none of the visitor. DELETE /me went out
	// with the cookies of the admin and an empty token.
	asked = nil
	steps["bye"] = domain.APITemplate{Method: "DELETE", Path: "/me", Headers: map[string]string{"Authorization": "Bearer {{.token}}"}}
	err = r.Teardown(context.Background(), g, steps, "bye", 4, u, 1)
	if said := domain.InWords(err); len(asked) > 0 || !strings.HasPrefix(said["en"], "DELETE /me: there is no {{.token}} to send with it") || !strings.HasPrefix(said["ko"], "DELETE /me: 함께 보낼 {{.token}} 값이 없어요.") {
		t.Errorf("%v: %q", asked, said)
	}
	if _, _, err = r.RunOnceCapture(context.Background(), g, steps, "bye", 4, u, 1); err != nil || strings.Join(asked, " ") != "DELETE /me" {
		t.Errorf("a login brings the token, and doesn't need one: %v, %v", asked, err)
	}
	u.Cred.Secret, asked = "t-1", nil
	if err = r.Teardown(context.Background(), g, steps, "bye", 4, u, 1); err != nil || strings.Join(asked, " ") != "GET /me DELETE /me" {
		t.Errorf("%v: %v", asked, err)
	}
}

// TestSomebodysNumber: the run made the accounts 11 to 64, and the server answered a search with
// everybody. The first of them was 34 years old, so the visitor with the number 34 deleted them.
func TestSomebodysNumber(t *testing.T) {
	const first = `{"id":1,"email":"admin@corp.example","name":"Admin",`
	for answer, want := range map[string]bool{
		first + `"age":34}`:                           false,
		first + `"points":"34"}`:                      false,
		first + `"loginCount":34}`:                    false,
		first + `"userLevel":34}`:                     false,
		first + `"company":{"id":34}}`:                false,
		first + `"user":{"age":34}}`:                  false,
		first + `"members":34}`:                       false,
		first + `"users":[34,35]}`:                    false,
		first + `"friends":[{"userId":34}]}`:          false,
		first + `"no":34}`:                            false,
		first + `"memberNo":"134"}`:                   false,
		first + `"memberNo":34}`:                      true,
		first + `"member_no":"34"}`:                   true,
		first + `"user":34}`:                          true,
		first + `"user":{"id":34}}`:                   true,
		first + `"account":{"profile":{"uid":"34"}}}`: true,
		first + `"회원번호":34}`:                          true,
	} {
		if got := showsID([]byte(`[`+answer+`]`), "0.id", "34"); got != want {
			t.Errorf("%s: %v", answer, got)
		}
	}
	if !showsID([]byte(`[{"id":34,"name":"Kim"}]`), "0.id", "34") || !showsID([]byte(`{"items":[{"user":{"no":"34"}}]}`), "items.0.user.no", "34") {
		t.Error("it is what the path takes out")
	}
	if showsID([]byte(`[{"id":"","user":""}]`), "0.id", "") || showsID([]byte(`no JSON`), "0.id", "34") {
		t.Error("nothing is nobody's number")
	}
}

// TestWhatWasAskedFor: the owner of a thing may be one of 34 salespeople, unless that is what the
// request has asked for with the number of the visitor.
func TestWhatWasAskedFor(t *testing.T) {
	const first = `[{"id":900,"name":"Site",`
	for _, c := range []struct {
		request, answer string
		want            bool
	}{
		{"GET /workspaces?ownerId={{.subject}}", first + `"ownerId":34}]`, true},
		{"GET /workspaces?ownerId={{.subject}}", first + `"owner_id":"34"}]`, true},
		{"GET /workspaces?ownerId={{.subject}}", first + `"owner":{"id":34}}]`, true},
		{"GET /workspaces?owner={{.subject}}&size=20", first + `"owner":{"id":34}}]`, true},
		{"GET /workspaces?filter[created_by]={{.subject}}", first + `"createdBy":34}]`, true},
		{`POST /workspaces/search {"where":{"writerNo":{{.subject}}}}`, first + `"writerNo":34}]`, true},
		{"GET /workspaces?usrId={{.subject}}", first + `"usrId":"34"}]`, true},
		{"GET /workspaces?member_srl={{.subject}}", first + `"member_srl":34}]`, true},
		{"GET /workspaces?owner=34&q={{.subject}}", first + `"owner":34}]`, false}, // the 34 is in the file
		{"GET /workspaces?q={{.subject}}", first + `"ownerId":34}]`, false},
		{"GET /workspaces?user={{.visitor}}", first + `"createdBy":34}]`, false},
		{"GET /workspaces?ownerId={{.subject}}", first + `"ownerId":35,"age":34}]`, false},
		{"GET /workspaces?id={{.subject}}", first + `"company":{"id":34}}]`, false},
		{"GET /workspaces?no={{.subject}}", first + `"no":34}]`, false},
	} {
		if mayUse(c.request, "0.id", c.answer, "/workspaces/{{.no}}", "34") != c.want {
			t.Errorf("%s, %s: %v", c.request, c.answer, !c.want)
		}
	}
}

// TestATeardownThatLogsIn: an admin made the accounts, and the token of the sign-up was the admin's.
// The teardown logged in as the visitor and sent DELETE /me, but with the token of the admin.
func TestATeardownThatLogsIn(t *testing.T) {
	answer, sent := `{"token":"theirs"}`, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			sent += r.Header.Get("Authorization") + ", "
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	g := domain.ScenarioGraph{Nodes: []domain.Node{{ID: "in", APITemplateID: "in"}, {ID: "bye", APITemplateID: "bye"}}, Edges: []domain.Edge{{From: "in", To: "bye", Weight: 1}}}
	bearer := map[string]string{"Authorization": "Bearer {{.token}}"}
	steps := map[domain.ID]domain.APITemplate{
		"in":  {Method: "POST", Path: "/login", PayloadTemplate: `{"email":"{{.visitor}}@example.com"}`, Extract: map[string]string{"token": "token"}},
		"bye": {Method: "DELETE", Path: "/me", Headers: bearer},
	}
	r := NewRunner(NewRESTAdapter(2*time.Second), srv.URL, nil)
	u := VirtualUser{ID: "u", Vars: map[string]string{VisitorVar: "run-1-3"}, Cred: domain.Credential{Subject: "7", Secret: "admin"}}
	if err := r.Teardown(context.Background(), g, steps, "in", 4, u, 1); err != nil || sent != "Bearer theirs, " {
		t.Errorf("sent %q, %v", sent, err)
	}
	if u.Cred.Secret != "admin" {
		t.Error("the login of the next teardown is another one")
	}
	// A login that brings nothing is no reason to go on as the admin.
	sent, answer = "", `{"token":""}`
	if err := r.Teardown(context.Background(), g, steps, "in", 4, u, 1); err == nil || sent != "" || !strings.Contains(err.Error(), "there is no {{.token}} to send with it") {
		t.Errorf("sent %q, %v", sent, err)
	}
	// Neither goes a password for a token when somebody signs in: this one is asked for a code.
	sent, answer = "", `{"token":"half"}`
	kim := VirtualUser{ID: "u", Vars: map[string]string{VisitorVar: "run-1-3"}, Cred: domain.Credential{Subject: "kim", Secret: "my-password"}}
	if _, _, err := r.RunOnceCapture(context.Background(), g, steps, "in", 4, kim, 1); err != nil || sent != "Bearer half, " {
		t.Errorf("sent %q, %v", sent, err)
	}
	// One that brings something else changes nothing.
	answer = `{"token":"theirs","csrf":"c-1"}`
	steps["in"] = domain.APITemplate{Method: "GET", Path: "/form", Extract: map[string]string{"csrf": "csrf"}}
	sent = ""
	if err := r.Teardown(context.Background(), g, steps, "in", 4, u, 1); err != nil || sent != "Bearer admin, " {
		t.Errorf("sent %q, %v", sent, err)
	}
}
