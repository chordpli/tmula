package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/fill"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/mask"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/runspec"
	"github.com/chordpli/tmula/server/internal/verdict"
	"github.com/chordpli/tmula/server/internal/workload"
)

const (
	// soloTries is how often every step is tried by a lone visitor before the
	// crowd: enough for the median that defines "normal speed" to ignore one slow
	// first request.
	soloTries = 5
	// soloVisits bounds the visits spent on that, soloCandidates how many arrivals
	// are looked through to find the few that cover every step.
	soloVisits     = 40
	soloCandidates = 1000
	// stuckTries is how often a step has to fail, without ever working, until it is
	// clear that nobody gets past it and no crowd is going to come.
	stuckTries = 3

	// A lone visitor sends loneShare of the crowd's peak at the most, within these
	// bounds, in requests per second. Asking again the moment the answer is there, one
	// visitor gets more out of a quick target than the crowd did, and a step that gives
	// way to the load then gives way to the replays as well.
	loneShare = 0.2
	loneLeast = 5
	loneMost  = 50

	// drainLimit is how long visits may go on after the last arrival.
	drainLimit = 3 * time.Second

	// moreHold is how much longer the load may stay at the top when a step got into
	// trouble so late that nobody can tell yet whether that passes.
	moreHold = 10 * time.Second

	// The crowd is called off when the target is down: at least hopelessCalls
	// answers in the last few seconds, hopelessShare of them failures, for
	// hopelessSeconds in a row. More load would only repeat what is already known. All in
	// all that is a bit more than the 8 seconds in which trouble may pass by itself, see
	// verdict.Analysis.Settled: a server that restarts is not down.
	hopelessCalls   = 30
	hopelessShare   = 0.8
	hopelessSeconds = 7

	// maxMisses is how many visits in a row may fail to reach a step before the
	// question about it is given up: something in front of it is still broken.
	maxMisses = 5

	// After the crowd the target gets time to catch its breath, or a queue that is
	// still draining would be mistaken for a bug.
	recoverPause = 500 * time.Millisecond
	recoverLimit = 15 * time.Second

	// analyzeShare is the most of one processor the running commentary may use.
	analyzeShare = 0.1
)

// probeRun plays the three phases of a probe; see domain.Probe.
type probeRun struct {
	s    *Server
	rs   *runState
	spec RunSpec
	plan domain.Probe
	// visitors describes every visitor of the run, alone or not: what they walk and
	// how they sign in.
	visitors workload.Options
	signIn   []domain.ID // what each of them sends first, see RunSpec.SignIn
	solo     *load.Runner
	agg      *obs.Aggregator
	perVisit map[domain.ID]float64 // see RunSpec.CallsPerVisit
	pages    samePage

	// clean are the solo visits that went through before the crowd. They are what
	// tells, afterwards, whether the target is back on its feet.
	clean []visit
	// gap is the least time between two requests of the lone visitor, nextTry when the
	// next one may be sent.
	gap     time.Duration
	nextTry time.Time
	walks   int   // visits walked alone so far
	latest  int64 // the highest arrival number so far
	taken   int   // accounts that somebody has come with so far
	// first is the account of the first visitor of the crowd, lone are those of the lone ones by
	// their session, and logins is how many there are, see verdict.Input.
	first, logins int
	lone          map[string]int

	problem      verdict.Problem
	crowdSent    bool
	stoppedEarly bool
	turnedAway   int // visits not sent because too many were open
	cutShort     bool
	recoveredIn  float64
	neverBack    bool             // see verdict.Input
	missing      []domain.Finding // see runState.missing
}

// visit is one visitor's walk, identified the way the scheduler numbers arrivals:
// the same number always means the same steps and the same inputs.
type visit struct {
	arrival int64
	// account is the one the visitor comes with, counted from 0. The lone visitors walk like
	// some of the crowd, but with accounts of their own: where everybody may book a table
	// once, the second one with the same account is turned away, however little is going on.
	account int
	segment *domain.Segment // the persona, nil without a mix
	upTo    int             // steps to take; the walk ends there, or before it begins if negative
	steps   []domain.ID     // the nodes on the way that send a request
}

