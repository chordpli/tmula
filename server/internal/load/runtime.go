package load

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"maps"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/engine"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/safety"
)

// ThinkFunc yields the pause a virtual user takes between two steps of its
// session. It is called once per inter-step gap; returning a non-positive
// duration means "no pause". Keeping it a function (rather than a fixed range)
// lets the caller own the randomness source — the open-model scheduler draws a
// uniform think time from its seeded RNG, while the closed Run path derives one
// per user from the configured think time (WithThinkTime; nil when unset).
type ThinkFunc func() time.Duration

// VirtualUser is one simulated principal: an identity, its credential, and any
// per-user template variables.
type VirtualUser struct {
	ID   string
	Cred domain.Credential
	Vars map[string]string
	// Holder, when non-nil, is the live credential box the session reads its
	// credential from per step instead of the static Cred — the seam the
	// login/refresh path uses to rotate a token mid-run. It is nil for every
	// existing (static-pool, bootstrap, unauthenticated) run, and on that path
	// runSession renders Cred exactly as before and never touches a holder (no
	// lock). It is a CredentialHolder (interface over a pointer), so the shared
	// login scope can hand one holder to every user and a single refresh reaches
	// all of them. It is a runtime-only seam wired in-process by the orchestrator,
	// never serialized (json:"-"), so a spec's Users array marshals byte-for-byte
	// as before — the holder, like a minted token, never crosses the wire.
	Holder CredentialHolder `json:"-"`
	// Refresh, when non-nil, re-acquires this user's credential (re-runs the login
	// flow for the user's index) and rotates the Holder in place. runSession calls
	// it at most once per request on a 401, then retries the request once with the
	// refreshed credential. It is the orchestrator's job to bind the correct index
	// (the same Seed-offset the run path keys credentials by) into this closure, so
	// the runtime never re-derives an index. Nil on every non-login run, and on
	// that path no refresh is ever attempted. Like Holder it is a runtime-only seam
	// (json:"-").
	Refresh RefreshFunc `json:"-"`
}

// RefreshFunc re-acquires a virtual user's credential mid-run and rotates its
// holder in place, returning an error if the re-acquire failed. It is the seam the
// 401 recovery path drives: the orchestrator builds one per user, binding the
// user's index and login transport, so the runtime stays free of index arithmetic
// and the login transport.
type RefreshFunc func(ctx context.Context) error

// cred resolves the credential to render a step with: the live value from the
// holder when one is set (the login/refresh path), otherwise the static Cred
// (every existing run). Keeping the holder read here — and only when Holder!=nil —
// is what guarantees the static path takes zero holder locks and renders Cred
// byte-for-byte as before.
func (u VirtualUser) cred() domain.Credential {
	if u.Holder != nil {
		return u.Holder.Get()
	}
	return u.Cred
}

// StepResult records the outcome of one node visit by one virtual user.
type StepResult struct {
	UserID string
	NodeID domain.ID
	Resp   Response
	Err    error
	// URL is the path this step asked for, without the base URL. It differs from
	// the template's path when the endpoint is visited with the inputs seen in the
	// learned traffic, and it is what tells "this step is flaky" from "this one
	// item is broken".
	URL string
	// Sent stands for the address and the body as they went out: the same number for the same
	// request, and 0 when nobody knows.
	Sent uint64
	// Seed is the walk seed of this session (closed: run seed + pool index; open: run
	// seed + arrival). It is how a visit that went wrong is found again.
	Seed int64
}

// Two ways a step can go wrong between requests rather than in one.
var (
	errUnprepared = errors.New("a value from an earlier step is missing")
	errIncomplete = errors.New("the answer lacks a value the journey needs")
)

// errThere is what a sign-up gets for an account that is there already. It goes on with it.
var errThere = errors.New("the account is there already")

// Failed reports whether the step counts as an error of the target.
func (sr StepResult) Failed() bool { return obs.Failed(sr.Resp.StatusCode, sr.Class()) }

