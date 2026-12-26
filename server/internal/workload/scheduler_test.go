package workload

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/obs"
)

// oneNodeGraph is a single-request journey: one session => one request, so the
// launched-session count equals the request count.
func oneNodeGraph() (domain.ScenarioGraph, map[domain.ID]domain.APITemplate) {
	g := domain.ScenarioGraph{
		ID:    "g",
		Nodes: []domain.Node{{ID: "a", APITemplateID: "ta"}},
	}
	tmpls := map[domain.ID]domain.APITemplate{
		"ta": {Method: "GET", Path: "/a"},
	}
	return g, tmpls
}

// twoNodeGraph is a two-request linear journey (a -> b), so think time applies
// once (between the two steps).
func twoNodeGraph() (domain.ScenarioGraph, map[domain.ID]domain.APITemplate) {
	g := domain.ScenarioGraph{
		ID:    "g",
		Nodes: []domain.Node{{ID: "a", APITemplateID: "ta"}, {ID: "b", APITemplateID: "tb"}},
		Edges: []domain.Edge{{From: "a", To: "b", Weight: 1.0}},
	}
	tmpls := map[domain.ID]domain.APITemplate{
		"ta": {Method: "GET", Path: "/a"},
		"tb": {Method: "GET", Path: "/b"},
	}
	return g, tmpls
}

func newScheduler(t *testing.T, baseURL string, tmpls map[domain.ID]domain.APITemplate, opts ...Option) *Scheduler {
	t.Helper()
	runner := load.NewRunner(load.NewRESTAdapter(2*time.Second), baseURL, tmpls)
	return New(runner, opts...)
}

// TestConstantArrivalRateLaunchCount checks that a constant-rate run launches
// approximately rate*duration sessions. A virtual clock advances the arrival
// window instantly, so the whole run's worth of arrivals is sampled without
// waiting in real time; the sessions still execute against a real httptest SUT.
func TestConstantArrivalRateLaunchCount(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	g, tmpls := oneNodeGraph()
	clock := newVirtualClock(time.Unix(0, 0))
	s := newScheduler(t, srv.URL, tmpls, WithClock(clock))

	const rate = 200.0
	const secs = 4
	opts := Options{
		Graph:    g,
		Start:    "a",
		MaxSteps: 2,
		Model: domain.WorkloadModel{
			Kind:            domain.WorkloadOpen,
			Arrival:         domain.ArrivalProfile{Shape: domain.RateConstant, PeakRate: rate},
			DurationSeconds: secs,
		},
		Seed: 1,
	}

	res, err := s.Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	want := rate * secs // 800
	// Poisson variance over a single run: std = sqrt(want) ~= 28. Allow a wide
	// margin so the test is not flaky while still catching gross rate errors.
	lo, hi := int(want*0.80), int(want*1.20)
	if res.Launched < lo || res.Launched > hi {
		t.Errorf("launched = %d, want within [%d,%d] (~%v)", res.Launched, lo, hi, want)
	}
	// Every launched single-request session should have produced exactly one
	// recorded request (no drops, uncapped).
	if res.Dropped != 0 {
		t.Errorf("dropped = %d, want 0 (uncapped)", res.Dropped)
	}
	if res.Stats.Total != res.Launched {
		t.Errorf("requests = %d, launched = %d, want equal (one request per session)", res.Stats.Total, res.Launched)
	}
}

// lateClock is the clock of a busy computer: every wait ends later than it should.
type lateClock struct {
	*virtualClock
	late time.Duration
}

func (c lateClock) Sleep(ctx context.Context, d time.Duration) bool {
	if d > 0 {
		d += c.late
	}
	return c.virtualClock.Sleep(ctx, d)
}