// executeProbe answers "what breaks first, and is it load or a bug?". Whatever
// happens on the way — a dead target, a kill, a step nobody can pass — the
// verdict says what was learned up to there.
func (s *Server) executeProbe(ctx context.Context, rs *runState, spec RunSpec) error {
	provider, wireAuth, err := s.openAuth(ctx, rs, spec)
	if err != nil {
		return err
	}
	p := &probeRun{
		s: s, rs: rs, spec: spec, plan: *spec.Probe, agg: obs.NewAggregator(),
		visitors: s.visitorOptions(rs, spec, provider, wireAuth),
		solo:     s.soloRunner(rs, spec),
		perVisit: spec.CallsPerVisit(),
		logins:   logins(spec),
		lone:     make(map[string]int),
	}
	for _, n := range spec.SignIn() {
		p.signIn = append(p.signIn, n.ID)
	}
	p.gap = time.Duration(float64(time.Second) / min(max(p.plan.PeakRPS*loneShare, loneLeast), loneMost))
	rs.live.describe(p.plan, spec.RequestsPerVisit())
	if err := p.play(ctx); err != nil {
		return err // no visit could even begin, so there is nothing to judge
	}
	answer := verdict.Analyze(p.input())
	rs.conclude(spec, &answer, p.missing...)
	return nil
}

func (p *probeRun) play(ctx context.Context) error {
	if err := p.alone(ctx); err != nil {
		return err
	}
	if ctx.Err() != nil {
		p.cutShort = true
		return nil
	}
	so := verdict.Analyze(p.input())
	if so.Outcome == verdict.OutcomeUnreachable {
		p.problem = CheckTarget(ctx, p.spec.TargetEnv.BaseURL, "", p.spec.TargetEnv.SkipTLSVerify).Problem
	}
	if so.Outcome == verdict.OutcomeUnreachable || (so.Outcome == verdict.OutcomeBlocked && !p.plan.KeepGoing) {
		return nil // a crowd would only say the same, louder
	}
	p.countRedirects()
	if err := p.crowd(ctx); err != nil {
		return err
	}
	p.cutShort = ctx.Err() != nil
	p.replay(ctx)
	return nil
}

// countRedirects sends fewer visitors if their requests take more than one each. The peak
// is what the target gets, and it has to answer a redirect as well as the page behind it.
func (p *probeRun) countRedirects() {
	calls, more := make(map[domain.ID]float64), make(map[domain.ID]float64)
	for _, o := range p.agg.Observations() {
		calls[o.APIID]++
		more[o.APIID] += float64(o.More)
	}
	planned, sent := p.spec.RequestsPerVisit(), 0.0
	for id, n := range p.perVisit {
		if sent += n; calls[id] > 0 {
			sent += n * more[id] / calls[id]
		}
	}
	w := *p.spec.Workload
	if sent <= planned || math.Abs(w.Arrival.PeakRate*planned-p.plan.PeakRPS) > 0.01*p.plan.PeakRPS {
		return // there are none, or somebody has said how many visitors are to come
	}
	w.Arrival.StartRate *= planned / sent
	w.Arrival.PeakRate *= planned / sent
	p.spec.Workload = &w
	p.visitors.Model = w
}

// alone walks a few visits one after another, so that every step is known to work
// (or not) without any load.
func (p *probeRun) alone(ctx context.Context) error {
	limit := time.Duration(p.plan.AloneSeconds) * time.Second
	p.rs.live.enter(string(verdict.Alone), limit)
	deadline := time.Now().Add(limit)
	answered := false
	failed, worked := make(map[domain.ID]int), make(map[domain.ID]bool)
	stuck := func(id domain.ID) bool { return failed[id] >= stuckTries && !worked[id] }
	for i, v := range p.soloPlan() {
		if ctx.Err() != nil || (i > 0 && time.Now().After(deadline)) {
			return nil
		}
		clean := true
		v = p.asSomebodyNew(v)
		err := p.walk(ctx, v, verdict.Alone, func(r verdict.Request) {
			answered = answered || r.Status > 0
			if r.Failed {
				clean = false
				failed[r.Step]++
			} else {
				worked[r.Step] = true
			}
		})
		if err != nil {
			return err
		}
		if !answered && i >= 1 {
			return nil // nobody is there; the verdict will say so
		}
		if slices.ContainsFunc(v.steps, stuck) && !p.plan.KeepGoing {
			return nil
		}
		if clean {
			p.clean = append(p.clean, v)
		}
	}
	return nil
}

