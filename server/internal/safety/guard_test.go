package safety

import (
	"errors"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

func newTestGuard(t *testing.T) *Guard {
	t.Helper()
	g, err := NewGuard(Config{
		Allowlist:      []string{"localhost", "*.staging.internal"},
		MaxRPS:         2,
		MaxConcurrency: 2,
	})
	if err != nil {
		t.Fatalf("new guard: %v", err)
	}
	return g
}

func TestAllowHost(t *testing.T) {
	g := newTestGuard(t)
	ok := []string{"http://localhost:8080/x", "https://api.staging.internal/v1"}
	for _, u := range ok {
		if err := g.AllowHost(u); err != nil {
			t.Errorf("AllowHost(%q) = %v, want nil", u, err)
		}
	}
	bad := []string{"http://evil.com/x", "https://prod.internal/", "http://staging.internal"}
	for _, u := range bad {
		if err := g.AllowHost(u); err == nil {
			t.Errorf("AllowHost(%q) = nil, want error", u)
		}
	}
}

func TestRateCap(t *testing.T) {
	g := newTestGuard(t) // MaxRPS=2
	now := time.Unix(0, 0)
	g.setClock(func() time.Time { return now })

	if err := g.Reserve(); err != nil {
		t.Fatalf("reserve 1: %v", err)
	}
	g.Release()
	if err := g.Reserve(); err != nil {
		t.Fatalf("reserve 2: %v", err)
	}
	g.Release()
	// Two went out in the same moment.
	err := g.Reserve()
	var le *LimitError
	if !errors.As(err, &le) || le.Kind != "rps" {
		t.Fatalf("reserve 3 should be rps limited, got %v", err)
	}
	// A second later there is room again.
	now = now.Add(aSecond)
	if err := g.Reserve(); err != nil {
		t.Fatalf("reserve after a second: %v", err)
	}
}

// TestNoSecondSeesMoreThanTheLimit: the budget used to fill up in quiet moments, and then
// twice as many went out in one second. The limit is there for a server that can't take it.
func TestNoSecondSeesMoreThanTheLimit(t *testing.T) {
	const most = 30
	g, err := NewGuard(Config{Allowlist: []string{"x"}, MaxRPS: most, MaxConcurrency: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(0, 0)
	g.setClock(func() time.Time { return now })
	rng := rand.New(rand.NewSource(4))
	var out []time.Time
	for now.Before(time.Unix(200, 0)) {
		// Now and then nobody comes, otherwise more than are let out.
		if rng.Intn(400) == 0 {
			now = now.Add(time.Duration(rng.Intn(3000)) * time.Millisecond)
		}
		ask := g.Reserve
		if rng.Intn(3) == 0 {
			ask = g.Again // a redirect counts like any other
		}
		if ask() == nil {
			out = append(out, now)
		}
		now = now.Add(time.Duration(rng.Intn(10)) * time.Millisecond)
	}
	for i := most; i < len(out); i++ {
		if within := out[i].Sub(out[i-most]); within < time.Second {
			t.Fatalf("%d requests went out within %v, from %v on", most+1, within, out[i-most])
		}
	}
	if len(out) < 120*most {
		t.Errorf("only %d requests went out in 200 seconds", len(out))
	}
	if held := len(g.out.sent); held > 4*most {
		t.Errorf("it remembers %d requests", held)
	}

	now = now.Add(time.Hour)
	for i := range most {
		if err := g.Reserve(); err != nil {
			t.Fatalf("request %d of the second: %v", i+1, err)
		}
	}
	g.Kill("stop")
	var killed *KilledError
	if err := g.Again(); !errors.As(err, &killed) {
		t.Errorf("after the kill: %v", err)
	}
}

// TestOneGuardAfterAnother: what deletes the accounts of a run has a guard of its own, which
// still works when the other one is closed. For the server it is one limit.
func TestOneGuardAfterAnother(t *testing.T) {
	now := time.Unix(100, 0)
	first, then := newTestGuard(t), newTestGuard(t) // two requests a second
	for _, g := range []*Guard{first, then} {
		g.setClock(func() time.Time { return now })
	}
	send := func(g *Guard) string {
		if err := g.Again(); err != nil {
			return err.Error()
		}
		return "sent"
	}
	got := []string{send(first)}
	now = now.Add(400 * time.Millisecond)
	got = append(got, send(first))
	then.CountWith(first)
	first.Kill("stopped")
	got = append(got, send(then))
	now = now.Add(700 * time.Millisecond) // the first one is more than a second ago
	got = append(got, send(then), send(then), send(first))
	want := []string{"sent", "sent", "safety: limit exceeded: rps", "sent", "safety: limit exceeded: rps", "safety: killed: stopped"}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestConcurrencyCap(t *testing.T) {
	g := newTestGuard(t) // MaxConcurrency=2
	now := time.Unix(0, 0)
	g.setClock(func() time.Time { return now })

	if err := g.Reserve(); err != nil {
		t.Fatalf("reserve 1: %v", err)
	}
	now = now.Add(time.Second) // refill tokens so we hit the concurrency cap, not rps
	if err := g.Reserve(); err != nil {
		t.Fatalf("reserve 2: %v", err)
	}
	now = now.Add(time.Second)
	err := g.Reserve()
	var le *LimitError
	if !errors.As(err, &le) || le.Kind != "concurrency" {
		t.Fatalf("reserve 3 should be concurrency limited, got %v", err)
	}
	g.Release()
	now = now.Add(time.Second)
	if err := g.Reserve(); err != nil {
		t.Fatalf("reserve after release: %v", err)
	}
}

func TestManualKillSwitch(t *testing.T) {
	g := newTestGuard(t)
	g.Kill("operator stop")
	if killed, reason := g.Killed(); !killed || reason != "operator stop" {
		t.Fatalf("Killed() = %v, %q", killed, reason)
	}
	if err := g.AllowHost("http://localhost/x"); err == nil {
		t.Error("AllowHost after kill should fail")
	}
	var ke *KilledError
	if err := g.Reserve(); !errors.As(err, &ke) {
		t.Errorf("Reserve after kill should be KilledError, got %v", err)
	}
}

func TestAutoKillTrips(t *testing.T) {
	g, _ := NewGuard(Config{
		Allowlist:      []string{"localhost"},
		MaxRPS:         100,
		MaxConcurrency: 100,
		AutoKill:       &AutoKill{ErrorRateThreshold: 0.5, MinSamples: 4},
	})
	// 1 ok then 3 errors => 4 samples, error rate 0.75 > 0.5.
	g.ReportOutcome(true)
	if killed, _ := g.Killed(); killed {
		t.Fatal("should not trip before MinSamples")
	}
	g.ReportOutcome(false)
	g.ReportOutcome(false)
	g.ReportOutcome(false)
	if killed, reason := g.Killed(); !killed {
		t.Fatalf("auto-kill should have tripped, reason=%q", reason)
	}
}

func TestAutoKillDisabledByDefault(t *testing.T) {
	g := newTestGuard(t) // no AutoKill
	for i := 0; i < 20; i++ {
		g.ReportOutcome(false)
	}
	if killed, _ := g.Killed(); killed {
		t.Fatal("auto-kill must be disabled by default (observe saturation)")
	}
}

func TestProdLockedRejected(t *testing.T) {
	env := domain.TargetEnv{
		BaseURL:   "https://prod.internal",
		Allowlist: []string{"prod.internal"},
		RateCap:   domain.RateCap{MaxRPS: 10, MaxConcurrency: 10},
		EnvClass:  domain.EnvProdLocked,
	}
	if _, err := NewGuardForEnv(env, nil, false); err == nil {
		t.Fatal("prod-locked env must be refused without explicit unlock")
	}
	if _, err := NewGuardForEnv(env, nil, true); err != nil {
		t.Fatalf("prod-locked env with explicit unlock should build: %v", err)
	}
}
