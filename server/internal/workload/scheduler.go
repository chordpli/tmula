package workload

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chordpli/tmula/server/internal/auth"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/obs"
)

// WireAuthFunc signs a visitor in with an account, counted from 0. It returns a live
// credential holder (the seam the runner reads the token from per step) and a refresh
// closure (re-acquires that account's token on a mid-run 401). The orchestrator builds
// it over a LoginProvider, which knows the accounts by the same numbers.
type WireAuthFunc func(ctx context.Context, account int) (load.CredentialHolder, load.RefreshFunc, error)

// Options configures one open-model run.
type Options struct {
	// Graph is the behavior frame every arriving user traverses.
	Graph domain.ScenarioGraph
	// Start is the node every session begins from.
	Start domain.ID
	// MaxSteps bounds how many transitions a single session takes.
	MaxSteps int
	// Model carries the arrival profile, run duration, back-pressure cap and
	// think time. Its Kind must be WorkloadOpen.
	Model domain.WorkloadModel
	// User is the identity each session runs as. Sessions are independent
	// arrivals of (conceptually) the same principal; the per-session index is
	// appended to the ID so observations remain distinguishable.
	User load.VirtualUser
	// Auth, when non-nil, supplies a credential per session keyed by the number of its
	// account, see SignIn, so each open-model arrival authenticates as a distinct
	// principal (a pool wraps around its entries). Nil leaves every session
	// unauthenticated (the User's credential as-is), exactly as before.
	Auth auth.Provider
	// WireAuth, when non-nil, is the login (CredLogin) seam: instead of a static
	// per-arrival credential it seeds each arrival a live credential holder plus a
	// refresh closure keyed by the number of its account, so a mid-run 401 re-acquires that
	// session's token. It is mutually exclusive with Auth — a login run sets this,
	// a static/pool run sets Auth. Nil keeps the historical (static or no) auth.
	WireAuth WireAuthFunc
	// Taken is how many accounts earlier visitors of the run have come with. The first
	// arrival gets the next one.
	Taken int
	// Seed makes both the arrival process and per-session graph traversal
	// reproducible: the sampler and the i-th session derive their RNG from it.
	Seed int64
	// Collector, when non-nil, is the sink every request is recorded into, so a
	// caller (the control plane) can snapshot live stats while the run is still
	// in flight. When nil the scheduler uses a private collector and the stats
	// are only observable through the returned Result. Either way it must be
	// safe for concurrent use; obs.Collector is.
	Collector *obs.Collector
	// Segments, when non-empty, is the persona mix the arrivals are drawn from:
	// each arrival is assigned a segment in proportion to its weight and adopts
	// that segment's start node, step bound and think-time overrides. Empty means
	// one homogeneous persona using the Start/MaxSteps/Model.ThinkTime above.
	Segments []domain.Segment
	// Aggregator, when non-nil, receives every observation, so the caller can
	// study the individual requests afterwards (which step gave way first, at what
	// load).
	Aggregator *obs.Aggregator
	// Phase labels every observation of this run; see obs.RequestObservation.
	Phase string
	// Visitors, when non-nil, always holds how many visits are open right now, for
	// a live view.
	Visitors *atomic.Int64
	// Stop, when closed, ends the arrivals early while the visits in progress
	// finish. It is how a run stops climbing once the target has clearly broken.
	Stop <-chan struct{}
	// Linger, when non-nil, is asked before every arrival that would come after the end of
	// the run. They go on coming for as long as it says so.
	Linger func() bool
	// Drain bounds how long visits may continue after the last arrival. Think
	// times learned from real people can keep a visit going for minutes after the
	// window closed; past the limit each visitor leaves after the request in
	// flight. 0 waits for every visit to finish.
	Drain time.Duration
}

// Result is the aggregated outcome of an open-model run.
type Result struct {
	// Stats is the client-side latency/error aggregate over every request issued.
	Stats obs.Stats
	// Launched is the number of sessions that were admitted and run.
	Launched int
	// Dropped is the number of arrivals shed by back-pressure (the cap was full).
	// A non-zero value is the observable signal that demand exceeded capacity.
	Dropped int
	// SetupErrors is the number of admitted sessions that could not even start —
	// either the graph references an unknown API template (deterministic, so it fails
	// every session and Run returns an error rather than reporting a healthy empty run),
	// or the session's credential could not be acquired (per-index, so SOME sessions can
	// fail while others authenticate and run) for a reason other than the target turning
	// the visitor away, which the numbers show. In the latter case Total > 0 and the run
	// still completes: the OPEN model SKIPS a session it cannot authenticate and keeps
	// going, unlike the CLOSED model which aborts the whole run on the first auth-setup
	// failure. The orchestrator surfaces a non-zero SetupErrors as a run note (and, past a
	// threshold, a finding) so the skipped sessions are never silently swallowed.
	SetupErrors int
	// FirstSetupError is one representative setup failure (the first observed), so the
	// orchestrator's note names an actionable cause. Nil when SetupErrors is zero.
	FirstSetupError error
}