// Class says how a step failed to get an answer: "" when it got one, whatever the
// status. Every path that records results uses it, so a timeout is a timeout in
// all of them.
func (sr StepResult) Class() string {
	var slow net.Error
	switch {
	case sr.Err == nil:
		return ""
	case errors.Is(sr.Err, ErrNotSent):
		return obs.NotSentClass
	case errors.Is(sr.Err, errUnprepared):
		return obs.UnpreparedClass
	case errors.Is(sr.Err, errIncomplete):
		return obs.IncompleteClass
	case errors.Is(sr.Err, errLogin):
		return obs.LoginClass
	case errors.Is(sr.Err, errThere):
		return obs.FineClass
	case errors.Is(sr.Err, context.DeadlineExceeded), errors.Is(sr.Err, context.Canceled),
		errors.As(sr.Err, &slow) && slow.Timeout():
		return obs.TimeoutClass
	default:
		return obs.TransportClass
	}
}

// Runner drives many virtual users concurrently through a scenario graph,
// calling the system under test through an adapter.
type Runner struct {
	adapter    Adapter
	baseURL    string
	templates  map[domain.ID]domain.APITemplate // keyed by APITemplate ID
	pickers    map[domain.ID]*pathPicker        // for templates that carry seen paths
	guard      *safety.Guard                    // optional; nil = no enforcement
	eventSink  EventSink                        // optional; nil = no per-step events
	resultSink ResultSink                       // optional; nil = accumulate and return
	runID      domain.ID
	scenarioID domain.ID
	// maxConcurrency caps how many sessions Run drives at once; 0 means use the
	// MaxVisitors default. It exists so tests can assert the fan-out is
	// actually bounded without spawning the full production-sized pool.
	maxConcurrency int
	// deviation is the per-step probability (0..1) that a session departs from
	// the weighted happy path; 0 (the default) keeps the plain Walk. See
	// WithDeviation for how the single rate maps onto the engine policy.
	deviation float64
	// think paces the closed-model fan-out: Run pauses each user a uniform draw
	// in [MinMs, MaxMs] between consecutive requests. The zero value means no
	// pause (the historical closed behavior). It does not affect RunSession,
	// whose caller owns think time explicitly.
	think domain.ThinkTime
	// patience is how long a visitor waits for one answer; 0 leaves it to the
	// adapter's own timeout. See WithPatience.
	patience time.Duration
	// skipTLSVerify: see WithSkipTLSVerify.
	skipTLSVerify bool
	// asked says that a teardown has asked the server whom it takes a visitor for, and strange that
	// it was somebody else. See sender.may.
	asked, strange atomic.Bool
	// sleepFn is how a session pauses for think time; the package-level sleep
	// (a cancellable real timer) by default, overridable via withSleep so tests
	// can assert pacing against a virtual clock without real waiting.
	sleepFn func(context.Context, time.Duration) bool
}

// StepEvent is one step a virtual user took, emitted live for visualization.
// From is the node the user came from ("" at the entry); To is the node reached.
// OK is true on a non-error response below 400. Most events are a request (To
// made an API call); a Terminal event marks reaching a template-less terminal
// node (e.g. done/exit) where no request fires — it has no Status/LatencyMs and
// exists so the live view can show how many users ended there (completion vs
// drop-off).
type StepEvent struct {
	UserID    string
	From      string
	To        string
	Status    int
	LatencyMs float64
	OK        bool
	Terminal  bool
	// More is Response.More.
	More int
}

// EventSink receives a StepEvent for every request a session makes. It is called
// concurrently from many session goroutines, so it must be safe for concurrent
// use; it should also be cheap (it runs on the request hot path).
type EventSink func(StepEvent)

// ResultSink receives one StepResult as each request completes, the streaming
// counterpart to Run's returned slice. Setting one (WithResultSink) makes the
// Runner hand every result to the sink the moment it is produced and NOT retain
// the full []StepResult — so a worker can fold each result into a summary or push
// it onto a gRPC stream without ever buffering tens of millions of structs in
// RAM. Like EventSink it fires concurrently from many session goroutines, so it
// MUST be safe for concurrent use (every caller's sink guards its shared state
// with a mutex or atomic); it should also be cheap, as it runs on the request hot
// path.
type ResultSink func(StepResult)