// soloPlan picks the visits to walk alone: the few arrivals that together try
// every step soloTries times. They are arrivals the crowd will contain as well,
// so nothing is tried here that a real visitor would not do.
func (p *probeRun) soloPlan() []visit {
	var candidates []visit
	need := make(map[domain.ID]int)
	for k := int64(1); k <= soloCandidates; k++ {
		var seg *domain.Segment
		if n := len(p.spec.Segments); n > 0 {
			seg = &p.spec.Segments[int(k-1)%n]
		}
		v, ok := p.visit(k, seg)
		if !ok || len(v.steps) == 0 {
			continue
		}
		for _, id := range v.steps {
			need[id] = soloTries
		}
		candidates = append(candidates, v)
	}
	var plan []visit
	for len(plan) < soloVisits {
		best, gain := -1, 0
		for i, v := range candidates {
			g := 0
			counted := make(map[domain.ID]bool, len(v.steps))
			for _, id := range v.steps {
				if need[id] > 0 && !counted[id] {
					counted[id] = true
					g++
				}
			}
			if g > gain || (g == gain && g > 0 && len(v.steps) < len(candidates[best].steps)) {
				best, gain = i, g
			}
		}
		if best < 0 {
			break
		}
		for _, id := range candidates[best].steps {
			need[id]--
		}
		plan = append(plan, candidates[best])
		candidates = append(candidates[:best], candidates[best+1:]...)
	}
	return plan
}

// asSomebodyNew gives a visit the first account that nobody has come with yet. When all of
// them are in use, they begin again with the first.
func (p *probeRun) asSomebodyNew(v visit) visit {
	v.account = p.taken
	p.taken++
	return v
}

// visit works out the walk of one arrival without sending anything.
func (p *probeRun) visit(arrival int64, seg *domain.Segment) (visit, bool) {
	start, maxSteps := p.journey(seg)
	path, err := p.solo.Path(p.spec.Graph, start, maxSteps, p.spec.Seed+arrival)
	if err != nil {
		return visit{}, false
	}
	v := visit{arrival: arrival, segment: seg, upTo: maxSteps, steps: slices.Clone(p.signIn)}
	for _, id := range path {
		if p.sends(id) {
			v.steps = append(v.steps, id)
		}
	}
	return v, true
}

// until shortens a visit to the last time it reaches step, and reports false when
// it never does.
func (p *probeRun) until(v visit, step domain.ID) (visit, bool) {
	if slices.Contains(p.signIn, step) {
		v.upTo = -1
		return v, true
	}
	start, maxSteps := p.journey(v.segment)
	path, err := p.solo.Path(p.spec.Graph, start, maxSteps, p.spec.Seed+v.arrival)
	if err != nil {
		return v, false
	}
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == step {
			v.upTo = i
			return v, true
		}
	}
	return v, false
}

func (p *probeRun) journey(seg *domain.Segment) (domain.ID, int) {
	start, maxSteps := p.spec.Start, p.spec.MaxSteps
	if seg != nil {
		if seg.Start != "" {
			start = seg.Start
		}
		if seg.MaxSteps > 0 {
			maxSteps = seg.MaxSteps
		}
	}
	return start, maxSteps
}

func (p *probeRun) sends(id domain.ID) bool { return p.template(id) != "" }

// asks reports whether a step only asks for something.
func (p *probeRun) asks(id domain.ID) bool {
	return p.spec.Templates[p.template(id)].Method == http.MethodGet
}

func (p *probeRun) template(id domain.ID) domain.ID {
	for _, n := range p.spec.Graph.Nodes {
		if n.ID == id {
			return n.APITemplateID
		}
	}
	return ""
}

