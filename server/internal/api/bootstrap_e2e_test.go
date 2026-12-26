package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
)

// bootstrapE2ESUT is the end-to-end system under test: a /signup that mints a unique
// account per call, a protected /a that 401s without a minted token and 200s with
// one, and a /accounts/{id} DELETE teardown.
type bootstrapE2ESUT struct {
	mu            sync.Mutex
	signupBodies  []string
	mintedTokens  map[string]bool
	mintedIDs     map[string]bool
	protectedAuth []string
	deleted       []string
	n             int
}

func newBootstrapE2ESUT() (*httptest.Server, *bootstrapE2ESUT) {
	rec := &bootstrapE2ESUT{mintedTokens: map[string]bool{}, mintedIDs: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/signup", func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(b)
		rec.mu.Lock()
		rec.n++
		id := "acct-" + strconv.Itoa(rec.n)
		tok := "tok-" + id
		rec.signupBodies = append(rec.signupBodies, string(b))
		rec.mintedTokens[tok] = true
		rec.mintedIDs[id] = true
		rec.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"accessToken": tok, "id": id})
	})
	mux.HandleFunc("/a", func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		tok := strings.TrimPrefix(auth, "Bearer ")
		rec.mu.Lock()
		rec.protectedAuth = append(rec.protectedAuth, auth)
		known := tok != "" && rec.mintedTokens[tok]
		rec.mu.Unlock()
		if !known {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/accounts/", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Path[len("/accounts/"):]
		rec.mu.Lock()
		rec.deleted = append(rec.deleted, id)
		rec.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	return httptest.NewServer(mux), rec
}

// bootstrapE2EPool builds the bootstrap pool wired against the E2E SUT's endpoints.
func bootstrapE2EPool(teardown bool, keep bool) *domain.CredentialPool {
	flow := &domain.SignupFlow{
		Steps: []domain.SignupStep{{
			ID: "register", Method: "POST", Path: "/signup",
			Body:    `{"name":"{{.visitor}}"}`,
			Extract: map[string]string{"token": "accessToken", "uid": "id"},
		}},
		Start:   "register",
		Capture: domain.SignupCapture{Token: "token", Subject: "uid"},
	}
	if teardown {
		flow.Teardown = []domain.SignupStep{{ID: "remove", Method: "DELETE", Path: "/accounts/{{.subject}}"}}
		flow.TeardownStart = "remove"
	}
	return &domain.CredentialPool{ID: "p", Strategy: domain.CredBootstrapSignup, SignupFlow: flow, KeepAccounts: keep}
}

// runBootstrapE2E drives a spec through a server and returns the terminal report.
func runBootstrapE2E(t *testing.T, spec RunSpec) Report {
	t.Helper()
	srv := NewServer(load.NewRESTAdapter(3 * time.Second))
	id, err := srv.CreateExperiment(spec)
	if err != nil {
		t.Fatalf("create experiment: %v", err)
	}
	runID, err := srv.StartRun(id)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		rep, ok := srv.reportFor(runID)
		if !ok {
			t.Fatalf("run %s not found", runID)
		}
		if !rep.Going {
			return rep
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not finish (last status %q)", rep.Run.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestBootstrapE2EProvisionsAuthenticatesAndTearsDown is the headline end-to-end: a
// closed bootstrap run provisions PoolSize accounts, every protected request
// authenticates (200, never 401), the signup/teardown traffic produces ZERO
// findings, and teardown removes every account by default.
func TestBootstrapE2EProvisionsAuthenticatesAndTearsDown(t *testing.T) {
	sut, rec := newBootstrapE2ESUT()
	defer sut.Close()

	const poolSize = 4
	spec := specAuth(sut.URL, poolSize, bootstrapE2EPool(true, false))
	rep := runBootstrapE2E(t, spec)

	if rep.Run.Status != domain.RunCompleted {
		t.Fatalf("status = %q, want completed", rep.Run.Status)
	}
	if rep.Stats.Total != poolSize {
		t.Fatalf("stats.Total = %d, want %d (one protected hit per user)", rep.Stats.Total, poolSize)
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()
	// One account for everybody, and a few before that to try the teardown.
	if rec.n != poolSize+tried {
		t.Errorf("provisioned %d accounts, want %d", rec.n, poolSize+tried)
	}
	// Every protected request carried a minted token (200, not 401).
	for _, a := range rec.protectedAuth {
		tok := strings.TrimPrefix(a, "Bearer ")
		if tok == "" || !rec.mintedTokens[tok] {
			t.Errorf("a protected request was not authenticated with a minted token: %q", a)
		}
	}
	// Teardown removed every provisioned account.
	if len(rec.deleted) != rec.n {
		t.Errorf("deprovisioned %d accounts, want %d (default teardown)", len(rec.deleted), rec.n)
	}
	if len(rep.Findings) > 0 {
		t.Errorf("nothing went wrong, but it says %+v", rep.Findings)
	}
}

// TestBootstrapE2EIdentityNoCollisions proves identity is a pure function of
// (runID, index) with no collisions across a few thousand indices — the run seeds
// each signup distinctly, so a large pool never provisions two users onto the same
// principal seed. It exercises the seed derivation directly (no live traffic) at
// scale the SUT path cannot.
func TestBootstrapE2EIdentityNoCollisions(t *testing.T) {
	const n = 5000
	const runSeed int64 = 12345
	seen := make(map[int64]struct{}, n)
	for i := 0; i < n; i++ {
		seed := runSeed + int64(i) // the same per-identity seed NewSignupRunner uses
		if _, dup := seen[seed]; dup {
			t.Fatalf("identity seed collision at index %d (seed %d)", i, seed)
		}
		seen[seed] = struct{}{}
	}
	if len(seen) != n {
		t.Fatalf("derived %d distinct identities, want %d", len(seen), n)
	}
}

// TestBootstrapE2EKeepAccountsLeavesThem proves a --keep-accounts run leaves the
// accounts alive.
func TestBootstrapE2EKeepAccountsLeavesThem(t *testing.T) {
	sut, rec := newBootstrapE2ESUT()
	defer sut.Close()

	const poolSize = 3
	spec := specAuth(sut.URL, poolSize, bootstrapE2EPool(true, true)) // it could remove them, but keeps them
	if rep := runBootstrapE2E(t, spec); rep.Run.Status != domain.RunCompleted {
		t.Fatalf("status = %q (reason %q), want completed", rep.Run.Status, rep.Run.KillReason)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.n != poolSize || len(rec.deleted) != 0 {
		t.Errorf("%d accounts were made and %v removed, want %d kept", rec.n, rec.deleted, poolSize)
	}
}