// NewRunner builds a Runner. templates is keyed by APITemplate ID; a node with
// an empty or unknown APITemplateID is treated as a pure state (no request).
func NewRunner(adapter Adapter, baseURL string, templates map[domain.ID]domain.APITemplate, opts ...RunnerOption) *Runner {
	r := &Runner{adapter: adapter, baseURL: baseURL, templates: templates, pickers: newPathPickers(templates), sleepFn: sleep}
	for _, o := range opts {
		o(r)
	}
	return r
}

// RunnerOption customizes a Runner.
type RunnerOption func(*Runner)

// WithGuard enforces the safety policy on every request the runner sends: the
// host allowlist — checked against the *rendered* URL so a template variable
// cannot redirect traffic off the allowlisted target — the rate/concurrency cap
// (which throttles rather than drops), and the kill switch.
func WithGuard(g *safety.Guard) RunnerOption { return func(r *Runner) { r.guard = g } }

// WithEventSink streams a StepEvent for every request, so a caller (the control
// plane) can show live per-user traffic. Leave it unset for normal runs.
func WithEventSink(s EventSink) RunnerOption { return func(r *Runner) { r.eventSink = s } }

// WithResultSink streams every StepResult to s as it is produced instead of
// accumulating them; when set, Run feeds each result to the sink and returns an
// empty slice, so the caller never holds the whole run in memory (the path that
// scales to tens of millions of requests per worker). The sink fires from many
// session goroutines concurrently, so it must be safe for concurrent use — see
// ResultSink. Leave it unset to keep Run's slice-returning behavior for small
// runs and existing callers.
func WithResultSink(s ResultSink) RunnerOption { return func(r *Runner) { r.resultSink = s } }

// WithCorrelationIDs stamps every outbound request with run/scenario metadata.
// Per-request node and session ids are filled in by runSession.
func WithCorrelationIDs(runID, scenarioID domain.ID) RunnerOption {
	return func(r *Runner) {
		r.runID = runID
		r.scenarioID = scenarioID
	}
}

// WithDeviation injects probabilistic deviation into every session's walk: with
// probability rate per step the virtual user departs from the weighted happy
// path. The single rate maps onto engine.DeviationPolicy{Rate: rate, Abandon:
// true, Explore: true}: both failure modes are enabled because real users both
// leave mid-flow and wander onto unlikely screens, and with both set the engine
// splits each deviation 50:50 between abandoning and exploring (see
// engine/deviation.go), so one knob yields a balanced mix. Dependency edges are
// never violated either way. Rate 0 (the default) keeps the plain weighted Walk,
// so an undeviated run is byte-for-byte what it always was.
func WithDeviation(rate float64) RunnerOption { return func(r *Runner) { r.deviation = rate } }

// WithThinkTime paces the closed-model fan-out: every user driven by Run pauses
// a uniform draw in [MinMs, MaxMs] between consecutive requests, drawn from a
// per-user RNG derived from the user's walk seed so pacing is as reproducible
// as the traversal. The zero value means no pause — the historical closed
// behavior — so existing callers are unaffected. RunSession ignores it: its
// caller (the open-model scheduler) owns think time explicitly via the think
// argument.
func WithThinkTime(tt domain.ThinkTime) RunnerOption { return func(r *Runner) { r.think = tt } }

// WithPatience makes a visitor give up on a request after d, which counts as a
// timeout of the target. Nobody waits half a minute for a page, and a run that
// does would report a hung step long after it hung.
func WithPatience(d time.Duration) RunnerOption { return func(r *Runner) { r.patience = d } }

// WithSkipTLSVerify sends the requests even when the target's certificate cannot
// be trusted; see domain.TargetEnv.
func WithSkipTLSVerify(skip bool) RunnerOption { return func(r *Runner) { r.skipTLSVerify = skip } }

// withSleep overrides how a session pauses for think time. It is unexported
// because production always wants the real cancellable timer; tests inject a
// virtual clock so think pacing is asserted without real waiting.
func withSleep(fn func(context.Context, time.Duration) bool) RunnerOption {
	return func(r *Runner) { r.sleepFn = fn }
}

// withMaxConcurrency overrides the session fan-out cap (default
// MaxVisitors). It is unexported because production always wants the
// tuned default; tests use it to bound the pool small enough to assert the cap
// holds without launching thousands of goroutines.
func withMaxConcurrency(n int) RunnerOption { return func(r *Runner) { r.maxConcurrency = n } }