// samePage notices a server that answers every address with one and the same page. The
// server of a web app does that, for example, and it is easily mistaken for the one that
// does the work.
type samePage struct {
	page         [sha256.Size]byte
	steps, paths map[string]bool
	mixed        bool // two answers were different, or one was no page
}

// saw takes the answer to a request that asked for something.
func (s *samePage) saw(o obs.RequestObservation, body []byte) {
	page := sha256.Sum256(body)
	switch {
	case o.Failed() || !strings.HasPrefix(http.DetectContentType(body), "text/html") || len(s.steps) > 0 && page != s.page:
		s.mixed = true
		return
	case len(s.steps) == 0:
		s.steps, s.paths = make(map[string]bool), make(map[string]bool)
	}
	path, _, _ := strings.Cut(o.URL, "?")
	s.page, s.steps[string(o.APIID)], s.paths[path] = page, true, true
}

func (s *samePage) everywhere() bool { return !s.mixed && len(s.steps) > 1 && len(s.paths) > 1 }

// walk plays one visit alone, with no more pauses than it takes to stay a small part
// of the crowd: longer ones would only make the user wait. Requests of a named phase
// are recorded for the analysis; an empty phase leaves no trace there. saw gets to know them
// as the analysis does.
func (p *probeRun) walk(ctx context.Context, v visit, phase verdict.Phase, saw func(verdict.Request)) error {
	start, _ := p.journey(v.segment)
	persona := ""
	if v.segment != nil {
		persona = v.segment.Name
	}
	// Whoever comes again is a new visitor all the same: a server that has given an account
	// to this name would turn the second sign-up away.
	p.walks++
	user := p.visitors.User
	user.ID = fmt.Sprintf("%s-%d-%d", cmp.Or(string(phase), phaseRecover), v.arrival, p.walks)
	p.lone[user.ID] = v.account
	note := func(sr load.StepResult) {
		o := workload.Observe(sr, persona, string(phase), p.spec.Seed, time.Now())
		p.nextTry = o.TS.Add(p.gap - time.Duration(o.LatencyMs*float64(time.Millisecond)))
		if phase != "" {
			p.agg.Add(o)
		}
		if phase == verdict.Alone && p.asks(o.APIID) {
			p.pages.saw(o, sr.Resp.Body)
		}
		o.URL = mask.Address(o.URL)
		saw(p.whose(asRequest(o)))
	}
	if !p.rest(ctx) {
		return nil
	}
	if in, err := p.visitors.SignIn(ctx, p.solo, v.arrival, v.account, &user, note); !in || v.upTo < 0 || !p.rest(ctx) {
		return err
	}
	return p.solo.Walk(ctx, load.Session{
		Graph: p.spec.Graph, Start: start, MaxSteps: v.upTo, User: user, Seed: p.spec.Seed + v.arrival, Think: p.pace,
	}, note)
}

// rest waits until the lone visitor may send the next request, and reports false when
// the run was stopped meanwhile.
func (p *probeRun) rest(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(p.pace()):
		return true
	}
}

// pace is how long the lone visitor has to wait before the next request.
func (p *probeRun) pace() time.Duration { return time.Until(p.nextTry) }

// crowd lets the load climb and holds it at the top, unless something gave way before,
// and calls it off when the target is down.
func (p *probeRun) crowd(ctx context.Context) error {
	p.crowdSent, p.first = true, p.taken
	p.rs.live.enter(string(verdict.Crowd), climb(p.spec.Workload))

	stop := make(chan struct{})
	var enough atomic.Bool
	came := time.Now()
	length := time.Duration(p.spec.Workload.DurationSeconds) * time.Second
	watchCtx, endWatch := context.WithCancel(ctx)
	defer endWatch()
	var watching sync.WaitGroup
	watching.Add(1)
	go func() {
		defer watching.Done()
		p.watch(watchCtx, came, stop, &enough)
	}()

	opts := p.visitors
	opts.Phase = string(verdict.Crowd)
	opts.Taken = p.first
	opts.Aggregator = p.agg
	opts.Collector = p.rs.collector
	opts.Visitors = &p.rs.live.visitors
	opts.Stop = stop
	opts.Linger = func() bool { return !enough.Load() && time.Since(came) < length+moreHold }
	opts.Drain = drainLimit
	res, err := workload.New(p.s.runnerFor(p.rs, p.spec, load.WithPatience(p.patience()))).Run(ctx, opts)
	endWatch()
	watching.Wait()
	if err != nil {
		return err
	}
	p.turnedAway = res.Dropped
	p.missing = p.rs.missing(p.spec, res)
	return nil
}