// Scheduler runs an open workload: it launches sessions over time as a Poisson
// process whose intensity tracks the arrival profile's rate(t), bounded by a
// back-pressure cap, reusing a load.Runner for each session's journey.
type Scheduler struct {
	runner *load.Runner
	clock  Clock
}

// New builds a Scheduler driving sessions through runner. By default it uses a
// real clock; pass WithClock to inject a deterministic one for tests.
func New(runner *load.Runner, opts ...Option) *Scheduler {
	s := &Scheduler{runner: runner, clock: realClock{}}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Option customizes a Scheduler.
type Option func(*Scheduler)

// WithClock injects the clock the scheduler uses for arrival timing, so tests can
// advance time deterministically instead of waiting in real time.
func WithClock(c Clock) Option { return func(s *Scheduler) { s.clock = c } }

// Run executes the open workload described by opts and blocks until the arrival
// window closes (or ctx is cancelled), then until every in-flight session
// finishes. Every step is recorded into a shared collector and finding
// aggregator exactly as the closed path records them, so the rate, contract and
// mutation findings match the closed path for identical traffic. Availability is
// run-length based, so under concurrency it additionally depends on the order
// sessions complete. Cancelling ctx stops new arrivals promptly and lets running
// sessions unwind (their own ctx is cancelled too).
func (s *Scheduler) Run(ctx context.Context, opts Options) (Result, error) {
	if opts.Model.Kind != domain.WorkloadOpen {
		return Result{}, fmt.Errorf("workload: scheduler requires open model, got %q", opts.Model.Kind)
	}
	if err := opts.Model.Validate(); err != nil {
		return Result{}, fmt.Errorf("workload: invalid model: %w", err)
	}
	var picker *segmentPicker
	if len(opts.Segments) > 0 {
		if err := domain.ValidateSegments(opts.Segments); err != nil {
			return Result{}, fmt.Errorf("workload: invalid segments: %w", err)
		}
		picker = newSegmentPicker(opts.Segments)
	}

	rate, err := NewRateFunc(opts.Model.Arrival)
	if err != nil {
		return Result{}, err
	}
	lambdaMax := peakRate(opts.Model.Arrival)
	duration := time.Duration(opts.Model.DurationSeconds) * time.Second

	// Record into the caller's collector when provided so live stats are visible
	// mid-run; otherwise keep a private one. The final Result snapshots whichever
	// collector was used, so the returned stats are identical regardless.
	collector := opts.Collector
	if collector == nil {
		collector = obs.NewCollector()
	}

	// arrive governs only the arrivals: Stop ends it without touching the visits
	// already under way, which keep running under ctx.
	arrive, stopArriving := context.WithCancel(ctx)
	defer stopArriving()
	if opts.Stop != nil {
		go func() {
			select {
			case <-opts.Stop:
				stopArriving()
			case <-arrive.Done():
			}
		}()
	}
	leave := make(chan struct{})

	live := opts.Visitors // sessions currently running (back-pressure gauge)
	if live == nil {
		live = new(atomic.Int64)
	}
	var (
		wg       sync.WaitGroup
		launched int64
		dropped  int64
		setupErr int64 // sessions that failed to start (unknown template, etc.)
	)
	// firstSetupErr captures one representative setup failure so a misconfigured
	// run fails with an actionable message. Written once under setupOnce inside
	// session goroutines; read after wg.Wait, so the WaitGroup orders the access.
	var (
		setupOnce     sync.Once
		firstSetupErr error
	)
	capLimit := opts.Model.MaxConcurrency // 0 means uncapped

	// ctx governs the launched sessions and, through arrive, the arrival window, so
	// a kill switch stops sampling and unwinds in-flight work by the same signal.
	rng := rand.New(rand.NewSource(opts.Seed))
	start := s.clock.Now()
	due := start // when the next candidate comes
	var idx int64

	for {
		if arrive.Err() != nil {
			break
		}
		// Thinning (Lewis–Shedler): advance by an exponential gap drawn at the
		// ceiling rate λmax, then keep this candidate as a real arrival with
		// probability rate(t)/λmax. The kept arrivals form a Poisson process whose
		// instantaneous intensity is exactly rate(t) — organic, not clockwork, and
		// faithful to ramps/spikes without a fixed tick.
		//
		// Every arrival is timed from the start of the run, not from the one before it.
		// On a busy computer each wait ends a little late, and added up that once made a
		// climb of 40 s end 17 s late, with half the visitors it was meant to have.
		due = due.Add(expGap(rng, lambdaMax))
		if !s.clock.Sleep(arrive, due.Sub(s.clock.Now())) {
			break // stopped during the inter-arrival wait
		}
		elapsed := due.Sub(start)
		if elapsed >= duration && (opts.Linger == nil || !opts.Linger()) {
			break // arrival window closed
		}
		r := rate(elapsed)
		if r <= 0 {
			continue // quiet period (e.g. soak after hold): no arrivals
		}
		if r < lambdaMax && rng.Float64() >= r/lambdaMax {
			continue // thinned out: this candidate is not a real arrival
		}

		// Back-pressure: never exceed the cap. When full, the arrival is dropped
		// and counted so the shortfall is observable, rather than queued (queuing
		// would silently distort the offered load).
		if capLimit > 0 && live.Load() >= int64(capLimit) {
			atomic.AddInt64(&dropped, 1)
			continue
		}

		live.Add(1)
		atomic.AddInt64(&launched, 1)
		// arrival is this session's global 1-based index. It seeds the session
		// (so traversal stays reproducible) and, when an auth provider is set,
		// keys the per-session credential so each arrival is a distinct principal.
		arrival := atomic.AddInt64(&idx, 1)
		sessionSeed := opts.Seed + arrival

		// Per-session profile: start from the run defaults, then let the segment
		// (persona) this arrival is drawn from override entry node, step bound and
		// think time. The segment is picked from the same loop-local rng, so the
		// mix is reproducible for a given seed.
		startNode := opts.Start
		maxSteps := opts.MaxSteps
		think := thinkFunc(opts.Model.ThinkTime, sessionSeed)
		segName := ""
		if picker != nil {
			seg := picker.pick(rng)
			segName = seg.Name
			if seg.Start != "" {
				startNode = seg.Start
			}
			if seg.MaxSteps > 0 {
				maxSteps = seg.MaxSteps
			}
			if seg.ThinkTime != nil {
				think = thinkFunc(*seg.ThinkTime, sessionSeed)
			}
		}
		user := opts.User
		user.ID = sessionUserID(opts.User.ID, segName, sessionSeed)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer live.Add(-1)
			saw := func(sr load.StepResult) {
				o := Observe(sr, segName, opts.Phase, opts.Seed, s.clock.Now())
				collector.Record(o.StatusCode, o.LatencyMs, o.ErrorClass)
				if opts.Aggregator != nil {
					opts.Aggregator.Add(o)
				}
			}
			// Signing in happens on the visitor's own time. Doing it in the arrival
			// loop would let a slow login endpoint decide how fast visitors arrive.
			in, err := opts.SignIn(ctx, s.runner, arrival, opts.Taken+int(arrival-1), &user, saw)
			if in {
				err = s.runner.Walk(ctx, load.Session{
					Graph: opts.Graph, Start: startNode, MaxSteps: maxSteps,
					User: user, Seed: sessionSeed, Think: think, Leave: leave,
				}, saw)
			}
			if err != nil {
				// The session could not start: its credential could not be acquired, or
				// the graph references an unknown API template. Setup problems of the
				// second kind are deterministic and fail every session identically, so
				// keep the first error for Run to fail loudly instead of reporting an
				// empty run as healthy.
				atomic.AddInt64(&setupErr, 1)
				setupOnce.Do(func() { firstSetupErr = err })
			}
		}()
	}

	finished := make(chan struct{})
	go func() {
		wg.Wait()
		close(finished)
	}()
	if opts.Drain > 0 {
		t := time.NewTimer(opts.Drain)
		select {
		case <-finished:
		case <-t.C:
			close(leave)
		}
		t.Stop()
	}
	<-finished

	res := Result{
		Stats:           collector.Snapshot(),
		Launched:        int(atomic.LoadInt64(&launched)),
		Dropped:         int(atomic.LoadInt64(&dropped)),
		SetupErrors:     int(atomic.LoadInt64(&setupErr)),
		FirstSetupError: firstSetupErr,
	}
	// Sessions were admitted but not one produced an observation because they all
	// failed to start: the graph is misconfigured. Surface it as an error so the
	// run is reported as failed rather than as a healthy, empty success.
	if res.SetupErrors > 0 && res.Stats.Total == 0 {
		return res, fmt.Errorf("workload: every launched session failed to start: %w", firstSetupErr)
	}
	return res, nil
}

