package api

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// The phases of a run as the screen sees them. alone, crowd and replay are the
// verdict package's. hold is the end of the crowd, when the load has reached the top
// and stays there; recover is the wait before the replays, whose requests count for
// nothing. cleanup deletes the accounts that were made for the run.
const (
	phaseHold    = "hold"
	phaseRecover = "recover"
	phaseCleanup = "cleanup"
	phaseDone    = "done"
)

// Live is a snapshot of a run in progress.
type Live struct {
	// Phase is alone, crowd, hold, recover, replay, cleanup or done.
	Phase string `json:"phase"`
	// Elapsed and Planned are seconds. Planned is the longest the phase can take;
	// most phases end sooner.
	Elapsed float64 `json:"elapsed"`
	Planned float64 `json:"planned,omitempty"`
	// Load is what the target is getting right now, Levels the levels of load it has
	// been through so far; see verdict.Analysis.
	Load   verdict.Load   `json:"load"`
	Levels []verdict.Load `json:"levels,omitempty"`
	// Steps holds every step that has been visited in this phase.
	Steps map[domain.ID]LiveStep `json:"steps"`
	// Broke is the first step that gave way so far, by the same rules the final
	// answer uses, once it is clear that the load did it. Before that it may as well
	// be a bug that happened to show up early.
	Broke *LiveBreak `json:"broke,omitempty"`
	// Asking is the step the replays are about, and Tries how often it has been
	// tried alone since the crowd left.
	Asking domain.ID `json:"asking,omitempty"`
	Tries  int       `json:"tries,omitempty"`
	// Accounts is how many test accounts there are to look after when the traffic is over,
	// and Deleted how many of them are gone.
	Accounts int `json:"accounts,omitempty"`
	Deleted  int `json:"deleted,omitempty"`
}

// LiveBreak is where and when the journey gave way.
type LiveBreak struct {
	Step domain.ID    `json:"step"`
	At   verdict.Load `json:"at"`
}

// LiveStep is one step right now.
type LiveStep struct {
	Calls  int `json:"calls"`
	Failed int `json:"failed"`
	// Now describes the last few seconds: requests per second, the share that
	// failed, and how long the typical and the slow ones took.
	Now LiveNow `json:"now"`
	// State, Symptom, Cause and Levels are what the analysis makes of the step so
	// far.
	State   verdict.State   `json:"state,omitempty"`
	Symptom verdict.Symptom `json:"symptom,omitempty"`
	Cause   verdict.Cause   `json:"cause,omitempty"`
	Levels  []verdict.Level `json:"levels,omitempty"`
}

// LiveNow is the recent behavior of a step.
type LiveNow struct {
	RPS       float64 `json:"rps"`
	FailShare float64 `json:"failShare"`
	P50       float64 `json:"p50"`
	P95       float64 `json:"p95"`
}

// liveSeconds is how far back "right now" reaches.
const liveSeconds = 3

// liveSamples bounds the latencies kept per step. More than this arriving within
// liveSeconds only sharpens a number nobody reads to that precision.
const liveSamples = 128

// liveView collects the requests of a run as they finish. It is on the path of
// every request, so it only counts; everything else happens in snapshot.
type liveView struct {
	mu       sync.Mutex
	now      func() time.Time
	phase    string
	began    time.Time
	planned  time.Duration
	steps    map[domain.ID]*liveStep
	broke    *LiveBreak
	levels   []verdict.Load
	judgment map[domain.ID]verdict.Step
	asking   domain.ID
	tries    int
	busiest  float64
	perVisit float64 // requests per visit
	visitSec float64
	accounts int
	visitors atomic.Int64
	deleted  atomic.Int64
}

type liveStep struct {
	calls, failed int
	recent        [liveSamples]liveSample
	n             int // samples ever written; recent is a ring
}

type liveSample struct {
	at     time.Time
	ms     float64
	more   int
	failed bool
}

func newLiveView(now func() time.Time) *liveView {
	return &liveView{now: now, steps: make(map[domain.ID]*liveStep)}
}

// describe tells the view how to turn a request rate into words.
func (v *liveView) describe(p domain.Probe, perVisit float64) {
	v.mu.Lock()
	v.busiest, v.visitSec, v.perVisit = p.BusiestRPS, p.VisitSeconds, perVisit
	v.mu.Unlock()
}

// enter starts a phase. The counters restart when other visitors come: "12 of 40
// failed" must never mix the crowd with a lone visitor.
func (v *liveView) enter(phase string, planned time.Duration) {
	v.mu.Lock()
	v.phase, v.planned, v.began = phase, planned, v.now()
	switch phase {
	case phaseHold, phaseRecover, phaseCleanup, phaseDone:
	default:
		v.steps = make(map[domain.ID]*liveStep)
	}
	v.mu.Unlock()
}