func (p *probeRun) patience() time.Duration {
	return time.Duration(p.plan.PatienceSeconds) * time.Second
}

// climb is how long the load of an open workload takes to reach its peak. What is left
// of the workload then keeps it there.
func climb(w *domain.WorkloadModel) time.Duration {
	seconds := w.DurationSeconds
	if a := w.Arrival; a.Shape == domain.RateRamp && a.RampSeconds > 0 {
		seconds = min(seconds, a.RampSeconds)
	}
	return time.Duration(seconds) * time.Second
}

// watch comments on the load for whoever is looking, since it came. It closes stop when
// going on makes no sense. When the time is up it says so by enough, unless it takes more
// of the load to tell what is going on.
func (p *probeRun) watch(ctx context.Context, came time.Time, stop chan<- struct{}, enough *atomic.Bool) {
	up := climb(p.spec.Workload)
	length := time.Duration(p.spec.Workload.DurationSeconds) * time.Second
	tick, end := time.NewTicker(time.Second), time.NewTimer(time.Until(came.Add(length)))
	defer tick.Stop()
	defer end.Stop()
	hopeless, holding, longer, next := 0, false, false, came
	for {
		timeIsUp := false
		select {
		case <-ctx.Done():
			return
		case <-end.C:
			timeIsUp = true
		case <-tick.C:
			if calls, failed := p.rs.live.lately(); calls >= hopelessCalls && float64(failed) >= hopelessShare*float64(calls) {
				hopeless++
			} else {
				hopeless = 0
			}
			if hopeless == hopelessSeconds {
				p.stoppedEarly = true
				close(stop)
				return
			}
		}
		began := time.Now()
		in := began.Sub(came)
		arrived := !holding && length > up && in >= up
		if !arrived && !timeIsUp && began.Before(next) {
			continue
		}
		so := verdict.Analyze(p.input())
		p.rs.live.judged(so)
		// Looking at everything again takes longer as the run grows.
		next = time.Now().Add(time.Duration(float64(time.Since(began)) / analyzeShare))
		if in >= up && so.Settled(in.Seconds()) {
			close(stop)
			return
		}
		if arrived {
			holding = true
			p.rs.live.enter(phaseHold, length-up)
		}
		switch {
		case in < length:
		case !so.Undecided():
			enough.Store(true)
		case !longer:
			longer = true
			p.rs.live.extend(moreHold)
		}
	}
}

// replay walks the visits that went wrong once more, alone. If they still fail it
// is a bug; if they do not, often enough to rule out luck, it was the load.
func (p *probeRun) replay(ctx context.Context) {
	questions := verdict.Questions(p.input())
	if len(questions) == 0 || ctx.Err() != nil {
		return
	}
	went := p.visitsBySession()
	p.latest = soloCandidates
	for _, v := range went {
		p.latest, p.taken = max(p.latest, v.arrival), max(p.taken, v.account+1)
	}
	p.recover(ctx, questions[0])

	limit := time.Duration(p.plan.ReplaySeconds) * time.Second
	p.rs.live.enter(string(verdict.Replay), limit)
	deadline := time.Now().Add(limit)
	for i, q := range questions {
		// An even share of the time that is left; what one question does not need
		// goes to the next. A walk also answers every other question on its way.
		until := time.Now().Add(time.Until(deadline) / time.Duration(len(questions)-i))
		misses := 0
		for n := 0; !q.Settled() && misses < maxMisses && ctx.Err() == nil && time.Now().Before(until); n++ {
			p.rs.live.asks(q.Step, n)
			session, who := q.Next()
			v, ok := p.until(went[session], q.Step)
			if !ok {
				break
			}
			var visit []verdict.Request
			err := p.walk(ctx, p.comer(v, who, q.Step), verdict.Replay, func(r verdict.Request) { visit = append(visit, r) })
			if err != nil {
				break // the visitor cannot sign in any more; what is known has to do
			}
			misses++
			for _, other := range questions {
				if other.Add(visit) && other == q {
					misses = 0
				}
			}
		}
	}
	p.rs.live.asks("", 0)
}

