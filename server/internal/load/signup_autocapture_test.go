package load

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

// signupFlowNoCapture is a one-step signup flow with NO explicit capture (empty
// TokenVar, no extract) — it relies on auto-detection of the signup response.
func signupFlowNoCapture() SignupFlow {
	return SignupFlow{
		Graph:     domain.ScenarioGraph{ID: "signup", Nodes: []domain.Node{{ID: "register", APITemplateID: "t_register"}}},
		Templates: map[domain.ID]domain.APITemplate{"t_register": {Method: "POST", Path: "/signup"}},
		Start:     "register",
		// TokenVar deliberately empty: auto-detect.
	}
}

// TestSignupAutoDetectsToken provisions an account from a signup flow that declares
// no explicit capture: the runner falls back to DetectCredential on the response.
func TestSignupAutoDetectsToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"access_token":"auto-signup-tok","id":"acct-1"}`))
	}))
	defer srv.Close()

	r := NewRunner(NewRESTAdapter(2*time.Second), srv.URL, signupFlowNoCapture().Templates)
	signup, err := NewSignupRunner(r, signupFlowNoCapture(), 1)
	if err != nil {
		t.Fatalf("build signup runner: %v", err)
	}
	cred, err := signup(context.Background(), 0)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if cred.Secret != "auto-signup-tok" {
		t.Errorf("secret = %q, want %q", cred.Secret, "auto-signup-tok")
	}
	// An answer may name others as well, and accounts are deleted by this.
	if cred.Subject != "" {
		t.Errorf("subject = %q, but nobody said where it stands", cred.Subject)
	}
}

// TestTheTokenOfAFormIsNoLogin: after a sign-up a browser may fetch a new token for its forms.
func TestTheTokenOfAFormIsNoLogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"token":"form-tok","headerName":"X-CSRF-TOKEN","parameterName":"_csrf"}`))
			return
		}
		_, _ = w.Write([]byte(`{"token":"signup-tok"}`))
	}))
	defer srv.Close()

	graph, steps := stepsOf([]string{"GET /csrf -> csrf=token", "POST /signup?_csrf={{.csrf}} | X-CSRF-Token: {{.csrf}}", "GET /auth/csrf -> csrf=token"})
	signup, err := NewSignupRunner(NewRunner(NewRESTAdapter(2*time.Second), srv.URL, steps), SignupFlow{Graph: graph, Templates: steps, Start: "s0"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if cred, err := signup(context.Background(), 0); err != nil || cred.Secret != "signup-tok" {
		t.Errorf("%q, %v", cred.Secret, err)
	}
}

// TestTheTokenOfAnEarlierStep: the answer to the sign-up has the token, and the id only comes with
// a later request that sends it. Nobody has to name the token for that.
func TestTheTokenOfAnEarlierStep(t *testing.T) {
	for name, c := range map[string]struct {
		later, cookie string // what the later request answers besides
		by, want      string // the header the token goes into, and the one the visitor goes on with
	}{
		"the only one":        {``, "", "Authorization: Bearer {{.token}}", "first"},
		"a cookie is no news": {``, "sid=s-1", "Authorization: Bearer {{.token}}", "first"},
		"the last one counts": {`,"token":"second"`, "", "Authorization: Bearer {{.token}}", "second"},
		"nobody needs it":     {`,"token":"second"`, "", "X-Trace: 7", "second"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost:
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"token":"first"}`))
			case r.URL.Path == "/config":
				_, _ = w.Write([]byte(`{"theme":"dark"}`))
			case r.Header.Get("Authorization") == "" && r.Header.Get("X-Trace") == "" || r.Header.Get("Authorization") == "Bearer ":
				w.WriteHeader(http.StatusUnauthorized)
			default:
				w.Header().Set("Set-Cookie", c.cookie)
				_, _ = w.Write([]byte(`{"id":"184467"` + c.later + `}`))
			}
		}))
		signedUp := func(subject string, lines ...string) (domain.Credential, error) {
			graph, steps := stepsOf(lines)
			signup, err := NewSignupRunner(NewRunner(NewRESTAdapter(2*time.Second), srv.URL, steps), SignupFlow{Graph: graph, Templates: steps, Start: "s0", SubjectVar: subject}, 1)
			if err != nil {
				t.Fatal(err)
			}
			return signup(context.Background(), 0)
		}
		const first = `POST /signup {"email":"{{.visitor}}@example.com"}`
		cred, err := signedUp("id", first, "GET /me | "+c.by+" -> id")
		if c.want == "first" { // it says whose account that is, whatever comes last
			if cred, err := signedUp("", first, "GET /me | "+c.by, "GET /config"); err != nil || cred.Secret != "first" || !cred.Made {
				t.Errorf("%s, and a page after it: %+v, %v", name, cred, err)
			}
		}
		srv.Close()
		if err != nil || cred.Secret != c.want || cred.Subject != "184467" || cred.Made != (c.by != "X-Trace: 7") || cred.Others != "" {
			t.Errorf("%s: %+v, %v", name, cred, err)
		}
	}
}

// TestTheirOwnNameForSomethingElse: a flow may call the token of its form {{.token}}. What it is logged in
// with doesn't take its place in the steps that follow.
func TestTheirOwnNameForSomethingElse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"token":"form-1"}`))
			return
		}
		if body, _ := io.ReadAll(r.Body); !strings.Contains(string(body), `"_csrf":"form-1"`) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, `{"accessToken":"for %s"}`, r.URL.Path)
	}))
	defer srv.Close()
	graph, steps := stepsOf([]string{"GET /csrf -> token", `POST /signup {"email":"{{.visitor}}@example.com","_csrf":"{{.token}}"}`, `POST /signup/finish {"email":"{{.visitor}}@example.com","_csrf":"{{.token}}"}`})
	signup, err := NewSignupRunner(NewRunner(NewRESTAdapter(2*time.Second), srv.URL, steps), SignupFlow{Graph: graph, Templates: steps, Start: "s0"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if cred, err := signup(context.Background(), 0); err != nil || cred.Secret != "for /signup/finish" {
		t.Errorf("%q, %v", cred.Secret, err)
	}
}

// TestSignupAutoDetectFailsWhenNothingFound errors when a signup flow declares no
// explicit capture and the response carries nothing detectable.
func TestSignupAutoDetectFailsWhenNothingFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"message":"created","count":1}`))
	}))
	defer srv.Close()

	r := NewRunner(NewRESTAdapter(2*time.Second), srv.URL, signupFlowNoCapture().Templates)
	signup, err := NewSignupRunner(r, signupFlowNoCapture(), 1)
	if err != nil {
		t.Fatalf("build signup runner: %v", err)
	}
	if _, err := signup(context.Background(), 0); err == nil {
		t.Fatal("expected an error when no token can be auto-detected from the signup response")
	}
}

// TestSignupExplicitCaptureWinsOverAutoDetect proves an explicit TokenVar takes the
// captured variable even when the response also carries an auto-detectable field.
func TestSignupExplicitCaptureWinsOverAutoDetect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"custom":"explicit-tok","access_token":"auto-tok"}`))
	}))
	defer srv.Close()

	flow := SignupFlow{
		Graph:     domain.ScenarioGraph{ID: "signup", Nodes: []domain.Node{{ID: "register", APITemplateID: "t_register"}}},
		Templates: map[domain.ID]domain.APITemplate{"t_register": {Method: "POST", Path: "/signup", Extract: map[string]string{"tok": "custom"}}},
		Start:     "register",
		TokenVar:  "tok",
	}
	r := NewRunner(NewRESTAdapter(2*time.Second), srv.URL, flow.Templates)
	signup, err := NewSignupRunner(r, flow, 1)
	if err != nil {
		t.Fatalf("build signup runner: %v", err)
	}
	cred, err := signup(context.Background(), 0)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if cred.Secret != "explicit-tok" {
		t.Errorf("secret = %q, want the explicitly captured token (%q)", cred.Secret, "explicit-tok")
	}
}
