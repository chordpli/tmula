package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/runspec"
)

// oauthSUT is a system under test exposing a single /oauth/token endpoint that
// handles BOTH the password grant (login) and the refresh_token grant (mid-run
// refresh), plus a protected /a endpoint. It counts each grant type so a test can
// prove a real grant_type=refresh_token exchange fired (or did not).
type oauthSUT struct {
	mu           sync.Mutex
	passwordHits int            // grant_type=password (login)
	refreshHits  int            // grant_type=refresh_token (mid-run refresh)
	minted       int            // total access tokens minted
	uses         map[string]int // per-access-token request count
	expireAt     int            // an access token 401s after this many uses (0 = never)
	authSeen     []string
}

func newOAuthSUT(expireAt int) (*httptest.Server, *oauthSUT) {
	st := &oauthSUT{uses: map[string]int{}, expireAt: expireAt}
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		grant := r.PostFormValue("grant_type")
		st.mu.Lock()
		switch grant {
		case "refresh_token":
			st.refreshHits++
		default:
			st.passwordHits++
		}
		st.minted++
		access := "acc-" + itoa(st.minted)
		refresh := "ref-" + itoa(st.minted)
		st.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  access,
			"refresh_token": refresh,
			"expires_in":    3600,
			"user":          "principal",
		})
	})
	mux.HandleFunc("/a", func(w http.ResponseWriter, r *http.Request) {
		tok := bearer(r)
		st.mu.Lock()
		st.authSeen = append(st.authSeen, tok)
		st.uses[tok]++
		used := st.uses[tok]
		exp := st.expireAt
		st.mu.Unlock()
		if tok == "" || (exp > 0 && used > exp) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return httptest.NewServer(mux), st
}

func bearer(r *http.Request) string {
	const p = "Bearer "
	h := r.Header.Get("Authorization")
	if len(h) > len(p) && h[:len(p)] == p {
		return h[len(p):]
	}
	return ""
}

// oauthLoginFlowSpec builds the standalone OAuth2 password-grant login flow used by
// the run specs below: a single form-encoded POST to /oauth/token carrying
// grant_type=password, with auto-detected token/refresh capture.
func oauthLoginFlowSpec() *runspec.LoginFlowSpec {
	return &runspec.LoginFlowSpec{
		Graph: domain.ScenarioGraph{ID: "login", Nodes: []domain.Node{{ID: "token", APITemplateID: "ttoken"}}},
		Templates: map[domain.ID]domain.APITemplate{
			"ttoken": {
				Method:          "POST",
				Path:            "/oauth/token",
				Headers:         map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
				PayloadTemplate: "grant_type=password&username=u&password=p&client_id=c&client_secret=s&scope=read",
			},
		},
		Start: "token",
	}
}

// specOAuthLogin builds a closed login run whose login flow is the OAuth2 password
// grant, so the refresh template is auto-derivable and a mid-run 401 triggers a real
// grant_type=refresh_token exchange.
func specOAuthLogin(sutURL string, userCount int) RunSpec {
	flow := oauthLoginFlowSpec()
	return RunSpec{
		Experiment: domain.Experiment{
			Name: "oauth", TargetEnvID: "e", ScenarioGraphID: "g",
			Params: domain.ExperimentParams{VirtualUserCount: userCount, AuthStrategy: domain.CredLogin},
		},
		TargetEnv: domain.TargetEnv{
			BaseURL: sutURL, Allowlist: []string{"127.0.0.1"},
			RateCap: domain.RateCap{MaxRPS: 10000, MaxConcurrency: 1000}, EnvClass: domain.EnvDev,
		},
		Graph:     domain.ScenarioGraph{ID: "g", Nodes: []domain.Node{{ID: "a", APITemplateID: "ta"}}},
		Templates: map[domain.ID]domain.APITemplate{"ta": {Method: "GET", Path: "/a", Headers: map[string]string{"Authorization": "Bearer {{.token}}"}}},
		Start:     "a", MaxSteps: 1, UserCount: userCount, Seed: 1,
		CredentialPool: &domain.CredentialPool{ID: "p", Strategy: domain.CredLogin, LoginFlowID: idp("login")},
		LoginFlow:      flow,
	}
}

// TestOAuthRefreshGrantFiresMidRun pins test 8: an OAuth2 login run whose access
// token 401s mid-run recovers via a REAL grant_type=refresh_token exchange (not a
// re-login), retries once and 200s, and nothing counts as an error. The token endpoint
// must see at least one refresh_token grant.
func TestOAuthRefreshGrantFiresMidRun(t *testing.T) {
	sut, st := newOAuthSUT(1) // each access token 401s after a single use
	defer sut.Close()

	// Two steps per user: the first use consumes the access token, the second must
	// refresh via the refresh_token grant.
	spec := specOAuthLogin(sut.URL, 2)
	spec.Graph = domain.ScenarioGraph{ID: "g",
		Nodes: []domain.Node{{ID: "a", APITemplateID: "ta"}, {ID: "b", APITemplateID: "ta"}},
		Edges: []domain.Edge{{From: "a", To: "b", Weight: 1}},
	}
	spec.MaxSteps = 4

	rep := runInProcess(t, spec, 5*time.Second)
	if rep.Run.Status != domain.RunCompleted {
		t.Fatalf("status = %q, want completed (reason %q)", rep.Run.Status, rep.Run.KillReason)
	}
	if rep.Stats.Errors > 0 || len(rep.Findings) > 0 {
		t.Errorf("the target is fine, but there are %d errors and it says %+v", rep.Stats.Errors, rep.Findings)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.refreshHits == 0 {
		t.Errorf("no grant_type=refresh_token exchange fired; password=%d refresh=%d (expected a real refresh grant on mid-run 401)", st.passwordHits, st.refreshHits)
	}
}