// SignIn gives a visitor the account of that number, counted from 0. Each arrival has one of
// its own, unless there are fewer accounts than visitors: then they begin again with the
// first. A refresh gets a new token for the same account. SignIn is exported so that whoever
// walks a visit again signs in exactly as the visitor did.
//
// The requests it takes go to saw like those of the journey, which runner is about to
// play. in is false when the visitor did not get in. err says why, unless the target
// turned the visitor away, which is a result like any other and went to saw, or the run
// was stopped meanwhile.
func (opts Options) SignIn(ctx context.Context, runner *load.Runner, arrival int64, account int, user *load.VirtualUser, saw func(load.StepResult)) (in bool, err error) {
	turnedAway := false
	ctx = runner.SigningIn(ctx, user.ID, func(sr load.StepResult) {
		sr.Seed = opts.Seed + arrival
		turnedAway = sr.Failed()
		saw(sr)
	})
	if opts.Auth != nil {
		user.Cred, err = opts.Auth.Acquire(ctx, account)
	}
	if err == nil && opts.WireAuth != nil {
		user.Holder, user.Refresh, err = opts.WireAuth(ctx, account)
	}
	if err != nil && (turnedAway || ctx.Err() != nil) {
		return false, nil
	}
	return err == nil, err
}

// expGap returns an exponential inter-arrival gap for rate lambda (per second),
// i.e. the time to the next event in a Poisson process of that intensity.
func expGap(rng *rand.Rand, lambda float64) time.Duration {
	if lambda <= 0 {
		return 0
	}
	// rng.Float64() is in [0,1); 1-u is in (0,1] so the log is finite.
	secs := -math.Log(1-rng.Float64()) / lambda
	return time.Duration(secs * float64(time.Second))
}