func TestABusyComputerSendsAsManyVisitorsAsPlanned(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	g, tmpls := oneNodeGraph()
	const secs = 20
	play := func(late time.Duration) (launched int, took time.Duration) {
		clock := lateClock{newVirtualClock(time.Unix(0, 0)), late}
		res, err := newScheduler(t, srv.URL, tmpls, WithClock(clock)).Run(context.Background(), Options{
			Graph: g, Start: "a", MaxSteps: 2, Seed: 7,
			Model: domain.WorkloadModel{
				Kind:            domain.WorkloadOpen,
				Arrival:         domain.ArrivalProfile{Shape: domain.RateRamp, StartRate: 5, PeakRate: 50, RampSeconds: secs},
				DurationSeconds: secs,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return res.Launched, clock.Now().Sub(time.Unix(0, 0))
	}
	planned, _ := play(0)
	// Twenty milliseconds late is as long as the wait itself.
	launched, took := play(20 * time.Millisecond)
	if launched != planned || took > (secs+1)*time.Second {
		t.Errorf("%d of %d visitors came, and the climb of %d s took %v", launched, planned, secs, took)
	}
}

// TestTheCrowdMayComeLonger: whoever watches can ask for more of it, but only what was
// planned comes without that.
func TestTheCrowdMayComeLonger(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	g, tmpls := oneNodeGraph()
	const secs, more = 10, 5
	play := func(linger func(clock *virtualClock) bool) (launched, asked int) {
		clock := newVirtualClock(time.Unix(0, 0))
		opts := Options{
			Graph: g, Start: "a", MaxSteps: 1, Seed: 1,
			Model: domain.WorkloadModel{Kind: domain.WorkloadOpen, DurationSeconds: secs,
				Arrival: domain.ArrivalProfile{Shape: domain.RateConstant, PeakRate: 50}},
		}
		if linger != nil {
			opts.Linger = func() bool {
				asked++
				if clock.Now().Before(time.Unix(secs, 0)) {
					t.Error("asked before the time was up")
				}
				return linger(clock)
			}
		}
		res, err := newScheduler(t, srv.URL, tmpls, WithClock(clock)).Run(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		return res.Launched, asked
	}
	plain, _ := play(nil)
	refused, asked := play(func(*virtualClock) bool { return false })
	if refused != plain || asked != 1 {
		t.Errorf("%d visitors came although %d were planned, and it was asked %d times", refused, plain, asked)
	}
	longer, _ := play(func(c *virtualClock) bool { return c.Now().Before(time.Unix(secs+more, 0)) })
	if extra := longer - plain; extra < 50*more*8/10 || extra > 50*more*12/10 {
		t.Errorf("%d visitors more came in %d seconds more, want about %d", extra, more, 50*more)
	}
}

// TestRampLaunchesMoreLaterThanEarlier verifies the scheduler tracks a rising
// rate: under a 0->peak ramp, more arrivals land in the second half of the run
// than the first. A real clock is used so request wall-times map onto run time;
// the handler timestamps each hit relative to the run start.
func TestRampLaunchesMoreLaterThanEarlier(t *testing.T) {
	var start atomic.Int64 // run start, UnixNano; set once
	var firstHalf, secondHalf atomic.Int64
	const dur = 1200 * time.Millisecond

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		now := time.Now().UnixNano()
		s0 := start.Load()
		if s0 != 0 {
			if time.Duration(now-s0) < dur/2 {
				firstHalf.Add(1)
			} else {
				secondHalf.Add(1)
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	g, tmpls := oneNodeGraph()
	s := newScheduler(t, srv.URL, tmpls)
	start.Store(time.Now().UnixNano())

	opts := Options{
		Graph:    g,
		Start:    "a",
		MaxSteps: 2,
		Model: domain.WorkloadModel{
			Kind: domain.WorkloadOpen,
			Arrival: domain.ArrivalProfile{
				Shape: domain.RateRamp, StartRate: 0, PeakRate: 400, RampSeconds: 1,
			},
			DurationSeconds: 1, // ~1s arrival window (dur gives sessions time to land)
		},
		Seed: 7,
	}

	res, err := s.Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	fh, sh := firstHalf.Load(), secondHalf.Load()
	t.Logf("launched=%d firstHalf=%d secondHalf=%d", res.Launched, fh, sh)
	if sh <= fh {
		t.Errorf("ramp should launch more later: firstHalf=%d secondHalf=%d", fh, sh)
	}
	if res.Launched == 0 {
		t.Fatal("ramp launched nothing")
	}
}

// TestBackPressureCapsConcurrency drives a slow SUT with a high arrival rate and
// a low MaxConcurrency. Live sessions must never exceed the cap, and the excess
// arrivals must be recorded as drops.
func TestBackPressureCapsConcurrency(t *testing.T) {
	const cap = 5
	var live, maxLive int64
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := atomic.AddInt64(&live, 1)
		mu.Lock()
		if n > maxLive {
			maxLive = n
		}
		mu.Unlock()
		time.Sleep(40 * time.Millisecond) // slow handler: sessions stay live a while
		atomic.AddInt64(&live, -1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	g, tmpls := oneNodeGraph()
	s := newScheduler(t, srv.URL, tmpls)

	opts := Options{
		Graph:    g,
		Start:    "a",
		MaxSteps: 2,
		Model: domain.WorkloadModel{
			Kind: domain.WorkloadOpen,
			Arrival: domain.ArrivalProfile{
				Shape: domain.RateConstant, PeakRate: 500, // far exceeds cap/throughput
			},
			DurationSeconds: 1,
			MaxConcurrency:  cap,
		},
		Seed: 3,
	}

	res, err := s.Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	mu.Lock()
	peak := maxLive
	mu.Unlock()
	if peak > cap {
		t.Errorf("max live sessions = %d, exceeds cap %d", peak, cap)
	}
	if res.Dropped == 0 {
		t.Errorf("expected drops under back-pressure, got 0 (launched=%d)", res.Launched)
	}
	t.Logf("launched=%d dropped=%d maxLive=%d", res.Launched, res.Dropped, peak)
}

// TestThinkTimeDelaysSession verifies a session with think time takes at least
// the configured minimum. The journey has two steps, so one think pause applies.
func TestThinkTimeDelaysSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	g, tmpls := twoNodeGraph()
	runner := load.NewRunner(load.NewRESTAdapter(2*time.Second), srv.URL, tmpls)

	const minMs = 60
	think := thinkFunc(domain.ThinkTime{MinMs: minMs, MaxMs: minMs + 20}, 99)
	if think == nil {
		t.Fatal("thinkFunc returned nil for a non-zero range")
	}

	start := time.Now()
	requests := 0
	err := runner.Walk(context.Background(), load.Session{
		Graph: g, Start: "a", MaxSteps: 5, User: load.VirtualUser{ID: "u"}, Seed: 1, Think: think,
	}, func(load.StepResult) { requests++ })
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if requests != 2 {
		t.Fatalf("requests = %d, want 2 (a then b)", requests)
	}
	if elapsed < minMs*time.Millisecond {
		t.Errorf("session took %v, want >= %dms (think time)", elapsed, minMs)
	}
}

// TestThinkFuncRange checks the per-session think draw stays within [min,max].
func TestThinkFuncRange(t *testing.T) {
	think := thinkFunc(domain.ThinkTime{MinMs: 10, MaxMs: 30}, 12345)
	for i := 0; i < 200; i++ {
		d := think()
		if d < 10*time.Millisecond || d > 30*time.Millisecond {
			t.Fatalf("think draw %v out of [10ms,30ms]", d)
		}
	}
	if thinkFunc(domain.ThinkTime{}, 1) != nil {
		t.Error("zero think range should yield nil (no pause)")
	}
}

// TestCancellationStopsPromptly cancels a long run shortly after it starts and
// checks Run returns well before the nominal duration.
func TestCancellationStopsPromptly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	g, tmpls := oneNodeGraph()
	s := newScheduler(t, srv.URL, tmpls)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	_, err := s.Run(ctx, Options{
		Graph:    g,
		Start:    "a",
		MaxSteps: 2,
		Model: domain.WorkloadModel{
			Kind:            domain.WorkloadOpen,
			Arrival:         domain.ArrivalProfile{Shape: domain.RateConstant, PeakRate: 50},
			DurationSeconds: 60, // would run a full minute if not cancelled
		},
		Seed: 1,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if elapsed > 5*time.Second {
		t.Errorf("cancellation not prompt: Run took %v for a 60s nominal run", elapsed)
	}
}

func TestRunRejectsClosedModel(t *testing.T) {
	g, tmpls := oneNodeGraph()
	s := newScheduler(t, "http://x", tmpls)
	_, err := s.Run(context.Background(), Options{
		Graph: g, Start: "a",
		Model: domain.WorkloadModel{Kind: domain.WorkloadClosed, Concurrency: 1},
	})
	if err == nil {
		t.Error("expected error when given a closed model")
	}
}

// TestSetupErrorsFailRunLoudly verifies that a misconfigured graph — a node
// referencing an unknown API template — fails every session's setup, and that
// Run surfaces it as an error with SetupErrors counted rather than reporting a
// healthy, empty run (the failure mode the open path otherwise hides).
func TestSetupErrorsFailRunLoudly(t *testing.T) {
	// Node "a" references template "ta", but the runner is built with no
	// templates, so resolveNodeTemplates fails identically for every session.
	g := domain.ScenarioGraph{
		ID:    "g",
		Nodes: []domain.Node{{ID: "a", APITemplateID: "ta"}},
	}
	clock := newVirtualClock(time.Unix(0, 0))
	s := newScheduler(t, "http://x", map[domain.ID]domain.APITemplate{}, WithClock(clock))

	res, err := s.Run(context.Background(), Options{
		Graph:    g,
		Start:    "a",
		MaxSteps: 2,
		Model: domain.WorkloadModel{
			Kind:            domain.WorkloadOpen,
			Arrival:         domain.ArrivalProfile{Shape: domain.RateConstant, PeakRate: 50},
			DurationSeconds: 1,
		},
		Seed: 1,
	})

	if err == nil {
		t.Fatal("expected an error when every launched session fails to start")
	}
	if res.Launched == 0 {
		t.Error("Launched = 0, want > 0 (sessions are admitted before failing setup)")
	}
	if res.SetupErrors == 0 {
		t.Errorf("SetupErrors = 0, want > 0 (every session failed setup)")
	}
	if res.Stats.Total != 0 {
		t.Errorf("Stats.Total = %d, want 0 (no session produced a request)", res.Stats.Total)
	}
}

// TestProvidedCollectorIsTheLiveSink verifies that a caller-supplied collector
// receives every request (so the control plane can snapshot live progress while
// the run is still in flight) and that its final tally matches the Result — i.e.
// the open path records into the provided sink rather than a private one.
func TestProvidedCollectorIsTheLiveSink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	g, tmpls := oneNodeGraph()
	clock := newVirtualClock(time.Unix(0, 0))
	s := newScheduler(t, srv.URL, tmpls, WithClock(clock))

	sink := obs.NewCollector()
	res, err := s.Run(context.Background(), Options{
		Graph:    g,
		Start:    "a",
		MaxSteps: 2,
		Model: domain.WorkloadModel{
			Kind:            domain.WorkloadOpen,
			Arrival:         domain.ArrivalProfile{Shape: domain.RateConstant, PeakRate: 100},
			DurationSeconds: 2,
		},
		Seed:      1,
		Collector: sink,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Stats.Total == 0 {
		t.Fatal("expected some requests")
	}
	if got := sink.Snapshot().Total; got != res.Stats.Total {
		t.Errorf("provided collector total = %d, result total = %d, want equal", got, res.Stats.Total)
	}
}

// TestSegmentsSplitTrafficByWeight verifies the persona mix: two segments with a
// 3:1 weight and distinct entry nodes should send roughly 75% / 25% of arrivals
// down their respective paths. Each segment's start node maps to its own
// endpoint, so counting hits per path measures the realized split.
func TestSegmentsSplitTrafficByWeight(t *testing.T) {
	var aHits, bHits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a":
			aHits.Add(1)
		case "/b":
			bHits.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Two disconnected single-request nodes; a session enters at its segment's
	// start node and issues exactly one request there.
	g := domain.ScenarioGraph{
		ID: "g",
		Nodes: []domain.Node{
			{ID: "a", APITemplateID: "ta"},
			{ID: "b", APITemplateID: "tb"},
		},
	}
	tmpls := map[domain.ID]domain.APITemplate{
		"ta": {Method: "GET", Path: "/a"},
		"tb": {Method: "GET", Path: "/b"},
	}
	clock := newVirtualClock(time.Unix(0, 0))
	s := newScheduler(t, srv.URL, tmpls, WithClock(clock))

	res, err := s.Run(context.Background(), Options{
		Graph:    g,
		Start:    "a", // run default; each segment overrides it
		MaxSteps: 2,
		Model: domain.WorkloadModel{
			Kind:            domain.WorkloadOpen,
			Arrival:         domain.ArrivalProfile{Shape: domain.RateConstant, PeakRate: 400},
			DurationSeconds: 4,
		},
		Seed: 7,
		Segments: []domain.Segment{
			{Name: "heavy", Weight: 3, Start: "a"},
			{Name: "light", Weight: 1, Start: "b"},
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	a, b := aHits.Load(), bHits.Load()
	total := a + b
	// Need enough samples for the ratio to be meaningful; the run launches
	// hundreds of sessions, so this floor is comfortably met.
	if total < 100 {
		t.Fatalf("too few SUT hits to assess the split (a=%d b=%d)", a, b)
	}
	// res.Stats counts every request the sessions *attempted*; under heavy
	// virtual-clock concurrency a few can time out before reaching the SUT, so
	// Stats.Total may exceed the SUT-side hit count. It must be at least the hits.
	if res.Stats.Total < int(total) {
		t.Errorf("stats total %d < sut hits %d", res.Stats.Total, int(total))
	}
	// Expect ~75% to the heavy segment (3:1 weight); allow a wide margin for
	// sampling variance so the test is not flaky while still rejecting a broken
	// (50/50 or all-one-segment) split.
	shareA := float64(a) / float64(total)
	if shareA < 0.6 || shareA > 0.9 {
		t.Errorf("heavy-segment share = %.2f, want ~0.75 (a=%d b=%d)", shareA, a, b)
	}
}

// TestRunRejectsInvalidSegments verifies the scheduler validates the persona mix
// up front rather than launching a broken run.
func TestRunRejectsInvalidSegments(t *testing.T) {
	g, tmpls := oneNodeGraph()
	s := newScheduler(t, "http://x", tmpls)
	_, err := s.Run(context.Background(), Options{
		Graph: g, Start: "a", MaxSteps: 1,
		Model: domain.WorkloadModel{
			Kind:            domain.WorkloadOpen,
			Arrival:         domain.ArrivalProfile{Shape: domain.RateConstant, PeakRate: 10},
			DurationSeconds: 1,
		},
		Segments: []domain.Segment{{Name: "a", Weight: 1}, {Name: "a", Weight: 1}}, // dup name
	})
	if err == nil {
		t.Error("expected error for an invalid segment mix")
	}
}

// TestEveryRequestIsKeptWithItsOwnTime: the analysis works out from the observations at
// what load a step gave way, so each needs the moment it was answered, not that of the
// visit it belongs to.
func TestEveryRequestIsKeptWithItsOwnTime(t *testing.T) {
	const pause = 40 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/b" {
			time.Sleep(pause)
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	g, tmpls := twoNodeGraph()
	agg := obs.NewAggregator()
	res, err := newScheduler(t, srv.URL, tmpls).Run(context.Background(), Options{
		Graph: g, Start: "a", MaxSteps: 5, Seed: 5, Phase: "crowd", Aggregator: agg,
		Model: domain.WorkloadModel{
			Kind:            domain.WorkloadOpen,
			Arrival:         domain.ArrivalProfile{Shape: domain.RateConstant, PeakRate: 60},
			DurationSeconds: 1,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	visits := make(map[string][]obs.RequestObservation)
	for _, o := range agg.Observations() {
		visits[o.SessionID] = append(visits[o.SessionID], o)
	}
	if len(visits) != res.Launched || res.Launched == 0 {
		t.Fatalf("%d visits were launched, %d are known", res.Launched, len(visits))
	}
	for id, v := range visits {
		switch {
		case len(v) != 2 || v[0].APIID != "a" || v[1].APIID != "b" || v[1].StatusCode != http.StatusServiceUnavailable:
			t.Errorf("%s: got %+v, want a, then a failing b", id, v)
		case v[1].TS.Sub(v[0].TS) < pause:
			t.Errorf("%s: b took %v, but is timed %v after a", id, pause, v[1].TS.Sub(v[0].TS))
		case v[0].Phase != "crowd" || v[0].UserIndex != v[1].UserIndex || v[0].UserIndex < 1:
			t.Errorf("%s: the visit can't be found again: %+v", id, v[0])
		}
	}
}
