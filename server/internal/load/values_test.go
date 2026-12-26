package load

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// loginSite gives every login a token of its own and refuses /me without it. login
// decides what the login answers.
func loginSite(t *testing.T, login http.HandlerFunc) (srv *httptest.Server, asked *[]string) {
	t.Helper()
	var mu sync.Mutex
	asked = new([]string)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login", login)
	mux.HandleFunc("GET /me", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*asked = append(*asked, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer t-1" {
			http.Error(w, "who are you?", http.StatusUnauthorized)
		}
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, asked
}

func loginJourney() (domain.ScenarioGraph, map[domain.ID]domain.APITemplate) {
	g := domain.ScenarioGraph{ID: "g", Nodes: []domain.Node{{ID: "login", APITemplateID: "login"}, {ID: "me", APITemplateID: "me"}},
		Edges: []domain.Edge{{From: "login", To: "me", Weight: 1}}}
	return g, map[domain.ID]domain.APITemplate{
		"login": {ID: "login", Method: "POST", Path: "/login", Extract: map[string]string{"token": "$.token"}},
		"me":    {ID: "me", Method: "GET", Path: "/me", Headers: map[string]string{"Authorization": "Bearer {{.token}}"}},
	}
}

func walkOnce(t *testing.T, srv *httptest.Server, g domain.ScenarioGraph, tmpls map[domain.ID]domain.APITemplate, start domain.ID, opts ...RunnerOption) []StepResult {
	t.Helper()
	var out []StepResult
	err := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, tmpls, opts...).
		Walk(context.Background(), Session{Graph: g, Start: start, MaxSteps: 5, User: VirtualUser{ID: "u"}}, func(r StepResult) { out = append(out, r) })
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTokenOfTheLoginStepIsUsed(t *testing.T) {
	// Without a credential pool, the name "token" belongs to the journey. It used to
	// be overwritten with nothing, and every step after the login got a 401.
	srv, _ := loginSite(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"token":"t-1"}`) })
	g, tmpls := loginJourney()
	res := walkOnce(t, srv, g, tmpls, "login")
	if len(res) != 2 || res[1].Resp.StatusCode != http.StatusOK {
		t.Fatalf("the captured token did not reach the next step: %+v", res)
	}
}

func TestAnAnswerWithoutTheValueIsThatStepsFault(t *testing.T) {
	srv, asked := loginSite(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"message":"please confirm your email"}`) })
	g, tmpls := loginJourney()
	login, me := tmpls["login"], tmpls["me"]
	login.Extract, me.Headers = map[string]string{"session": "$.token"}, map[string]string{"Authorization": "Bearer {{.session}}"}
	tmpls["login"], tmpls["me"] = login, me
	res := walkOnce(t, srv, g, tmpls, "login")
	if len(res) != 2 || res[0].Class() != obs.IncompleteClass || res[1].Class() != obs.UnpreparedClass {
		t.Fatalf("want the login incomplete and the next step unprepared, got %+v", res)
	}
	if len(*asked) != 0 {
		t.Errorf("a request without its token was sent all the same: %q", *asked)
	}

	srv, _ = loginSite(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "database is gone", http.StatusInternalServerError)
	})
	if res = walkOnce(t, srv, g, tmpls, "login"); res[0].Class() != "" || res[0].Resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("an error page has no token either, but the 500 is what went wrong: class %q status %d", res[0].Class(), res[0].Resp.StatusCode)
	}
}

func TestEveryVisitorSignsUpUnderTheirOwnName(t *testing.T) {
	var mu sync.Mutex
	type sent struct{ Email, Again, Key, Other string }
	var bodies []sent
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var b sent
		_ = json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		bodies = append(bodies, b)
		mu.Unlock()
	}))
	defer srv.Close()
	g := domain.ScenarioGraph{ID: "g", Nodes: []domain.Node{{ID: "signup", APITemplateID: "signup"}}}
	tmpls := map[domain.ID]domain.APITemplate{"signup": {ID: "signup", Method: "POST", Path: "/signup",
		PayloadTemplate: `{"email":"{{.visitor}}@test","again":"{{.visitor}}@test","key":"{{uuid}}","other":"{{uuid}}"}`}}
	users := make([]VirtualUser, 25)
	for i := range users {
		users[i].ID = fmt.Sprintf("u%d", i)
	}
	for _, run := range []domain.ID{"run-a", "run-b"} {
		if _, err := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, tmpls, WithCorrelationIDs(run, "g")).
			Run(context.Background(), g, "signup", 1, users, 1); err != nil {
			t.Fatal(err)
		}
	}
	names, ids := map[string]bool{}, map[string]bool{}
	for _, b := range bodies {
		names[b.Email], ids[b.Key], ids[b.Other] = true, true, true
		if b.Email != b.Again {
			t.Fatalf("one visitor went by two names: %+v", b)
		}
	}
	if want := 2 * len(users); len(bodies) != want || len(names) != want || len(ids) != 2*want {
		t.Errorf("%d sign-ups with %d names and %d ids, want %d different names and %d different ids", len(bodies), len(names), len(ids), want, 2*want)
	}
}

func TestSelfSignedCertificateNeedsConsent(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // it complains about the refused handshake
	srv.StartTLS()
	defer srv.Close()
	g := domain.ScenarioGraph{ID: "g", Nodes: []domain.Node{{ID: "a", APITemplateID: "a"}}}
	tmpls := map[domain.ID]domain.APITemplate{"a": {ID: "a", Method: "GET", Path: "/"}}
	if res := walkOnce(t, srv, g, tmpls, "a"); res[0].Err == nil || !strings.Contains(res[0].Err.Error(), "certificate") {
		t.Errorf("an unknown certificate was accepted without asking: %+v", res[0])
	}
	if res := walkOnce(t, srv, g, tmpls, "a", WithSkipTLSVerify(true)); res[0].Err != nil || res[0].Resp.StatusCode != http.StatusOK {
		t.Errorf("with consent: %+v", res[0])
	}
}