// thinkFunc builds the per-session think-time provider: a uniform draw in
// [MinMs, MaxMs] from a session-local RNG (seeded from sessionSeed so it is
// reproducible and never shared across goroutines). A zero range yields nil, so
// no pause is taken.
func thinkFunc(tt domain.ThinkTime, sessionSeed int64) load.ThinkFunc {
	if tt.MaxMs <= 0 {
		return nil
	}
	// Offset the seed so think time does not correlate with traversal choices,
	// which draw from a walker seeded by the same sessionSeed.
	rng := rand.New(rand.NewSource(sessionSeed ^ 0x5DEECE66D))
	span := tt.MaxMs - tt.MinMs
	return func() time.Duration {
		ms := tt.MinMs
		if span > 0 {
			ms += rng.Intn(span + 1)
		}
		return time.Duration(ms) * time.Millisecond
	}
}

// Observe turns one step result into the observation the analysis works on. Every
// path in this process that records traffic goes through it, so a replayed visit and
// the original are described in the same terms.
func Observe(sr load.StepResult, persona, phase string, runSeed int64, at time.Time) obs.RequestObservation {
	return obs.RequestObservation{
		APIID:      sr.NodeID,
		StatusCode: sr.Resp.StatusCode,
		LatencyMs:  sr.Resp.LatencyMs,
		ErrorClass: sr.Class(),
		TS:         at,
		SessionID:  sr.UserID,
		UserIndex:  sr.Seed - runSeed,
		Persona:    persona,
		Phase:      phase,
		URL:        sr.URL,
		Sent:       sr.Sent,
		Answer:     sr.Answer(),
		More:       sr.Resp.More,
	}
}

// sessionUserID derives a stable, unique id for one arrival from the base user
// id, the segment (persona) it was drawn from, and the session seed, so
// concurrent sessions stay distinguishable and a session's persona is visible in
// observations. The segment is omitted when the run has no persona mix.
func sessionUserID(base, segment string, seed int64) string {
	if base == "" {
		base = "vu"
	}
	if segment != "" {
		return fmt.Sprintf("%s-%s-s%d", base, segment, seed)
	}
	return fmt.Sprintf("%s-s%d", base, seed)
}

// segmentPicker draws a persona for each arrival in proportion to its weight,
// using inverse-CDF sampling over the cumulative weights. It holds no state
// beyond the precomputed table, so callers serialize draws through their own rng.
type segmentPicker struct {
	segs  []domain.Segment
	cum   []float64 // cumulative weights; cum[i] = sum(weights[:i+1])
	total float64
}

// newSegmentPicker precomputes the cumulative-weight table. Callers must pass a
// non-empty, validated slice (weights > 0).
func newSegmentPicker(segs []domain.Segment) *segmentPicker {
	p := &segmentPicker{segs: segs, cum: make([]float64, len(segs))}
	var sum float64
	for i, s := range segs {
		sum += s.Weight
		p.cum[i] = sum
	}
	p.total = sum
	return p
}

// pick returns a segment with probability weight/total. A draw in [0,total)
// lands in the first cumulative bucket it does not exceed.
func (p *segmentPicker) pick(rng *rand.Rand) domain.Segment {
	x := rng.Float64() * p.total
	for i, c := range p.cum {
		if x < c {
			return p.segs[i]
		}
	}
	return p.segs[len(p.segs)-1] // float rounding guard: total is the last bucket
}
