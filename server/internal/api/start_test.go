package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// everybody is a run of n visitors who all come at once and ask for one page.
func everybody(target string, n int) RunSpec {
	spec := specAuth(target, n, nil)
	spec.TargetEnv.RateCap = domain.RateCap{}
	spec.Templates["ta"] = domain.APITemplate{Method: "GET", Path: "/a"}
	return spec
}

// Two runs against one server measure each other: the second one saw a shop break at a
// quarter of the load it copes with, and blamed the shop.
func TestOneServerIsTestedByOneRunAtATime(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer slow.Close()
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer other.Close()

	s := NewServer(load.NewRESTAdapter(10 * time.Second))
	first := begin(t, s, everybody(slow.URL, 1))

	// The same server by the other name of this computer.
	second := everybody(strings.Replace(slow.URL, "127.0.0.1", "localhost", 1), 1)
	second.TargetEnv.Allowlist = []string{"localhost"}
	id, err := s.CreateExperiment(second)
	if err != nil {
		t.Fatal(err)
	}
	var busy *busyError
	if _, err := s.StartRun(id); !errors.As(err, &busy) || busy.run != first {
		t.Errorf("a second run against the same server: %v, want it refused because of %s", err, first)
	}
	var answer struct {
		Text domain.Text
		Run  domain.ID
	}
	if code := ask(t, s, "POST", "/experiments/"+string(id)+"/run", nil, &answer); code != http.StatusConflict ||
		answer.Run != first || !strings.Contains(answer.Text["ko"], "이미 돌고 있어요") {
		t.Errorf("over HTTP: %d %+v", code, answer)
	}

	finish(t, s, begin(t, s, everybody(other.URL, 1))) // another server is nobody's business

	if code := ask(t, s, "POST", "/runs/"+string(first)+"/kill", nil, nil); code != http.StatusOK {
		t.Fatalf("stopping the first run: %d", code)
	}
	close(release)
	s.mu.Lock()
	over := s.runs[first].done
	s.mu.Unlock()
	<-over
	if _, err := s.StartRun(id); err != nil {
		t.Errorf("once the first one is over, the second may start: %v", err)
	}
}

func TestSameServer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"http://localhost:3000", "http://127.0.0.1:3000/shop", true},
		{"http://[::1]:3000", "http://0.0.0.0:3000", true},
		{"http://Staging.test", "http://staging.test:80/", true},
		{"https://staging.test", "http://staging.test:443", true},
		{"http://localhost:3000", "http://localhost:3001", false},
		{"http://staging.test", "https://staging.test", false},
		{"http://a.test", "http://b.test", false},
	} {
		if got := sameServer(c.a, c.b); got != c.want {
			t.Errorf("%s and %s: %v", c.a, c.b, got)
		}
	}
}

// With 1,500 visitors asked for at once, only 1,000 used to be on their way at a time, and
// the answer still was that the server had coped with 1,500.
func TestACrowdIsAsLargeAsItWasAskedFor(t *testing.T) {
	t.Parallel()
	const visitors = 1500
	var here, most atomic.Int64
	all := make(chan struct{})
	sut := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		n := here.Add(1)
		defer here.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		if n == visitors {
			close(all)
		}
		select {
		case <-all:
		case <-time.After(20 * time.Second):
		}
	}))
	defer sut.Close()

	s := NewServer(load.NewRESTAdapter(30 * time.Second))
	v := finish(t, s, begin(t, s, everybody(sut.URL, visitors))).Verdict
	if most.Load() != visitors {
		t.Errorf("%d requests were on their way at a time, want %d", most.Load(), visitors)
	}
	// A computer that takes seconds to get them going counts requests per second instead.
	if v.Outcome != verdict.OutcomeHeld || v.Stood == nil && !strings.Contains(v.Text["en"].Headline, "with 1,500 visitors at once") {
		t.Errorf("%s: %s", v.Outcome, v.Text["en"].Headline)
	}
}

// An engine with workers sends what it can from them. A run whose visitors keep coming, or
// that lets one go first, stays on this machine, and so must logins that only it knows.
func TestDefaultWorkers(t *testing.T) {
	first, stopFirst := startWorker(t)
	defer stopFirst()
	second, stopSecond := startWorker(t)
	defer stopSecond()
	t.Setenv("TMULA_TEST_POOL", "tok-0\ntok-1\ntok-2\ntok-3\n")
	sut, seen := newAuthEchoSUT()
	defer sut.Close()
	s := NewServer(load.NewRESTAdapter(10*time.Second), WithDefaultWorkers([]string{first, second}))

	shared := specAuth(sut.URL, 4, &domain.CredentialPool{ID: "p", Strategy: domain.CredPool,
		Source: &domain.CredentialSourceRef{Env: "TMULA_TEST_POOL", Format: "tokens"}})
	if rep := finish(t, s, begin(t, s, shared)); rep.Run.Mode != domain.RunDistributed || rep.Run.Workers != 2 || rep.Stats.Total != 4 {
		t.Errorf("tokens every machine can look up: %+v, %d requests", rep.Run, rep.Stats.Total)
	}
	if got := strings.Join(seen.distinct(), ", "); got != "Bearer tok-0, Bearer tok-1, Bearer tok-2, Bearer tok-3" {
		t.Errorf("the visitors came with %s, want a token each", got)
	}

	if _, err := s.CreateExperiment(specAuth(sut.URL, 4, twoEntryPool())); err == nil || !strings.Contains(err.Error(), "every machine has") {
		t.Errorf("tokens only this machine knows: %v", err)
	}

	open := everybody(sut.URL, 1)
	open.Workload = &domain.WorkloadModel{Kind: domain.WorkloadOpen, DurationSeconds: 1,
		Arrival: domain.ArrivalProfile{Shape: domain.RateConstant, StartRate: 20}}
	if rep := finish(t, s, begin(t, s, open)); rep.Run.Mode != domain.RunLocal || rep.Run.Workers != 0 {
		t.Errorf("visitors who keep coming: %+v", rep.Run)
	}
}
