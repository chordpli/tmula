package runspec

import (
	"fmt"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

// TestSignIn: what visitors send before the journey is a part of the result only where
// each of them sends it. Everything that a run sends besides is still told.
func TestSignIn(t *testing.T) {
	login := &LoginFlowSpec{
		Graph: domain.ScenarioGraph{
			Nodes: []domain.Node{{ID: "send", APITemplateID: "b"}, {ID: "form", APITemplateID: "a"}},
			Edges: []domain.Edge{{From: "form", To: "send", Weight: 1}},
		},
		Templates: map[domain.ID]domain.APITemplate{"a": {Method: "GET", Path: "/login"}, "b": {Method: "POST", Path: "/login"}},
		Start:     "form",
	}
	signUp := &domain.SignupFlow{
		Steps:    []domain.SignupStep{{ID: "new", Method: "POST", Path: "/users"}},
		Teardown: []domain.SignupStep{{ID: "gone", Method: "DELETE", Path: "/users/{{.subject}}"}},
	}
	for name, c := range map[string]struct {
		pool                  *domain.CredentialPool
		probe                 bool
		studied, before, late string
	}{
		"nobody signs in": {nil, true, "[]", "[]", "[]"},
		"logins": {&domain.CredentialPool{Strategy: domain.CredLogin}, true,
			"[GET /login POST /login]", "[GET /login POST /login]", "[]"},
		"one login for all": {&domain.CredentialPool{Strategy: domain.CredLogin, LoginScope: domain.LoginShared}, true,
			"[]", "[GET /login POST /login]", "[]"},
		"sign-ups": {&domain.CredentialPool{Strategy: domain.CredBootstrapSignup, SignupFlow: signUp}, true,
			"[POST /users]", "[POST /users]", "[DELETE /users/{subject}]"},
		"accounts that stay": {&domain.CredentialPool{Strategy: domain.CredBootstrapSignup, SignupFlow: signUp, KeepAccounts: true}, true,
			"[POST /users]", "[POST /users]", "[]"},
		"a crowd at once": {&domain.CredentialPool{Strategy: domain.CredBootstrapSignup, SignupFlow: signUp}, false,
			"[]", "[POST /users]", "[DELETE /users/{subject}]"},
	} {
		r := shop()
		r.CredentialPool, r.LoginFlow = c.pool, login
		if c.probe {
			r.Probe = &domain.Probe{PeakRPS: 10}
		}
		names := func(nodes []domain.Node) string {
			labels := make([]string, 0, len(nodes))
			for _, n := range nodes {
				if !IsSignIn(n.ID) {
					t.Errorf("%s: %q could be a step of the journey", name, n.ID)
				}
				labels = append(labels, n.Label)
			}
			return fmt.Sprint(labels)
		}
		before, after := r.AroundTheJourney()
		if studied := names(r.SignIn()); studied != c.studied || names(before) != c.before || names(after) != c.late {
			t.Errorf("%s: studied %s, before %v, after %v", name, studied, names(before), names(after))
		}
	}
}