// tidyUp starts the last phase, which deletes so many accounts.
func (v *liveView) tidyUp(accounts int) {
	v.enter(phaseCleanup, 0)
	v.mu.Lock()
	v.accounts = accounts
	v.mu.Unlock()
}

// sending reports whether visitors may still be on their way. When they are gone, there is
// nothing left to stop.
func (v *liveView) sending() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.phase != phaseCleanup && v.phase != phaseDone
}

// extend gives the present phase more time than was planned for it.
func (v *liveView) extend(by time.Duration) {
	v.mu.Lock()
	v.planned += by
	v.mu.Unlock()
}

// saw takes one finished request.
func (v *liveView) saw(e load.StepEvent) {
	if e.Terminal {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	st := v.steps[domain.ID(e.To)]
	if st == nil {
		st = &liveStep{}
		v.steps[domain.ID(e.To)] = st
	}
	st.calls++
	if !e.OK {
		st.failed++
	}
	st.recent[st.n%liveSamples] = liveSample{at: v.now(), ms: e.LatencyMs, more: e.More, failed: !e.OK}
	st.n++
}

// judged stores what the analysis makes of the run so far.
func (v *liveView) judged(a verdict.Analysis) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.levels = a.Levels
	v.judgment = make(map[domain.ID]verdict.Step, len(a.Steps))
	for _, s := range a.Steps {
		v.judgment[s.ID] = s
		// What was announced stays, even if a few good answers in a row leave it unproven
		// for a moment. A headline that comes and goes helps nobody. It is taken back once
		// the load is as high as it gets and the step has coped with it all the same.
		switch {
		case s.ID == a.Step && s.BrokeAt != nil && s.Cause != verdict.CauseUnclear:
			v.broke = &LiveBreak{Step: s.ID, At: *s.BrokeAt}
		case v.broke != nil && v.broke.Step == s.ID && s.Stumbled() && v.phase != string(verdict.Crowd):
			v.broke = nil
		}
	}
}

// asks says which step the replays are about.
func (v *liveView) asks(step domain.ID, tries int) {
	v.mu.Lock()
	v.asking, v.tries = step, tries
	v.mu.Unlock()
}

// lately sums the last few seconds over all steps.
func (v *liveView) lately() (calls, failed int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	edge := v.now().Add(-liveSeconds * time.Second)
	for _, st := range v.steps {
		for i := 0; i < min(st.n, liveSamples); i++ {
			if s := st.recent[i]; s.at.After(edge) {
				calls++
				if s.failed {
					failed++
				}
			}
		}
	}
	return calls, failed
}

func (v *liveView) snapshot() Live {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	out := Live{
		Phase: v.phase, Planned: v.planned.Seconds(), Steps: make(map[domain.ID]LiveStep, len(v.steps)),
		Levels: v.levels, Broke: v.broke, Asking: v.asking, Tries: v.tries,
		Accounts: v.accounts, Deleted: int(v.deleted.Load()),
	}
	if !v.began.IsZero() {
		out.Elapsed = now.Sub(v.began).Seconds()
	}
	// Early in a phase the window is shorter than liveSeconds.
	width := min(max(out.Elapsed, 1), liveSeconds)
	edge := now.Add(-time.Duration(width * float64(time.Second)))
	steps := 0.0 // per second, without the redirects
	for id, st := range v.steps {
		so := v.judgment[id]
		ls := LiveStep{
			Calls: st.calls, Failed: st.failed,
			State: so.State, Symptom: so.Symptom, Cause: so.Cause, Levels: so.Levels,
		}
		var ms []float64
		failed, more, oldest := 0, 0, now
		for i := 0; i < min(st.n, liveSamples); i++ {
			s := st.recent[i]
			if s.at.Before(edge) {
				continue
			}
			ms = append(ms, s.ms)
			more += s.more
			if s.failed {
				failed++
			}
			if s.at.Before(oldest) {
				oldest = s.at
			}
		}
		if n := len(ms); n > 0 {
			span := width
			if n == liveSamples {
				// The ring holds less than the window: measure over what it holds.
				span = max(now.Sub(oldest).Seconds(), 0.05)
			}
			sort.Float64s(ms)
			ls.Now = LiveNow{
				RPS: float64(n) / span, FailShare: float64(failed) / float64(n),
				P50: ms[(n-1)/2], P95: ms[(n*95+99)/100-1],
			}
			steps += ls.Now.RPS
			out.Load.RPS += float64(n+more) / span // the target gets the redirects as well
		}
		out.Steps[id] = ls
	}
	out.Load.Visitors = float64(v.visitors.Load())
	out.Load.Second = out.Elapsed
	if v.busiest > 0 {
		out.Load.Multiple = steps / v.busiest
	}
	if v.perVisit > 0 {
		out.Load.People = steps / v.perVisit * v.visitSec
	}
	return out
}