// comer is the visit that a question asks for, given one in which the step went wrong.
func (p *probeRun) comer(v visit, who verdict.Comer, step domain.ID) visit {
	switch who {
	case verdict.SameVisit:
		return p.asSomebodyNew(v)
	case verdict.SomebodyElse:
		return p.somebodyElse(v, step)
	}
	return v
}

// somebodyElse finds a visitor who gets to the step like v, but has not come in this run
// yet. If there is hardly anybody of that kind, it is somebody who walks like v.
func (p *probeRun) somebodyElse(v visit, step domain.ID) visit {
	for range soloCandidates {
		p.latest++
		if other, ok := p.until(visit{arrival: p.latest, segment: v.segment}, step); ok {
			return p.asSomebodyNew(other)
		}
	}
	return p.asSomebodyNew(v)
}

// recover waits until a visit that worked before the crowd works again, which
// separates "still busy with the queue we left" from "broken for good".
func (p *probeRun) recover(ctx context.Context, q *verdict.Question) {
	var tries []visit
	for _, v := range p.clean {
		if short, ok := p.until(v, q.Step); ok {
			tries = append(tries, short)
		}
	}
	p.rs.live.enter(phaseRecover, recoverLimit)
	left := time.Now()
	for n := 0; time.Since(left) < recoverLimit; n++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(recoverPause):
		}
		if len(tries) == 0 {
			return // nothing to compare with: a pause has to be enough
		}
		// It has worked for the account of that visit, and some things work only once: signing
		// up, for one. So it takes somebody new to tell.
		v := p.asSomebodyNew(tries[n%len(tries)])
		tried, clean, there := time.Now(), true, false
		err := p.walk(ctx, v, "", func(r verdict.Request) {
			// On the way there the server may turn away whoever comes by now, because a coupon
			// is used up. That is an answer, and no sign that it is busy.
			clean = clean && !q.Bad(r) && (!r.Failed || r.Refused())
			there = there || r.Step == q.Step
		})
		// A walk that was stopped on its way had no answer to complain about either.
		if err == nil && clean && there {
			p.recoveredIn = tried.Sub(left).Seconds()
			return
		}
	}
	p.neverBack = true
}

// visitsBySession maps the session ids of the crowd back to the visits behind
// them, so they can be walked again, with the same accounts.
func (p *probeRun) visitsBySession() map[string]visit {
	segments := make(map[string]*domain.Segment, len(p.spec.Segments))
	for i := range p.spec.Segments {
		segments[p.spec.Segments[i].Name] = &p.spec.Segments[i]
	}
	out := make(map[string]visit)
	for _, o := range p.agg.Observations() {
		if o.Phase == string(verdict.Crowd) {
			out[o.SessionID] = visit{arrival: o.UserIndex, account: p.first + int(o.UserIndex-1), segment: segments[o.Persona]}
		}
	}
	return out
}

func (p *probeRun) input() verdict.Input {
	in := verdictInput(p.spec, p.perVisit, p.agg.Observations())
	for i, r := range in.Requests {
		in.Requests[i] = p.whose(r)
	}
	in.Expected = p.first + arrivals(p.spec.Workload)
	in.Alike = p.pages.everywhere()
	in.NeverBack = p.neverBack
	in.Problem = p.problem
	in.CrowdSent = p.crowdSent
	in.StoppedEarly = p.stoppedEarly
	in.TurnedAway = p.turnedAway
	in.CutShort = p.cutShort
	in.RecoveredIn = p.recoveredIn
	in.Stalls = p.rs.stalls.seen()
	return in
}