// throttleInterval is how long a session waits before retrying a reservation the
// rate/concurrency cap is currently refusing.
const throttleInterval = 5 * time.Millisecond

// errLeft is returned by send when the visitor was sent home while still waiting
// for the safety cap, before the request went out.
var errLeft = errors.New("load: visitor left before sending")

// send dispatches one request through the adapter, enforcing the safety guard
// when present. A guard rejection (off-allowlist host, or the kill switch) is
// returned as the step error rather than reaching the target.
func (r *Runner) send(ctx context.Context, leave <-chan struct{}, req RenderedRequest) (Response, error) {
	if r.guard == nil {
		return r.sendPatiently(ctx, req)
	}
	if err := r.guard.AllowHost(req.URL); err != nil {
		return Response{}, err
	}
	if err := r.reserve(ctx, leave); err != nil {
		return Response{}, err
	}
	defer r.guard.Release()
	req.Again = func(ctx context.Context) error { return granted(ctx, nil, r.guard.Again) }
	resp, err := r.sendPatiently(ctx, req)
	if !errors.Is(err, ErrNotSent) {
		r.guard.ReportOutcome(err == nil && resp.StatusCode < 500)
	}
	return resp, err
}

// sendPatiently hands the request to the adapter, giving up after r.patience. The clock
// stands still while our own cap holds the visitor up: that is not the target's fault.
func (r *Runner) sendPatiently(ctx context.Context, req RenderedRequest) (Response, error) {
	if r.patience <= 0 {
		return r.adapter.Send(ctx, req)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var gaveUp atomic.Bool
	left, since := r.patience, time.Now()
	clock := time.AfterFunc(left, func() {
		gaveUp.Store(true)
		cancel()
	})
	defer clock.Stop()
	if again := req.Again; again != nil {
		req.Again = func(ctx context.Context) error {
			if clock.Stop() {
				left -= time.Since(since)
				defer func() {
					since = time.Now()
					clock.Reset(left)
				}()
			}
			return again(ctx)
		}
	}
	resp, err := r.adapter.Send(ctx, req)
	if err != nil && gaveUp.Load() {
		err = fmt.Errorf("load: send: %w", context.DeadlineExceeded)
	}
	return resp, err
}

// reserve waits for the guard to let a request out, unless the visitor is sent home first.
func (r *Runner) reserve(ctx context.Context, leave <-chan struct{}) error {
	return granted(ctx, leave, r.guard.Reserve)
}

// granted asks the guard until it lets a request out, so that the cap throttles the offered
// load rather than dropping it. It returns on the kill switch (a non-limit error), when
// the visitor is sent home, or when ctx is cancelled.
func granted(ctx context.Context, leave <-chan struct{}, ask func() error) error {
	for {
		err := ask()
		if err == nil {
			return nil
		}
		var le *safety.LimitError
		if !errors.As(err, &le) {
			return err // killed, not a transient cap rejection
		}
		if left(leave) {
			return errLeft
		}
		if !sleep(ctx, throttleInterval) {
			return ctx.Err()
		}
	}
}

// MaxVisitors is how many visitors one machine has on their way at the same time. The
// others of a larger crowd come as soon as somebody leaves. Each visitor needs a
// connection of their own, and a machine has about 16,000 (macOS) to 28,000 (Linux) of
// them for one server.
const MaxVisitors = 10_000

// Run executes the virtual users through a bounded worker pool: at most
// MaxVisitors sessions run concurrently rather than one goroutine per
// user, so a huge closed pool no longer spawns a goroutine (and stack) per user.
// Each user walks the graph from start and calls the API bound to each visited
// node. The run stops promptly when ctx is cancelled (the kill switch path).
//
// Determinism is preserved exactly: user i is still seeded with seed+i regardless
// of which pool worker happens to run it, so the bound changes only the
// concurrency, never the per-user traversal.
//
// By default Run returns every step result (failures are recorded per step rather
// than aborting the run). When a ResultSink is configured (WithResultSink) each
// result is instead handed to the sink as it completes and Run returns an empty
// slice, so a caller folding millions of requests never holds them all in memory.
func (r *Runner) Run(ctx context.Context, g domain.ScenarioGraph, start domain.ID, maxSteps int, users []VirtualUser, seed int64) ([]StepResult, error) {
	nodeTmpl, err := r.resolveNodeTemplates(g)
	if err != nil {
		return nil, err
	}

	// emit routes each result either to the configured sink (streaming, no
	// retention) or into the accumulated slice under mu. It is shared by every pool
	// worker, so the slice path guards with mu and the sink path relies on the
	// sink's own documented concurrency-safety.
	var (
		mu      sync.Mutex
		results []StepResult
	)
	emit := r.resultSink
	if emit == nil {
		emit = func(sr StepResult) {
			mu.Lock()
			results = append(results, sr)
			mu.Unlock()
		}
	}

	// Bound the fan-out with a counting semaphore: a buffered channel sized to the
	// concurrency target (capped at the user count so a small pool is not
	// over-provisioned). Acquiring a slot before launching a session and releasing
	// it on completion caps live session goroutines at the buffer size while still
	// scheduling every user. No new dependency — the channel is the semaphore.
	limit := r.maxConcurrency
	if limit <= 0 {
		limit = MaxVisitors
	}
	if len(users) < limit {
		limit = len(users)
	}
	sem := make(chan struct{}, limit)

	var wg sync.WaitGroup
	for i := range users {
		// Stop launching new sessions once cancelled (kill switch); in-flight
		// sessions observe ctx themselves and unwind promptly.
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{} // blocks once limit sessions are in flight
		wg.Add(1)
		go func(i int, u VirtualUser) {
			defer wg.Done()
			defer func() { <-sem }()
			// Closed model: each user is seeded by Seed+i so the traversal — and
			// the think pacing derived from the same seed — is reproducible no
			// matter which pool worker runs it. thinkFor is nil unless a think
			// time was configured (WithThinkTime), keeping the historical
			// no-pause hammering as the default. runSession reuses the shared
			// node→template map so it is resolved exactly once for the whole
			// run, and emits each result through emit.
			userSeed := seed + int64(i)
			r.runSession(ctx, Session{
				Graph: g, Start: start, MaxSteps: maxSteps, User: u, Seed: userSeed, Think: r.thinkFor(userSeed),
			}, nodeTmpl, emit)
		}(i, users[i])
	}

	wg.Wait()
	return results, nil
}

// Session is one visitor's walk through the journey.
type Session struct {
	Graph    domain.ScenarioGraph
	Start    domain.ID
	MaxSteps int
	User     VirtualUser
	// Seed fixes the walk, the inputs it asks for and, through Think, its pauses.
	Seed  int64
	Think ThinkFunc // nil = no pauses
	// Leave, when closed, sends the visitor home after the request in flight: no
	// further step, no waiting out a pause. Cancelling the context instead would
	// abort that request and record it as a failure the target never had.
	Leave <-chan struct{}
}

// Walk drives a single visitor through one journey: it walks the graph from the
// start (seeded for reproducibility) and for every visited node calls the API
// bound to it, pausing between consecutive steps when the session has a Think.
// Each StepResult is handed to emit the moment its request finishes, so a caller
// that stamps it with the current time records when it really happened, and a
// live view sees a long visit while it is still going on. emit is called from
// the calling goroutine only.
//
// Per-request failures are results, not errors: the returned error means the
// session could not start (an unknown API template). The walk stops promptly
// when ctx is cancelled.
func (r *Runner) Walk(ctx context.Context, s Session, emit func(StepResult)) error {
	nodeTmpl, err := r.resolveNodeTemplates(s.Graph)
	if err != nil {
		return err
	}
	r.runSession(ctx, s, nodeTmpl, emit)
	return nil
}

// Path returns the nodes a visitor with this seed walks, without sending
// anything. It is the very walk Walk performs, so a caller can plan which visits
// to play (to make sure every step is tried, say) before playing them.
//
// Deviation is injected here. A configured rate takes WalkWithDeviation with
// Abandon and Explore both enabled — real users both leave mid-flow and wander
// onto unlikely screens, and with both set the engine splits each deviation
// 50:50 between the two (engine/deviation.go) — so the one rate yields a balanced
// mix while dependency edges stay inviolable. Rate 0 takes the plain Walk, so an
// undeviated session draws exactly the random sequence it always did.
func (r *Runner) Path(g domain.ScenarioGraph, start domain.ID, maxSteps int, seed int64) ([]domain.ID, error) {
	walker, err := engine.NewWalker(g, seed)
	if err != nil {
		return nil, err
	}
	if r.deviation > 0 {
		return walker.WalkWithDeviation(start, maxSteps, engine.DeviationPolicy{
			Rate:    r.deviation,
			Abandon: true,
			Explore: true,
		})
	}
	return walker.Walk(start, maxSteps)
}

// runSession is the shared session body used by both Run (fanned out per user)
// and Walk (one visitor). nodeTmpl is the already-resolved node→template map, so
// callers driving many sessions resolve templates once rather than per session.
// Each produced StepResult is handed to emit the moment it is known (including
// the single error result when the walk itself fails), so the caller chooses
// whether to accumulate them or stream them to a sink. emit must not be nil; for
// one session it is called only from this goroutine, but Run's shared emit is
// invoked from many sessions at once, so that emit is responsible for its own
// concurrency-safety.
func (r *Runner) runSession(ctx context.Context, s Session, nodeTmpl map[domain.ID]domain.APITemplate, emit func(StepResult)) {
	g, u, seed, think := s.Graph, s.User, s.Seed, s.Think
	path, err := r.Path(g, s.Start, s.MaxSteps, seed)
	if err != nil {
		emit(StepResult{UserID: u.ID, Err: err, Seed: seed})
		return
	}

	begun := false
	var inputs lazyRNG     // draws which seen path each step asks for
	var prevNode domain.ID // the node the user came from; "" at the entry
	sessionVars := copyVars(u.Vars)
	if _, taken := sessionVars[VisitorVar]; !taken {
		// An account goes by the name it was made under, whoever comes with it.
		sessionVars[VisitorVar] = cmp.Or(u.cred().Visitor, r.visitorName(u.ID))
	}
	jar := newCookies(u.cred().Cookies)
	outside := func(int, string) bool { return false }
	if u.cred().Empty() {
		outside = beforeLogin(path, nodeTmpl, g.Edges)
	}
	scenarioID := r.scenarioID
	if scenarioID == "" {
		scenarioID = g.ID
	}
	onward := "" // where the server sent the visitor on to, which is where they go next
	for i, nodeID := range path {
		if ctx.Err() != nil || left(s.Leave) {
			break // cancelled (kill switch) or sent home: stop this user's journey
		}
		from := prevNode
		prevNode = nodeID // advance even for pure-state nodes, so edges are correct
		tmpl, ok := nodeTmpl[nodeID]
		if !ok {
			// Pure-state node (a terminal like done/exit): no request fires, but
			// emit a terminal transition so the live view can show how many users
			// ended here (completion vs drop-off). Skip the synthetic entry hop
			// (from == "") since "ending" only makes sense after a real step.
			if r.eventSink != nil && from != "" {
				r.eventSink(StepEvent{UserID: u.ID, From: string(from), To: string(nodeID), OK: true, Terminal: true})
			}
			continue
		}
		// Think time is the pause a real user takes between actions; apply it
		// before each request after the first, and make it cancellable so the
		// kill switch is not blocked by a pending pause.
		if begun && think != nil {
			if d := think(); d > 0 && !r.pause(ctx, s.Leave, d) {
				break
			}
		}
		if p := r.pickers[tmpl.ID]; p != nil {
			tmpl.Path = p.pick(inputs.rng(seed))
		}
		to := onward
		onward = ""
		if to != "" {
			tmpl.Path = "" // it may need a value that nobody has, and is not needed itself
		}
		// Resolve the credential per step: u.cred() reads the live value from a
		// holder when the user carries one (the login/refresh path, so a mid-run
		// token rotation is visible on the next request), and otherwise returns the
		// static u.Cred without touching any lock — the unchanged static path.
		render := func() (RenderedRequest, error) {
			req, err := Render(tmpl, r.baseURL, u.cred(), sessionVars)
			req.URL = cmp.Or(to, req.URL)
			req.Correlation = RequestCorrelation{RunID: r.runID, ScenarioID: scenarioID, NodeID: nodeID, SessionID: u.ID}
			req.Jar, req.SkipTLSVerify = jar, r.skipTLSVerify
			if tmpl.SomebodyElse {
				req.Jar = newCookies(nil) // many servers would give the visitor's session to whoever logs in with it
			}
			req.Next, req.Whole = r.nextOf(path[i+1:], nodeTmpl), len(tmpl.Extract) > 0
			return req, err
		}
		req, err := render()
		if err != nil {
			err = fmt.Errorf("%w: %w", errUnprepared, err)
			emit(StepResult{UserID: u.ID, NodeID: nodeID, Err: err, URL: tmpl.Path, Seed: seed})
			continue
		}
		url := r.pathOf(req.URL)
		resp, sErr := r.send(ctx, s.Leave, req)
		// A token that has run out is renewed, and the request goes out once more, as every
		// client does it. Only the second answer counts then. When the login can't be renewed,
		// or the server doesn't take the new one either, the visitor is stuck with the 401,
		// and that is what the result has to say.
		if sErr == nil && resp.StatusCode == http.StatusUnauthorized && !tmpl.SomebodyElse && u.Refresh != nil && u.Refresh(ctx) == nil {
			jar.add(u.cred().Cookies)
			if req, sErr = render(); sErr == nil {
				resp, sErr = r.send(ctx, s.Leave, req)
			}
		}
		if errors.Is(sErr, errLeft) {
			break
		}
		if sErr != nil && ctx.Err() != nil {
			// We hung up, not the target: the run was stopped while the answer was
			// on its way. What it would have been is unknown, so nothing is recorded.
			break
		}
		if sErr == nil && resp.Login != "" && !outside(i, resp.Login) {
			sErr = errLogin
		}
		// An error page has nothing to extract, and its status says what went wrong.
		if sErr == nil && resp.StatusCode < 400 && len(tmpl.Extract) > 0 {
			extracted, err := ExtractVariables(resp.Body, tmpl.Extract)
			if err != nil {
				sErr = fmt.Errorf("%w: %w", errIncomplete, err)
			} else {
				for k, v := range extracted {
					sessionVars[k] = v
				}
			}
		}
		if sErr == nil {
			onward = resp.Next
		}
		sr := StepResult{UserID: u.ID, NodeID: nodeID, Resp: resp, Err: sErr, URL: url, Sent: sent(req), Seed: seed}
		emit(sr)
		r.show(sr, from)
		begun = true
	}
}

// sentBy makes the numbers differ from one process to the next, so that none of them gives
// away what was in a body.
var sentBy = maphash.MakeSeed()

// sent is StepResult.Sent for a request.
func sent(req RenderedRequest) uint64 {
	var h maphash.Hash
	h.SetSeed(sentBy)
	h.WriteString(req.Method + " " + req.URL + "\n")
	h.Write(req.Body)
	return max(1, h.Sum64())
}

// pathOf cuts the target off an address.
func (r *Runner) pathOf(url string) string {
	return strings.TrimPrefix(url, strings.TrimRight(r.baseURL, "/"))
}

// nextOf returns a test for the first request on the rest of a path, see
// RenderedRequest.Next. It is nil when there is none.
func (r *Runner) nextOf(path []domain.ID, nodeTmpl map[domain.ID]domain.APITemplate) func(method, url string) bool {
	for _, id := range path {
		if t, ok := nodeTmpl[id]; ok {
			return func(method, url string) bool {
				path := r.pathOf(url)
				return method == t.Method && path != url && isOneOf(t.Path, path)
			}
		}
	}
	return nil
}

// isOneOf reports whether a path is one of those a template stands for: /orders/7 is one of
// /orders/{id}, and of /orders/{{.order}}.
func isOneOf(pattern, path string) bool {
	pattern, _, _ = strings.Cut(pattern, "?")
	path, _, _ = strings.Cut(path, "?")
	return slices.EqualFunc(strings.Split(pattern, "/"), strings.Split(path, "/"), func(want, got string) bool {
		if strings.Contains(want, "{") {
			return got != ""
		}
		plain, err := url.PathUnescape(got)
		return want == got || err == nil && want == plain
	})
}

// show tells the live view about a finished request. from is the step before it.
func (r *Runner) show(sr StepResult, from domain.ID) {
	if r.eventSink == nil || errors.Is(sr.Err, ErrNotSent) {
		return
	}
	r.eventSink(StepEvent{
		UserID:    sr.UserID,
		From:      string(from),
		To:        string(sr.NodeID),
		Status:    sr.Resp.StatusCode,
		LatencyMs: sr.Resp.LatencyMs,
		OK:        !sr.Failed(),
		More:      sr.Resp.More,
	})
}

// thinkFor builds one closed-model user's think pacer from the Runner's
// configured think time: a uniform draw in [MinMs, MaxMs] from a user-local RNG
// derived from the user's walk seed, so pacing is reproducible and never shared
// across session goroutines. A zero range yields nil — no pause — which keeps
// the historical closed behavior (and test runtime) unless a think time was
// explicitly configured. The seed is XOR-offset so think draws do not correlate
// with traversal choices, mirroring the open scheduler's thinkFunc.
func (r *Runner) thinkFor(seed int64) ThinkFunc {
	if r.think.MaxMs <= 0 {
		return nil
	}
	rng := rand.New(rand.NewSource(seed ^ 0x5DEECE66D))
	span := r.think.MaxMs - r.think.MinMs
	return func() time.Duration {
		ms := r.think.MinMs
		if span > 0 {
			ms += rng.Intn(span + 1)
		}
		return time.Duration(ms) * time.Millisecond
	}
}

// VisitorVar is a variable every template may use: a name no other visitor has,
// neither in this run nor in another one. A sign-up needs it, because the second
// visitor with the same email address would be turned away.
const VisitorVar = "visitor"

// blank matches a place that is filled in with a variable.
func blank(name string) *regexp.Regexp {
	return regexp.MustCompile(`\{\{[^{}]*\.` + regexp.QuoteMeta(name) + `\b`)
}

var visitorIn, numberIn, subjectIn = blank(VisitorVar), blank("userIndex"), blank("subject")

// uses reports whether a request is filled in with a variable.
func uses(t domain.APITemplate, name string) bool {
	in := blank(name).MatchString
	return in(t.Path) || in(t.PayloadTemplate) || slices.ContainsFunc(slices.Collect(maps.Values(t.Headers)), in)
}

// visitorName is the name of a visitor. None has that of another in it, as user-11 has user-1: many
// a search finds both.
func (r *Runner) visitorName(id string) string {
	if kind := strings.TrimRight(id, "0123456789"); kind != "" && kind != id {
		id = id[len(kind):] + "-" + strings.TrimRight(kind, "-")
	}
	return strings.TrimPrefix(string(r.runID)+"-"+id, "-")
}

func copyVars(vars map[string]string) map[string]string {
	out := make(map[string]string, len(vars))
	for k, v := range vars {
		out[k] = v
	}
	return out
}

// left reports whether the visitor has been sent home. A nil channel never is.
func left(leave <-chan struct{}) bool {
	select {
	case <-leave:
		return true
	default:
		return false
	}
}

// pause waits out a think time, cut short by the context or by Leave. It reports
// false when the visit should end.
func (r *Runner) pause(ctx context.Context, leave <-chan struct{}, d time.Duration) bool {
	if leave == nil {
		return r.sleepFn(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-leave:
		return false
	case <-ctx.Done():
		return false
	}
}

// sleep pauses for d or until ctx is done, whichever comes first. It reports
// true if the full duration elapsed and false if ctx was cancelled, so callers
// can stop a session promptly on the kill-switch path. The timer is always
// stopped to avoid leaking it when ctx wins the race.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// resolveNodeTemplates maps each node to its API template (if any).
func (r *Runner) resolveNodeTemplates(g domain.ScenarioGraph) (map[domain.ID]domain.APITemplate, error) {
	out := make(map[domain.ID]domain.APITemplate, len(g.Nodes))
	for _, n := range g.Nodes {
		if n.APITemplateID == "" {
			continue
		}
		tmpl, ok := r.templates[n.APITemplateID]
		if !ok {
			return nil, fmt.Errorf("load: node %q references unknown api template %q", n.ID, n.APITemplateID)
		}
		tmpl.ID = n.APITemplateID // what it is filed under counts, also when it doesn't say
		out[n.ID] = tmpl
	}
	return out, nil
}
