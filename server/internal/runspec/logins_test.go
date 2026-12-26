package runspec_test

import (
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/runspec"
)

// Every way to log in, on one machine and on several: what works, and what the user is told
// about the rest.
func TestLoginsOnOneMachineAndOnSeveral(t *testing.T) {
	const wantOK = "" // sentinel: Validate returns nil

	// sub-spec builders, kept inline so each case is self-contained.
	loginFlow := func() *runspec.LoginFlowSpec {
		return &runspec.LoginFlowSpec{
			Graph:     domain.ScenarioGraph{ID: "login", Nodes: []domain.Node{{ID: "login", APITemplateID: "tlogin"}}},
			Templates: map[domain.ID]domain.APITemplate{"tlogin": {Method: "POST", Path: "/login", Extract: map[string]string{"token": "access_token"}}},
			Start:     "login",
			TokenVar:  "token",
		}
	}
	loginID := domain.ID("login")
	signupWithTeardown := func() *domain.SignupFlow {
		return &domain.SignupFlow{
			Steps:    []domain.SignupStep{{ID: "signup", Method: "POST", Path: "/signup"}},
			Capture:  domain.SignupCapture{Token: "access_token"},
			Teardown: []domain.SignupStep{{ID: "remove", Method: "DELETE", Path: "/u/{{.subject}}"}},
		}
	}
	signupNoTeardown := func() *domain.SignupFlow {
		return &domain.SignupFlow{
			Steps:   []domain.SignupStep{{ID: "signup", Method: "POST", Path: "/signup"}},
			Capture: domain.SignupCapture{Token: "access_token"},
		}
	}
	sourceRef := func() *domain.CredentialSourceRef {
		return &domain.CredentialSourceRef{File: "creds.csv", Format: "csv"}
	}
	mintSpec := func() *domain.MintSpec {
		return &domain.MintSpec{Alg: domain.MintHS256, SecretEncoding: domain.MintEncodingRaw, Key: &domain.CredentialSourceRef{Env: "K"}, TTL: 3600_000_000_000}
	}
	execSpec := func() *domain.ExecSpec {
		return &domain.ExecSpec{Command: []string{"/bin/echo", "tok"}}
	}

	cases := []struct {
		name    string
		pool    *domain.CredentialPool
		flow    *runspec.LoginFlowSpec
		workers bool
		want    string
	}{
		{
			name: "nil pool is unauthenticated and valid",
			pool: nil,
			want: wantOK,
		},
		{
			name: "inline pool, no workers",
			pool: &domain.CredentialPool{ID: "p", Strategy: domain.CredPool, Entries: []domain.Credential{{Subject: "u0", Secret: "t0"}}},
			want: wantOK,
		},
		{
			name:    "inline pool + workers rejected",
			pool:    &domain.CredentialPool{ID: "p", Strategy: domain.CredPool, Entries: []domain.Credential{{Subject: "u0", Secret: "t0"}}},
			workers: true,
			want:    "Put the tokens into a file or a variable that every machine has",
		},
		{
			name: "source pool, no workers rejected",
			pool: &domain.CredentialPool{ID: "p", Strategy: domain.CredPool, Source: sourceRef()},
			want: "Run the scenario without --engine",
		},
		{
			name:    "source pool + workers allowed (distributed carve-out)",
			pool:    &domain.CredentialPool{ID: "p", Strategy: domain.CredPool, Source: sourceRef()},
			workers: true,
			want:    wantOK,
		},
		{
			name: "login pool with flow, no workers",
			pool: &domain.CredentialPool{ID: "p", Strategy: domain.CredLogin, LoginFlowID: &loginID},
			flow: loginFlow(),
			want: wantOK,
		},
		{
			name: "login pool without flow rejected",
			pool: &domain.CredentialPool{ID: "p", Strategy: domain.CredLogin, LoginFlowID: &loginID},
			flow: nil,
			want: "needs a loginFlow",
		},
		{
			name:    "login pool + workers rejected (login-specific message)",
			pool:    &domain.CredentialPool{ID: "p", Strategy: domain.CredLogin, LoginFlowID: &loginID},
			flow:    loginFlow(),
			workers: true,
			want:    "Send them from one",
		},
		{
			name: "bootstrap with teardown, no workers",
			pool: &domain.CredentialPool{ID: "p", Strategy: domain.CredBootstrapSignup, SignupFlow: signupWithTeardown()},
			want: wantOK,
		},
		{
			name: "bootstrap keep-accounts, no teardown, no workers",
			pool: &domain.CredentialPool{ID: "p", Strategy: domain.CredBootstrapSignup, SignupFlow: signupNoTeardown(), KeepAccounts: true},
			want: wantOK,
		},
		{
			name: "bootstrap no signupFlow rejected",
			pool: &domain.CredentialPool{ID: "p", Strategy: domain.CredBootstrapSignup, BootstrapFlowID: &loginID},
			want: "needs a signupFlow",
		},
		{
			name: "bootstrap no teardown no keep rejected",
			pool: &domain.CredentialPool{ID: "p", Strategy: domain.CredBootstrapSignup, SignupFlow: signupNoTeardown()},
			want: "add --keep-accounts",
		},
		{
			name:    "bootstrap + workers rejected (bootstrap-specific message)",
			pool:    &domain.CredentialPool{ID: "p", Strategy: domain.CredBootstrapSignup, SignupFlow: signupWithTeardown()},
			workers: true,
			want:    "Send them from one",
		},
		{
			name: "mint pool, no workers",
			pool: &domain.CredentialPool{ID: "p", Strategy: domain.CredMint, Mint: mintSpec()},
			want: wantOK,
		},
		{
			// P4: mint fans out by shipping only its key REFERENCE (the worker resolves
			// the key locally and signs per global index), so mint+workers is ALLOWED.
			name:    "mint pool + workers allowed (ships only the key reference)",
			pool:    &domain.CredentialPool{ID: "p", Strategy: domain.CredMint, Mint: mintSpec()},
			workers: true,
			want:    wantOK,
		},
		{
			name: "exec pool, no workers",
			pool: &domain.CredentialPool{ID: "p", Strategy: domain.CredExec, Exec: execSpec()},
			want: wantOK,
		},
		{
			name:    "exec pool + workers rejected",
			pool:    &domain.CredentialPool{ID: "p", Strategy: domain.CredExec, Exec: execSpec()},
			workers: true,
			want:    "Send them from one",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := minimalSpec("http://127.0.0.1:1")
			s.CredentialPool = tc.pool
			s.LoginFlow = tc.flow
			if tc.pool != nil {
				s.Experiment.Params.AuthStrategy = tc.pool.Strategy
			}
			if tc.workers {
				s.Workers = []string{"127.0.0.1:65535"}
			}
			err := s.Validate()
			if tc.want == wantOK {
				if err != nil {
					t.Fatalf("Validate() = %q, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate() = nil, want %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Validate() = %q, want something like %q", err, tc.want)
			}
		})
	}
}