// whose finds out who has sent a request, see verdict.Request: which login that was, and which
// of the crowd. The lone visitors walk like one of them, but only those who come again are the
// same person.
func (p *probeRun) whose(r verdict.Request) verdict.Request {
	inCrowd := p.first + int(r.Visitor-1)
	account, alone := p.lone[r.Session]
	switch {
	case !alone:
		account = inCrowd
	case account != inCrowd:
		r.Visitor = 0
	}
	if p.logins > 0 {
		r.Login = account%p.logins + 1
	}
	return r
}

// arrivals is how many come in the crowd if it is not called off. They come by chance, so
// there may be some more than the average.
func arrivals(w *domain.WorkloadModel) int {
	rate, err := workload.NewRateFunc(w.Arrival)
	if err != nil {
		return 0 // and such a load doesn't start
	}
	n := 0.0
	for s := range w.DurationSeconds {
		n += rate(time.Duration(s)*time.Second + time.Second/2)
	}
	return int(math.Ceil(n + 2*math.Sqrt(n)))
}

// verdictInput describes a run's requests in the terms of the analysis. perVisit is how
// often an average visit comes to each step.
func verdictInput(spec RunSpec, perVisit map[domain.ID]float64, seen []obs.RequestObservation) verdict.Input {
	in := verdict.Input{Target: domain.WithoutLogin(spec.TargetEnv.BaseURL), CrowdSent: true, Requests: make([]verdict.Request, 0, len(seen))}
	if spec.Probe != nil {
		in.BusiestRPS, in.VisitSeconds, in.AskedRPS = spec.Probe.BusiestRPS, spec.Probe.VisitSeconds, spec.Probe.PeakRPS
	}
	if spec.Workload != nil {
		in.CrowdSeconds = climb(spec.Workload).Seconds()
	}
	in.MostRPS, in.MostAtOnce, in.ByMachine = spec.TargetEnv.RateCap.MaxRPS, spec.AtOnce(), spec.Probe == nil
	in.SignedIn, in.Logins = signedIn(spec), logins(spec)
	for _, n := range spec.SignIn() {
		in.Steps = append(in.Steps, verdict.StepInfo{ID: n.ID, Label: n.Label, SignIn: true, PerVisit: perVisit[n.ID]})
	}
	empty := fill.Missing(spec.Graph, spec.Templates)
	starts := []domain.ID{spec.Start}
	for _, seg := range spec.Segments {
		starts = append(starts, seg.Start)
	}
	calls := make(map[domain.ID]domain.ID, len(spec.Graph.Nodes))
	answered := make(map[string]bool) // the values that visitors take from an answer
	for _, n := range spec.Graph.Nodes {
		calls[n.ID] = n.APITemplateID
		for name := range spec.Templates[n.APITemplateID].Extract {
			answered[strings.TrimSpace(name)] = true
		}
	}
	for _, id := range spec.Graph.Order(starts...) {
		if calls[id] == "" {
			continue
		}
		call := spec.Templates[calls[id]]
		writes := call.Method != http.MethodGet && call.Method != http.MethodHead
		in.Steps = append(in.Steps, verdict.StepInfo{
			ID: id, Label: spec.StepLabel(id), Login: load.IsLogin(call), Empty: slices.Contains(empty, id), PerVisit: perVisit[id],
			Writes: writes, Same: writes && call.PayloadTemplate != "" && !strings.Contains(call.PayloadTemplate, "{{") && !strings.Contains(call.Path, ".visitor"),
			Fresh: newEachTime(call.PayloadTemplate, answered),
		})
	}
	// The addresses end up in sentences and files that are passed on, so whatever gives a
	// person or a login away goes first. There are few different ones among very many
	// requests.
	clean := make(map[string]string)
	for _, o := range seen {
		path, ok := clean[o.URL]
		if !ok {
			path = mask.Address(o.URL)
			clean[o.URL] = path
		}
		o.URL = path
		in.Requests = append(in.Requests, asRequest(o))
	}
	return in
}

// newEachTime reports whether a body is another one when the same visit comes again: it holds
// a random value, the name of the visitor, or something that visitors take from an answer.
func newEachTime(body string, answered map[string]bool) bool {
	if load.NewID(body) {
		return true
	}
	for name := range runspec.Needs(domain.APITemplate{PayloadTemplate: body}) {
		if answered[name] || name == load.VisitorVar {
			return true
		}
	}
	return false
}

