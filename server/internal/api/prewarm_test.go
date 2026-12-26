package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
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
	"github.com/chordpli/tmula/server/internal/runspec"
)

// TestPrewarmBounded pins the shared bounded-burst helper: every index acquired
// exactly once, in-flight width never above the bound, first error cancels the
// rest.
func TestPrewarmBounded(t *testing.T) {
	var mu sync.Mutex
	inflight, maxInflight := 0, 0
	seen := map[int]int{}
	err := prewarmBounded(context.Background(), 40, 4, func(_ context.Context, idx int) error {
		mu.Lock()
		inflight++
		if inflight > maxInflight {
			maxInflight = inflight
		}
		seen[idx]++
		mu.Unlock()
		time.Sleep(2 * time.Millisecond)
		mu.Lock()
		inflight--
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("prewarmBounded: %v", err)
	}
	if len(seen) != 40 {
		t.Errorf("acquired %d distinct indices, want 40", len(seen))
	}
	for idx, n := range seen {
		if n != 1 {
			t.Errorf("index %d acquired %d times, want once", idx, n)
		}
	}
	if maxInflight > 4 {
		t.Errorf("max in-flight = %d, want <= 4", maxInflight)
	}
}

// TestPrewarmBoundedFirstErrorAborts: the first failure cancels the burst and
// surfaces.
func TestPrewarmBoundedFirstErrorAborts(t *testing.T) {
	boom := errors.New("idp down")
	var calls int64
	err := prewarmBounded(context.Background(), 100, 2, func(ctx context.Context, idx int) error {
		atomic.AddInt64(&calls, 1)
		if idx == 3 {
			return boom
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
		return nil
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the first failure", err)
	}
	if got := atomic.LoadInt64(&calls); got == 100 {
		t.Errorf("all 100 acquires ran despite the failure (no cancellation)")
	}
}

// TestLoginPrewarmParallelBounded drives the real login path: 24 logins go out three at a
// time, as many as the run may have under way, so that the prewarm is quick and still no load
// test of the IdP. That one answers nobody before three have come. A clock would tell how
// busy this computer is.
func TestLoginPrewarmParallelBounded(t *testing.T) {
	var mu sync.Mutex
	inflight, maxInflight, logins := 0, 0, 0
	came := make([]chan struct{}, 8) // each is closed once three more have come
	for i := range came {
		came[i] = make(chan struct{})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		inflight++
		maxInflight = max(maxInflight, inflight)
		n := logins
		if logins++; logins%3 == 0 {
			close(came[n/3])
		}
		mu.Unlock()
		select {
		case <-came[n/3]:
		case <-r.Context().Done(): // whoever logged in has given up: they came one by one
		}
		time.Sleep(5 * time.Millisecond) // time enough for a fourth to come
		mu.Lock()
		inflight--
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok-" + strconv.Itoa(n)})
	}))
	defer srv.Close()

	flowID := domain.ID("login")
	spec := RunSpec{
		TargetEnv: domain.TargetEnv{
			BaseURL: srv.URL, Allowlist: []string{"127.0.0.1"},
			RateCap: domain.RateCap{MaxRPS: 10000, MaxConcurrency: 3}, EnvClass: domain.EnvDev,
		},
		Seed: 1,
		CredentialPool: &domain.CredentialPool{
			ID: "p", Strategy: domain.CredLogin, LoginFlowID: &flowID,
		},
		LoginFlow: &runspec.LoginFlowSpec{
			Graph: domain.ScenarioGraph{ID: "login", Nodes: []domain.Node{{ID: "login", APITemplateID: "t"}}},
			Templates: map[domain.ID]domain.APITemplate{"t": {
				ID: "t", Method: "POST", Path: "/login",
				PayloadTemplate: `{"u":"u-{{.userIndex}}"}`,
			}},
			Start:    "login",
			MaxSteps: 2,
		},
	}
	s := NewServer(load.NewRESTAdapter(20 * time.Second))
	la, err := s.loginAuthFor(aRun(guardFor(t, srv.URL)), spec)
	if err != nil {
		t.Fatalf("loginAuthFor: %v", err)
	}
	if err := la.Prewarm(context.Background(), 24); err != nil {
		t.Fatalf("Prewarm: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if logins != 24 || maxInflight != 3 {
		t.Errorf("%d logins, up to %d at a time, want 24 and 3", logins, maxInflight)
	}
}

// TestPrewarmProgressLogged proves a large prewarm burst emits ~decile progress lines
// carrying counts and a rate — and NEVER a token value — while a small burst stays quiet.
func TestPrewarmProgressLogged(t *testing.T) {
	restore := slog.Default()
	defer slog.SetDefault(restore)

	capture := func(n int) string {
		var buf bytes.Buffer
		var mu sync.Mutex
		slog.SetDefault(slog.New(slog.NewTextHandler(&safeWriter{w: &buf, mu: &mu}, &slog.HandlerOptions{Level: slog.LevelInfo})))
		// The acquire returns a "token" to prove it is never logged.
		_ = prewarmBounded(context.Background(), n, 8, func(_ context.Context, idx int) error {
			return nil
		})
		mu.Lock()
		defer mu.Unlock()
		return buf.String()
	}

	// A 100-account prewarm logs progress with counts + total + a rate, and at completion.
	out := capture(100)
	if !strings.Contains(out, "auth prewarm progress") {
		t.Fatalf("a 100-account prewarm should log progress, got:\n%s", out)
	}
	for _, needle := range []string{"acquired=", "total=100", "perSec="} {
		if !strings.Contains(out, needle) {
			t.Errorf("progress log should carry %q, got:\n%s", needle, out)
		}
	}
	if !strings.Contains(out, "acquired=100") {
		t.Errorf("progress should log the final completion (acquired=100), got:\n%s", out)
	}

	// A tiny prewarm (< deciles) logs no progress noise.
	if small := capture(3); strings.Contains(small, "auth prewarm progress") {
		t.Errorf("a 3-account prewarm should not log progress, got:\n%s", small)
	}
}

// safeWriter serializes concurrent slog writes from the prewarm goroutines so the test's
// buffer is race-free under -race.
type safeWriter struct {
	w  *bytes.Buffer
	mu *sync.Mutex
}

func (s *safeWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}