// signedIn reports whether the visitors of a run bring a login: one of their own, or a
// header that all of them send.
func signedIn(spec RunSpec) bool {
	own, shared := headerLogins(spec)
	return own || shared || spec.CredentialPool != nil || len(spec.SignIn()) > 0 ||
		slices.ContainsFunc(spec.Users, func(u load.VirtualUser) bool { return u.Cred.Secret != "" })
}

// journeyRequests is what the steps of the journey send. The spec still has the requests of
// those that are left out.
func journeyRequests(spec RunSpec) []domain.APITemplate {
	var out []domain.APITemplate
	for _, n := range spec.Graph.Nodes {
		if t, sends := spec.Templates[n.APITemplateID]; sends {
			out = append(out, t)
		}
	}
	return out
}

// headerLogins tells what the headers of the journey sign the visitors in with: a login of
// their own, one that they all share, or nothing. A {{.token}} that nobody hands out stays
// empty, which is nothing.
func headerLogins(spec RunSpec) (own, shared bool) {
	from := make(map[string][]domain.APITemplate) // the requests whose answers hold a value
	for _, t := range journeyRequests(spec) {
		for name := range t.Extract {
			name = strings.TrimSpace(name)
			from[name] = append(from[name], t)
		}
	}
	for _, t := range journeyRequests(spec) {
		for name, value := range t.Headers {
			if !mask.Sensitive(name) {
				continue
			}
			needs := runspec.Needs(domain.APITemplate{Path: value})
			shared = shared || len(needs) == 0
			for need := range needs {
				login, handedOut := from[need]
				switch {
				case handedOut && (load.SameForAll(login...) || slices.ContainsFunc(login, samePassword)):
					shared = true // another request may only renew what the login gave
				case handedOut || need != "token" && need != "subject":
					own = true
				}
			}
		}
	}
	return own, shared
}

// logins is how many logins the visitors share. It is 0 when each has one of their own,
// when nobody knows, and when nobody needs one.
func logins(spec RunSpec) int {
	pool := spec.CredentialPool
	switch {
	case pool == nil && len(spec.Users) > 0 && !spec.IsOpen():
		return 0 // each brings what the caller gave them
	case pool == nil:
		own, shared := headerLogins(spec)
		for _, t := range journeyRequests(spec) { // whoever signs in on the way may get a cookie for it
			own, shared = own || sendsPassword(t) && !load.SameForAll(t), shared || samePassword(t)
		}
		if shared && !own {
			return 1
		}
	case pool.Strategy == domain.CredPool:
		return len(pool.Entries)
	case pool.Strategy == domain.CredLogin:
		if pool.EffectiveLoginScope() == domain.LoginShared ||
			len(pool.Entries) == 0 && spec.LoginFlow != nil && load.SameForAll(slices.Collect(maps.Values(spec.LoginFlow.Templates))...) {
			return 1
		}
		return len(pool.Entries)
	}
	return 0
}

// sendsPassword reports whether somebody signs in with a request, or up.
func sendsPassword(t domain.APITemplate) bool {
	found, _ := mask.InBody(t.PayloadTemplate)
	return slices.ContainsFunc(found, func(f mask.Found) bool { return mask.IsPassword(f.Name) })
}

func samePassword(t domain.APITemplate) bool { return sendsPassword(t) && load.SameForAll(t) }

func asRequest(o obs.RequestObservation) verdict.Request {
	phase := verdict.Phase(o.Phase)
	if phase == "" {
		phase = verdict.Crowd // a run without phases is all crowd
	}
	return verdict.Request{
		Step: o.APIID, Phase: phase, End: o.TS, LatencyMs: o.LatencyMs, Status: o.StatusCode,
		Class: o.ErrorClass, Failed: o.Failed(), NotSent: o.NotSent(), Session: o.SessionID, Visitor: o.UserIndex, URL: o.URL, Answer: o.Answer,
		More: o.More, Sent: o.Sent,
	}
}
