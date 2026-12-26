package verdict

import (
	"cmp"
	"math"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// Phase says under which condition a request was sent. The three phases are the
// A/B/A comparison the package is built on; see the package comment.
type Phase string

const (
	// Alone is one visitor at a time, before any load.
	Alone Phase = "alone"
	// Crowd is the climbing load.
	Crowd Phase = "crowd"
	// Replay is one visitor at a time again, after the load is gone, walking the
	// journeys that failed.
	Replay Phase = "replay"
)

// Request is one finished request, reduced to what the analysis needs.
type Request struct {
	Step      domain.ID
	Phase     Phase
	End       time.Time
	LatencyMs float64
	Status    int
	Class     string // "" for an HTTP answer, else one of the classes in obs
	Failed    bool
	NotSent   bool // it never left this machine
	Session   string
	// Visitor numbers the visitors of the crowd from 1. Walking a visit again keeps
	// the number: the same person comes back and sends the same things. 0 = nobody who was in
	// the crowd, or unknown.
	Visitor int64
	// Login is which of the logins the visitor came with, counted from 1. 0 = unknown.
	Login  int
	URL    string // method-less request path, e.g. /items/57
	Sent   uint64 // the same number for the same address and body. 0 = unknown
	Answer string // what the server wrote when it refused
	More   int    // how many redirects it took, each of which is a request to the server

	first bool // the very first one to its step, see stepWork.slow
}

// Refused reports whether the server said no, which it only can if it is up.
func (r Request) Refused() bool { return refuses(r.Status) || r.Class == obs.LoginClass }

// unknown reports whether it is left out because nobody knows what the answer would have been,
// see withoutStalls. The server may have done what it was asked for.
func (r Request) unknown() bool { return r.NotSent && r.Class == obs.TimeoutClass }

func (r Request) start() time.Time {
	return r.End.Add(-time.Duration(r.LatencyMs * float64(time.Millisecond)))
}

// StepInfo names one step of the journey. Steps are given in journey order,
// which breaks ties when two steps give way in the same moment.
type StepInfo struct {
	ID     domain.ID
	Label  string // what a person calls it, e.g. "POST /checkout"
	SignIn bool   // it is how visitors get in, before the journey begins
	Login  bool   // people sign in with it, on their way through the journey
	Writes bool   // it changes something, rather than ask for it
	Empty  bool   // it writes something, but has no body to send
	Same   bool   // every visitor sends the very same body
	Fresh  bool   // its body holds something new each time, such as a value from an earlier answer
	// PerVisit is how often an average visit comes to the step, 0 when unknown.
	PerVisit float64
}

// Problem says why a target gave no answer at all.
type Problem string

const (
	ProblemInvalid  Problem = "invalid"   // not an address like http://localhost:3000
	ProblemRefused  Problem = "refused"   // nothing listens there
	ProblemNotFound Problem = "not-found" // the name does not exist
	ProblemTimeout  Problem = "timeout"
	ProblemTLS      Problem = "tls"   // its certificate is not trusted, or it is not HTTPS at all
	ProblemOther    Problem = "other" // it doesn't answer in HTTP
)

// Input is everything Analyze looks at.
type Input struct {
	Target string // base URL, for the wording only
	// Problem is what a last look at a target that never answered found out.
	Problem  Problem
	Steps    []StepInfo
	Requests []Request
	// BusiestRPS is the request rate in the busiest minute of the log the journey
	// was learned from. When known, every load level is also given as a multiple
	// of it, because "3x your busiest minute" is a question people actually have.
	// A log too quiet for that (see minBusiest) is treated as unknown.
	BusiestRPS float64
	// VisitSeconds is how long a visit lasted on average in that log. The run
	// plays visits faster than people browse, so its own count of open visits
	// means nothing to anybody; with this, a request rate can be turned into how
	// many real people would cause it (Little's law).
	VisitSeconds float64
	// CrowdSent is false when the run stopped after the alone phase, so a step
	// that always fails is reported as blocking instead of as broken.
	CrowdSent bool
	// CrowdSeconds is how long the load was meant to climb. While a run is going on
	// it tells how much of the climb is still ahead; 0 takes what was sent as all.
	CrowdSeconds float64
	// AskedRPS is the load it was meant to climb to, 0 when nobody said.
	AskedRPS float64
	// RecoveredIn is how many seconds after the crowd left a lone visitor got
	// through again; 0 when it was at once or was not measured.
	RecoveredIn float64
	// NeverBack is set when no lone visitor got through any more after the crowd.
	NeverBack bool
	// StoppedEarly is set when the crowd was called off because the target was
	// down.
	StoppedEarly bool
	// MostRPS and MostAtOnce are the limits of the run itself: how many requests it
	// sends per second, and how many visitors it has on their way at the same time. A
	// run that reached one of them says nothing about what the target copes with
	// beyond. 0 means there is no limit.
	MostRPS, MostAtOnce int
	// ByMachine is set when MostRPS is what the machines can send, and doesn't follow from
	// the load that was asked for.
	ByMachine bool
	// TurnedAway is how many visits were not sent because MostAtOnce were open already.
	TurnedAway int
	// CutShort is set when the user ended the run before the load had climbed to
	// where it was meant to go.
	CutShort bool
	// Stalls are the times this computer itself stood still, see Analyze.
	Stalls []Stall
	// Alike is set when every step the lone visitor tried was answered with the very same
	// page.
	Alike bool
	// SignedIn is set when the visitors come with a login.
	SignedIn bool
	// Logins is how many logins the visitors share; 0 when each has one of their own.
	Logins int
	// Expected is about how many visitors a whole run sends, 0 when nobody knows.
	Expected int
	Rules    Rules
	// untimed is set when nothing that was timed counts, see withoutStalls.
	untimed bool
	// asking is set while there are lone visitors still to come, see Questions.
	asking bool
}

// Outcome is the answer for the run as a whole.
type Outcome string

const (
	// OutcomeBroke: at least one step stopped working as the load rose.
	OutcomeBroke Outcome = "broke"
	// OutcomeBug: nothing gave way to load, but a step keeps failing. Its cause says
	// whether that is a bug for sure.
	OutcomeBug Outcome = "bug"
	// OutcomeHeld: the journey survived everything that was sent.
	OutcomeHeld Outcome = "held"
	// OutcomeBlocked: a step fails every time for a single visitor, so no load was
	// sent. Fix that first.
	OutcomeBlocked Outcome = "blocked"
	// OutcomeUnreachable: the target never answered.
	OutcomeUnreachable Outcome = "unreachable"
	// OutcomeThin: too little traffic was sent to say anything, or to say anything about
	// a step that is part of the journey.
	OutcomeThin Outcome = "thin"
	// OutcomeStopped: the user ended the run on its way up, and nothing had given way
	// until then. That is not the same as having held.
	OutcomeStopped Outcome = "stopped"
	// OutcomeUnsure: something gave way, but only as long as the times are counted in
	// which this computer stood still. It may have been the target or us.
	OutcomeUnsure Outcome = "unsure"
)

// Cause is the answer to "load or bug?" for one step.
type Cause string

const (
	// CauseLoad: works alone before and after, breaks in the crowd.
	CauseLoad Cause = "load"
	// CauseBug: fails alone at a rate the crowd does not make worse.
	CauseBug Cause = "bug"
	// CauseBoth: fails alone, and clearly more often in the crowd.
	CauseBoth Cause = "both"
	// CauseLasting: worked alone before the crowd and still fails after it is
	// gone. Either it did not recover, or the run used something up (stock, a
	// one-time code).
	CauseLasting Cause = "lasting"
	// CauseUnclear: the traffic sent cannot tell load and bug apart yet.
	CauseUnclear Cause = "unclear"
)

// Fix is what has to be put right before it makes sense to send any load.
type Fix string

const (
	// FixLogin: the step is only there for people who are signed in, or the login that
	// the visitors have is not accepted.
	FixLogin Fix = "login"
	// FixAddress: this is not the server that the journey belongs to.
	FixAddress Fix = "address"
	// FixRequest: the server does not accept what the step sends or asks for.
	FixRequest Fix = "request"
	// FixLogins: everybody can do this only so many times, and the visitors share too few
	// logins for that.
	FixLogins Fix = "logins"
	// FixServer: the request is fine, the server fails.
	FixServer Fix = "server"
)

// State is how one step came out of the run.
type State string

const (
	StateOK      State = "ok"      // nothing to report
	StateFailing State = "failing" // some requests went bad, below the breaking share
	StateBroken  State = "broken"  // gave way and stayed that way
	StateBlocked State = "blocked" // failed every time for a single visitor
	StateThin    State = "thin"    // reached too rarely to judge
	StateUnseen  State = "unseen"  // no visitor got this far
)

// Symptom says how a step went bad.
type Symptom string

const (
	SymptomErrors Symptom = "errors"
	SymptomSlow   Symptom = "slow"
)

// Load is one level of load.
type Load struct {
	RPS float64 `json:"rps"`
	// Visitors is how many visits were open at once in the run itself.
	Visitors float64 `json:"visitors"`
	// People is how many real people would cause RPS at the pace seen in the log,
	// 0 when that pace is unknown.
	People float64 `json:"people,omitempty"`
	// Multiple is RPS over the busiest minute of the learned log, 0 when unknown.
	Multiple float64 `json:"multiple,omitempty"`
	// Second is when this level was reached, in seconds since the crowd started.
	Second float64 `json:"second"`
	// AtOnce is how many visitors came at the same moment, in a run that sends everybody
	// at once. Its load never rises: it is there from the first second and then falls, so
	// that number says more than RPS.
	AtOnce int `json:"atOnce,omitempty"`
}

// Sample summarizes the requests one step received under one condition.
type Sample struct {
	Calls    int         `json:"calls"`
	Failed   int         `json:"failed"`
	Slow     int         `json:"slow"` // answered, but slower than the step's limit
	P50      float64     `json:"p50"`
	P95      float64     `json:"p95"`
	Max      float64     `json:"max"`
	Statuses map[int]int `json:"statuses,omitempty"`
	// Timeouts and Incomplete are failures that have no error status: the answer
	// did not come in time, or it came without a value a later step needs.
	Timeouts   int `json:"timeouts,omitempty"`
	Incomplete int `json:"incomplete,omitempty"`
	// Login are the requests that were sent on to the login page.
	Login int `json:"login,omitempty"`

	fine int // the one status from 400 on that is no failure here, see stepWork.within
}

// Bad is every request a visitor would complain about: failed or slow.
func (s Sample) Bad() int { return s.Failed + s.Slow }

// Share is the bad fraction, 0 for an empty sample.
func (s Sample) Share() float64 {
	if s.Calls == 0 {
		return 0
	}
	return float64(s.Bad()) / float64(s.Calls)
}

// Step is the result for one step of the journey.
type Step struct {
	ID      domain.ID `json:"id"`
	Label   string    `json:"label"`
	State   State     `json:"state"`
	Symptom Symptom   `json:"symptom,omitempty"`
	Cause   Cause     `json:"cause,omitempty"`
	// BrokeAt is the load when the step gave way; nil unless State is broken.
	BrokeAt *Load `json:"brokeAt,omitempty"`
	// Passed is for how many seconds a broken step stayed that way before it coped with
	// the same load again, 0 when it never did.
	Passed float64 `json:"passed,omitempty"`
	// FromStart is set when a broken step went wrong from its first requests on, under a
	// load that never rose. It may do so with fewer visitors, too: nobody tried.
	FromStart bool `json:"fromStart,omitempty"`
	// Before, Crowd and After are the A/B/A samples. Worst is the part of the
	// crowd in which the step was broken, or the whole crowd when nothing broke.
	Before Sample `json:"before"`
	Crowd  Sample `json:"crowd"`
	Worst  Sample `json:"worst"`
	After  Sample `json:"after"`
	// Skipped is how many requests of the crowd were left out of the numbers here because
	// their visit had already met an error, see Input.judgeable. If nobody else came, it is
	// how many of the lone visitors were.
	Skipped int `json:"skipped,omitempty"`
	// SlowAfterMs is the latency from which a request of this step counts as slow,
	// derived from how fast it is alone. 0 means there was no baseline.
	SlowAfterMs float64 `json:"slowAfterMs,omitempty"`
	// Alone is how often a lone visitor tried the step, before the crowd and after it,
	// and how often it was the same trouble the crowd had.
	Alone Tries `json:"alone"`
	// TriesLeft is how many more clean replays would settle an unclear cause.
	TriesLeft int `json:"triesLeft,omitempty"`
	// OnlyURLs names the addresses that account for the failures when a few of them
	// always fail and the others don't, e.g. one broken product. BrokenURLs is how many
	// there are; three at most are named.
	OnlyURLs   []string `json:"onlyUrls,omitempty"`
	BrokenURLs int      `json:"brokenUrls,omitempty"`
	// Again is set when it depends on who comes or what they send: the visits that went
	// wrong in the crowd went wrong again when they were walked alone.
	Again *Again `json:"again,omitempty"`
	// Levels is parallel to Analysis.Levels. No calls means the step was not asked
	// at that load.
	Levels []Level `json:"levels,omitempty"`
	// Failures are the ways in which requests of this step went wrong, the most
	// common first.
	Failures []Failure `json:"failures,omitempty"`
	// Stalled is set when the step was slow only as long as the times are counted in
	// which this computer stood still. Its cause is unclear then.
	Stalled bool `json:"stalled,omitempty"`
	// SignIn is set for the requests with which every visitor signs in. They come before
	// the journey and are no part of its graph.
	SignIn bool `json:"signIn,omitempty"`
	// Fix is what the test has to send differently. It is set when the server turns the
	// step down whatever the load, which is no proof of a bug.
	Fix Fix `json:"fix,omitempty"`

	login, empty, writes, sameBody, fresh bool // see StepInfo
	// logins is how many the visitors share who change something here, and 0 when each of them
	// has one of their own.
	logins int
	// allowed is set when they are used up and nothing else is wrong with the step. apart is
	// what there is to say besides: about the rest of the requests then, or about those that
	// were refused for this when the rest is what matters. Addresses that always fail while the
	// step gives way to the load for others are such a thing, too. They have amid set. If they are
	// what the answer is about, others is the rest, unless there is nothing to say about that.
	// spoiled is set when the step only gives way because of those that the run has left broken.
	allowed allowance
	apart   *Step
	amid    bool
	others  *Step
	spoiled bool
	maybe   allowance // what may be the reason, but it isn't sure

	addresses  int      // how many different ones it was asked for
	once       int      // how many of them failed the only time
	collides   bool     // see Input.collides
	unprepared int      // see Input.judgeable
	expected   float64  // how many requests of the crowd there should have been
	stumble    *stumble // all the trouble it had, unless there is more to it
	// gaveWay is set when it clearly did better before it broke. A bug that is there for
	// everybody shows no such change.
	gaveWay bool
	// steady is set when it went wrong too often, but no more so under the highest load
	// than under the lowest.
	steady bool
	// newcomers is set when they are the only ones who meet the bug.
	newcomers bool
	again     Again // like Again, whether or not it proves anything
	otherURLs int   // what went wrong at other addresses than the ones that always fail
	// suspect is an address that may be to blame for the failures of the lone visitors.
	suspect string
	// afterSeconds is how long the step had stood a load that never rose.
	afterSeconds float64

	evidence Counts
	usual    float64 // how often visitors met the trouble, the replays left out
	besides  besides
}

// Tries counts requests, and how many of them went wrong.
type Tries struct {
	Calls int `json:"calls"`
	Bad   int `json:"bad"`
}

// Again counts visits that went wrong in the crowd and were walked once more, alone.
type Again struct {
	Visits int `json:"visits"`
	Bad    int `json:"bad"` // went wrong again
}

// Failure is one way in which a step went wrong, and one request that did, to look
// up in the server's own log.
type Failure struct {
	Count  int    `json:"count"`
	Status int    `json:"status,omitempty"`
	Class  string `json:"class,omitempty"` // why there was no usable answer, see obs
	Slow   bool   `json:"slow,omitempty"`  // it was answered, but too late
	// Answer is what the server wrote.
	Answer string `json:"answer,omitempty"`

	At        time.Time `json:"at"` // when it was sent
	LatencyMs float64   `json:"latencyMs"`
	URL       string    `json:"url,omitempty"`
	Session   string    `json:"session,omitempty"` // sent as X-Tmula-Session-ID
}

// overall adds up the counts of all three phases.
func (s Step) overall() Sample {
	return Sample{
		Calls:  s.Before.Calls + s.Crowd.Calls + s.After.Calls,
		Failed: s.Before.Failed + s.Crowd.Failed + s.After.Failed,
		Slow:   s.Before.Slow + s.Crowd.Slow + s.After.Slow,
	}
}

// Level is how a step did at one level of load, see Analysis.Levels.
type Level struct {
	Calls  int     `json:"calls"`
	Failed int     `json:"failed,omitempty"`
	Slow   int     `json:"slow,omitempty"`
	P95    float64 `json:"p95,omitempty"`
}

// Visits counts whole journeys instead of requests. Clean means every request
// of the visit was answered without an error. Visits this machine could not play
// to the end are not counted.
type Visits struct {
	Total int `json:"total"`
	Clean int `json:"clean"`
}

// Analysis is the full answer.
type Analysis struct {
	Outcome Outcome `json:"outcome"`
	// Step is the step the answer is about; empty for held/thin/unreachable.
	Step domain.ID `json:"step,omitempty"`
	// Fix is what to put right first, when Outcome is blocked or Step is refused.
	Fix Fix `json:"fix,omitempty"`
	// Peak is the highest load that was reached, and Asked the one that was asked for, in
	// requests/s. The first is a little different every time.
	Peak  Load    `json:"peak"`
	Asked float64 `json:"asked,omitempty"`
	// With are the steps that gave way together with Step, as far as this run can tell:
	// they got too few requests between its break and theirs to show that they were
	// still fine. Together is set when that is most of the journey, which points at
	// something the steps share.
	With     []domain.ID `json:"with,omitempty"`
	Together bool        `json:"together,omitempty"`
	// RecoveredIn: see Input.
	RecoveredIn  float64 `json:"recoveredIn,omitempty"`
	StoppedEarly bool    `json:"stoppedEarly,omitempty"` // see Input
	// Capped is set when asking for more load would change nothing, because as many visits
	// as a run keeps open were waiting for answers.
	Capped bool `json:"capped,omitempty"`
	// NotSent is how many requests this machine could not send. They count for
	// nothing: they say something about this machine only.
	NotSent int `json:"notSent,omitempty"`
	// Stood is set when this computer stood still for long enough to matter, unsure when
	// it hides whether anything gives way to the load.
	Stood  *Stood `json:"stood,omitempty"`
	unsure bool
	// uncompared is set when nobody knows how fast the target usually is, see writeUncompared.
	uncompared bool
	begun      int     // visits of the crowd, those included that this machine could not finish
	followed   float64 // the share of its requests that only followed a redirect
	Steps      []Step  `json:"steps"`
	// Levels cuts the climb into stretches of equal length. As the load climbs
	// steadily, each stands for one level of it. A level that was never reached has
	// no load.
	Levels []Load `json:"levels,omitempty"`
	Visits Visits `json:"visits"`
	// Text is the wording, per language, so every surface says the same thing.
	Text map[string]Text `json:"text"`
}

// StepByID finds a step's result, or nil.
func (a *Analysis) StepByID(id domain.ID) *Step {
	for i := range a.Steps {
		if a.Steps[i].ID == id {
			return &a.Steps[i]
		}
	}
	return nil
}

// Rules are the definitions behind the words "slow" and "broken". They are
// data so a user can tighten them, and every default has its reason next to it.
type Rules struct {
	// BrokenShare: a step is broken when at least this share of its requests is
	// bad. Below it the step is reported as failing now and then.
	BrokenShare float64
	// SlowFactor and SlowFloorMs: a request is slow when it takes SlowFactor times
	// the step's normal latency and at least SlowFloorMs longer. The factor keeps
	// the rule relative; the floor keeps a 4 ms step from being called slow at 13.
	SlowFactor  float64
	SlowFloorMs float64
	// GroupSize is how many consecutive requests are judged together. Judging by
	// count instead of by seconds gives rarely reached steps (checkout) the same
	// evidence as busy ones (the home page).
	GroupSize int
	// Alpha is the chance of a wrong call we accept for the run as a whole.
	Alpha float64
}

// DefaultRules returns the rules used when none are set.
func DefaultRules() Rules {
	return Rules{BrokenShare: 0.05, SlowFactor: 3, SlowFloorMs: 200, GroupSize: 20, Alpha: 0.05}
}

func (r Rules) withDefaults() Rules {
	d := DefaultRules()
	if r.BrokenShare <= 0 {
		r.BrokenShare = d.BrokenShare
	}
	if r.SlowFactor <= 1 {
		r.SlowFactor = d.SlowFactor
	}
	if r.SlowFloorMs <= 0 {
		r.SlowFloorMs = d.SlowFloorMs
	}
	if r.GroupSize <= 0 {
		r.GroupSize = d.GroupSize
	}
	if r.Alpha <= 0 || r.Alpha >= 1 {
		r.Alpha = d.Alpha
	}
	return r
}

const (
	// nuisanceRate is the bad share we expect from a healthy step even when we saw
	// none while it was alone: a garbage collection pause, a dropped packet.
	nuisanceRate = 0.02
	// maxGroups keeps a busy step from being cut into so many groups that each
	// break is announced off a sliver of the run.
	maxGroups = 12
	// minCalm is how many fast answers we want before trusting a latency baseline.
	minCalm = 5
	// thinCalls is the call count below which a clean step is "too rarely reached
	// to judge" instead of "ok": 20 clean calls still allow a 14% failure rate.
	thinCalls = 20
	// loadWindow is the width over which a load level is averaged.
	loadWindow = 3.0
	// oneMoment is how many seconds count as the same moment: requests that go bad this
	// close to each other were caught by one hiccup, however many they are.
	oneMoment = 2.0
)

// Analyze answers the run. It never fails: an empty input is reported as thin.
//
// A computer that stands still now and then makes every target look slow. In
// measurements on a busy one, a healthy server was said to have broken in 15 of 24
// runs. So when ours stood still, the run is judged twice: as it was measured, and with
// that time taken off. What is wrong both times is the target's doing. What is wrong
// only as measured may be ours, and the answer says so instead of blaming anybody.
func Analyze(in Input) Analysis {
	out := judgeOnce(in)
	if own := stood(in.Stalls); own.Times > 0 && own.Seconds >= min(noticeableStall, untimedShare*in.seconds()) {
		measured := out
		out = judgeOnce(in.withoutStalls())
		out.Stood = &own
		for i := range out.Steps {
			out.Steps[i] = maybeOurs(measured.Steps[i], out.Steps[i])
		}
		// A bug needs no load, so it is one either way.
		out.unsure = measured.Outcome == OutcomeBroke && out.Outcome != OutcomeBroke
	}
	if out.unsure && out.Outcome != OutcomeBug {
		out.Outcome, out.Step = OutcomeUnsure, ""
	}
	out.Text = map[string]Text{LangEnglish: writeText(LangEnglish, in, out), LangKorean: writeText(LangKorean, in, out)}
	return out
}

// judgeOnce takes every number for what it is.
func judgeOnce(in Input) Analysis {
	all := judgeAll(in)
	curve, work, steps := all.curve, all.work, all.steps
	out := Analysis{
		Peak: curve.peak, Asked: in.AskedRPS, Visits: countVisits(in.Requests), begun: curve.visits, followed: curve.followed,
		RecoveredIn: in.RecoveredIn, StoppedEarly: in.StoppedEarly, Steps: steps,
	}
	out.Capped = in.piledUp(out.Visits.Total)
	climb := in.CrowdSeconds
	if climb <= 0 {
		climb = curve.arrived
	}
	out.Levels = curve.levels(climb)
	for i, w := range all.shown {
		if steps[i].Levels = w.levels(curve, climb); steps[i].others != nil {
			steps[i].others.Levels = work[i].levels(curve, climb)
		}
	}
	for _, r := range in.Requests {
		if r.Class == obs.NotSentClass {
			out.NotSent++
		}
	}
	for i := range steps {
		for _, s := range []*Step{&steps[i], steps[i].others} {
			if s != nil && s.Cause == CauseLoad && in.collides(*s, out.Peak) {
				s.Cause, s.collides = CauseUnclear, true
			}
		}
	}
	rules := in.Rules.withDefaults()
	out.Outcome, out.Step = decide(in, steps, curve)
	switch out.Outcome {
	case OutcomeBroke:
		out.With, out.Together = gaveWayWith(out.StepByID(out.Step), work, steps, curve, rules.Alpha)
	case OutcomeBlocked:
		out.Fix = in.whatToFix(*out.StepByID(out.Step))
	case OutcomeBug:
		out.Fix = out.StepByID(out.Step).Fix
	case OutcomeHeld:
		// Whoever comes all by themselves is a lone visitor, too.
		out.uncompared = curve.atOnce != 1 && !slices.ContainsFunc(work, func(w *stepWork) bool {
			return len(w.before) > 0 || w.climbs && curve.atOnce == 0
		})
	}
	return out
}

// judged is the load curve and the result of every step. work and steps are parallel to
// Input.Steps, and so is shown, which is what the numbers of a step are about.
type judged struct {
	curve       *loadCurve
	work, shown []*stepWork
	steps       []Step
	judge       func(*stepWork) Step // does it once more, with other requests
}

func judgeAll(in Input) judged {
	rules := in.Rules.withDefaults()
	curve := newLoadCurve(in)

	blocked := in.blocked()
	byStep, aside, unprepared := in.judgeable(blocked)
	shared := 0
	if in.sharing() {
		shared = in.Logins
	}
	work := make([]*stepWork, 0, len(in.Steps))
	tests := 0
	for _, info := range in.Steps {
		w := newStepWork(info, byStep[info.ID], curve, rules)
		if info.Writes {
			w.logins = shared
		}
		if in.untimed {
			w.limit = 0 // no answer is slow
		}
		w.blocked, w.aside = blocked[info.ID], aside[info.ID]
		var late []Request
		for _, r := range w.aside {
			switch {
			case r.unknown():
			case r.Phase == Crowd:
				w.skipped++
			default:
				if w.behind++; r.Phase == Replay {
					late = append(late, r)
				}
			}
		}
		if len(w.after) == 0 && slices.ContainsFunc(w.crowd, w.bad) && slices.ContainsFunc(late, Request.fine) {
			w.after = late
		}
		w.stopped, w.cut, w.asking, w.got = in.StoppedEarly, in.CutShort, in.asking, w.gotThrough()
		w.lost = in.NeverBack && len(w.after) == 0
		w.after = w.notAgain(w.after)
		w.used, w.usedUp = w.allowance(shared, rules.Alpha)
		tests += len(w.groups)
		work = append(work, w)
	}
	if in.onlyRefused(work) {
		for _, w := range work {
			w.lost = false
		}
	}
	judge := func(w *stepWork) Step { return w.judge(curve, rules, tests, in.CrowdSent) }
	steps, shown := make([]Step, 0, len(work)), slices.Clone(work)
	for i, w := range work {
		s := judge(w)
		if w.usedUp {
			w.rest = w.within(w.used, curve, rules, in.untimed)
			beyond, rest := w.beyond(w.used, s), judge(w.rest)
			if rest.State == StateBroken || rest.failsByItself() {
				s, work[i], shown[i] = rest, w.rest, w.rest
				s.apart = &beyond
			} else {
				s = beyond
				s.apart = &rest
			}
		} else {
			// If nobody knows what is wrong with the others, it says more that all of it did well at
			// first and no longer does, unless it has failed at any time.
			if rest, others, sure := w.others(s, rules, judge); rest != nil && (others.Cause != CauseUnclear || s.steady || s.Cause != CauseLasting) {
				s, work[i] = others, rest
				if s.apart != nil {
					s.apart.Fix = in.refused(*s.apart)
				}
				if s.State == StateBroken {
					shown[i] = rest
				}
				if !sure {
					rest.whole = w
				}
			}
			s.maybe = w.used
		}
		if clean := s.State == StateOK || s.State == StateFailing && s.Cause == CauseUnclear && s.stumble == nil; clean && w.sawLittle(curve) {
			s.State, s.Symptom, s.Cause = StateThin, "", ""
		}
		s.expected, s.unprepared = w.info.PerVisit*float64(curve.visits), unprepared[s.ID]
		s.Fix = in.refused(s)
		steps = append(steps, s)
	}
	return judged{curve, work, shown, steps, judge}
}

func (in Input) visitors() int {
	visitors := make(map[string]bool)
	for _, r := range in.Requests {
		// Whoever comes again in the replay has the login of the first time.
		if r.Phase != Replay && r.Session != "" && (!r.NotSent || r.unknown()) {
			visitors[r.Session] = true
		}
	}
	return len(visitors)
}

// blocked lists the steps that failed every single time for a lone visitor before
// the crowd: no load is needed to see that.
func (in Input) blocked() map[domain.ID]bool {
	type tally struct{ failed, calls int }
	alone := make(map[domain.ID]tally)
	for _, r := range in.Requests {
		if r.Phase == Alone && !r.NotSent {
			t := alone[r.Step]
			t.calls++
			if r.Failed {
				t.failed++
			}
			alone[r.Step] = t
		}
	}
	out := make(map[domain.ID]bool)
	for id, t := range alone {
		out[id] = t.calls >= 2 && t.failed == t.calls
	}
	return out
}

// judgeable groups the requests that say something about their own step, and
// counts those of the crowd that do not. Once a visit has met an error, what
// follows is a consequence: a checkout after a failed "add to cart" fails because
// the cart is empty, and calling checkout broken would send people to the wrong
// place. The successes after an error are left out as well, or a step would look
// better the more its neighbour fails.
//
// A blocked step is not an error in this sense. It fails for everybody, so
// nothing behind it could ever be judged.
//
// aside are the ones that are left out, for this or because nobody knows their answer. The
// server has met them all the same. What was in the way of the lone visitors after the crowd may
// be there to stay: a coupon that is used up turns everybody away. Then they are all that is
// left to tell how the steps behind it do. But only if somebody found the step in order. If it
// fails for all of them, that may be a consequence.
//
// unprepared counts the requests that were never sent although all had gone well before:
// they need a value that no step on the way had given.
func (in Input) judgeable(blocked map[domain.ID]bool) (byStep, aside map[domain.ID][]Request, unprepared map[domain.ID]int) {
	spoiled := make(map[string]time.Time) // session -> when its first error came back
	for _, r := range in.Requests {
		if r.Session == "" || !(r.NotSent || (r.Failed && !blocked[r.Step])) {
			continue
		}
		if at, ok := spoiled[r.Session]; !ok || r.End.Before(at) {
			spoiled[r.Session] = r.End
		}
	}
	byStep, aside, unprepared = make(map[domain.ID][]Request), make(map[domain.ID][]Request), make(map[domain.ID]int)
	for _, r := range in.Requests {
		if r.Class == obs.UnpreparedClass && r.End.Equal(spoiled[r.Session]) {
			unprepared[r.Step]++
		}
		if r.Step == "" || r.NotSent && !r.unknown() {
			continue
		}
		// The first error itself ends when it is recorded, so it starts before.
		at, ok := spoiled[r.Session]
		if r.unknown() || ok && r.End.After(at) && !r.start().Before(at) && !blocked[r.Step] {
			aside[r.Step] = append(aside[r.Step], r)
		} else {
			byStep[r.Step] = append(byStep[r.Step], r)
		}
	}
	return byStep, aside, unprepared
}

func (r Request) fine() bool { return !r.Failed }

// gotThrough lists who got through the step in the crowd, be it behind an error. It is false for
// those of whom nobody knows.
func (w *stepWork) gotThrough() map[int64]bool {
	got := make(map[int64]bool)
	for _, r := range slices.Concat(w.crowd, w.aside) {
		if maybe := r.unknown(); r.Phase == Crowd && r.Visitor != 0 && (maybe || !r.Failed) {
			got[r.Visitor] = got[r.Visitor] || !maybe
		}
	}
	return got
}

// notAgain leaves out those who got through in the crowd, or may have, and were turned away for
// coming again. Nobody books the same table twice, so that is no trouble of the step. It was
// called one that is there since the load has gone. But if anybody gets through a second time,
// there is no such rule, and it says as much as every other refusal.
func (w *stepWork) notAgain(after []Request) []Request {
	if slices.ContainsFunc(after, func(r Request) bool { return w.got[r.Visitor] && r.fine() }) {
		return after
	}
	return slices.DeleteFunc(slices.Clone(after), func(r Request) bool {
		_, been := w.got[r.Visitor]
		return been && r.Refused()
	})
}

// onlyRefused reports whether all that went wrong for the lone visitors after the crowd is
// that the server turned them away. So it is up, and what keeps them from the later steps is
// not that it hasn't recovered. If nobody gets anything any more it is shut, by a firewall for
// example, unless that is only because the logins are used up.
func (in Input) onlyRefused(work []*stepWork) bool {
	refused, served := false, slices.ContainsFunc(work, func(w *stepWork) bool {
		return w.usedUp && slices.ContainsFunc(w.after, func(r Request) bool { return r.Status == w.used.status })
	})
	for _, r := range in.Requests {
		switch {
		case r.Phase != Replay || r.NotSent:
		case !r.Failed:
			served = true
		case !r.Refused():
			return false
		default:
			refused = true
		}
	}
	return refused && served
}

// firstBlocked is the step where a lone visitor got stuck first. The steps behind it may
// fail only because of it, as everything does behind a login that is refused.
func (in Input) firstBlocked(steps []Step) (first domain.ID) {
	stuck := make(map[domain.ID]bool)
	for _, s := range steps {
		stuck[s.ID] = s.State == StateBlocked
	}
	var at time.Time
	for _, r := range in.Requests {
		if stuck[r.Step] && r.Failed && !r.NotSent && (first == "" || r.End.Before(at)) {
			first, at = r.Step, r.End
		}
	}
	return first
}

// nowhere reports whether nothing the lone visitor asked for exists on this server. One
// missing page is a wrong path. When all of them are missing it is the wrong server.
func (in Input) nowhere() bool {
	steps := make(map[domain.ID]bool)
	for _, r := range in.Requests {
		if r.Phase != Alone || r.NotSent {
			continue
		}
		if r.Status != http.StatusNotFound {
			return false
		}
		steps[r.Step] = true
	}
	return len(steps) >= 2
}

// nearLimit is the share of the run's own limit from which the load counts as held back
// by it, and manyAway the share of visits that have to stay out for that.
const (
	nearLimit = 0.95
	manyAway  = 0.05
)

// piledUp reports whether the load could not rise because so many visits were open.
func (in Input) piledUp(sent int) bool {
	return float64(in.TurnedAway) >= manyAway*float64(sent+in.TurnedAway) && in.TurnedAway > 0
}

// decide picks the one thing the run should be remembered for.
func decide(in Input, steps []Step, curve *loadCurve) (Outcome, domain.ID) {
	if neverAnswered(in.Requests) {
		return OutcomeUnreachable, ""
	}
	if !in.CrowdSent {
		if id := in.firstBlocked(steps); id != "" {
			return OutcomeBlocked, id
		}
		if i := slices.IndexFunc(steps, func(s Step) bool { return s.Before.Calls > 0 }); in.Alike && i >= 0 {
			return OutcomeBlocked, steps[i].ID
		}
	}

	// The first step that gave way to load. A plain bug fails from the start, so
	// it never competes for "first": it is a separate finding.
	var first *Step
	for i := range steps {
		s := &steps[i]
		if s.State != StateBroken || s.Cause == CauseBug || s.BrokeAt == nil {
			continue
		}
		if first == nil || s.BrokeAt.Second < first.BrokeAt.Second {
			first = s
		}
	}
	if first != nil {
		return OutcomeBroke, first.ID
	}

	// No break. The worst step that keeps failing is the next best answer, one with a bug
	// first: that is something to act on. What is refused may be the test's own fault.
	var worst *Step
	rank := func(s *Step) int {
		switch {
		case s.Fix != "":
			return 1
		case s.isBug():
			return 2
		}
		return 0
	}
	calls, most := 0, 0
	for i := range steps {
		s := &steps[i]
		calls, most = calls+s.Crowd.Calls+s.Before.Calls, max(most, s.Crowd.Calls)
		if !s.failsByItself() {
			continue
		}
		if worst == nil || rank(s) > rank(worst) || rank(s) == rank(worst) && s.Worst.Share() > worst.Worst.Share() {
			worst = s
		}
	}
	if worst != nil {
		return OutcomeBug, worst.ID
	}
	if in.CutShort {
		return OutcomeStopped, ""
	}
	// Three visitors at once are few, but they may be all that was asked for. A load that
	// climbs has to have brought enough people to one step at least.
	if calls < 2*thinCalls || most < thinCalls && curve.atOnce == 0 || len(hardlySeen(steps)) > 0 {
		return OutcomeThin, ""
	}
	return OutcomeHeld, ""
}

// hardlySeen lists the steps that a good number of visitors should have come to by the
// end of the run, while hardly anybody did. It was over too soon to say that they hold.
func hardlySeen(steps []Step) []Step {
	var out []Step
	for _, s := range steps {
		if s.Crowd.Calls < thinCalls && s.expected >= 2*thinCalls {
			out = append(out, s)
		}
	}
	return out
}

// gaveWayWith lists the steps that gave way together with the first one, as far as this
// run can tell. That another one came second is a claim that needs proof as well: it
// must have got enough requests after the first break, and answered them, that it
// cannot have been broken by then. Without that proof "first" is only who happened to
// be asked first. most is set when it is most of the journey.
func gaveWayWith(first *Step, work []*stepWork, steps []Step, curve *loadCurve, alpha float64) (with []domain.ID, most bool) {
	seen := 0
	for i, s := range steps {
		if s.Crowd.Calls >= thinCalls || s.State == StateBroken {
			seen++
		}
		if s.ID == first.ID || s.State != StateBroken || s.Cause == CauseBug || s.BrokeAt == nil {
			continue
		}
		bad, n := 0, 0
		for _, r := range work[i].crowd {
			if at := r.start().Sub(curve.t0).Seconds(); at >= first.BrokeAt.Second && at < s.BrokeAt.Second {
				n++
				if work[i].bad(r) {
					bad++
				}
			}
		}
		if hadItBeenBroken := 1 - binomTail(bad+1, n, s.Worst.Share()); hadItBeenBroken > alpha {
			with = append(with, s.ID)
		}
	}
	return with, len(with) >= 2 && (len(with)+1)*2 > seen
}

// neverAnswered reports whether requests were sent and not one got an HTTP answer.
func neverAnswered(reqs []Request) bool {
	return slices.ContainsFunc(reqs, func(r Request) bool { return !r.NotSent }) &&
		!slices.ContainsFunc(reqs, func(r Request) bool { return r.Status > 0 })
}

// Settled reports whether a step has given way so clearly, and for so long, that more of
// the load tells nothing new. A bug that visitors meet from the start is no reason to stop:
// it says nothing about what the server can take. second is for how long the crowd has
// been there.
func (a *Analysis) Settled(second float64) bool {
	return slices.ContainsFunc(a.Steps, func(s Step) bool {
		return s.State == StateBroken && s.gaveWay && s.Passed == 0 && s.BrokeAt != nil && second-s.BrokeAt.Second >= enduring
	})
}

// Undecided reports whether a step is in trouble right now, and it takes more of the same
// load to see whether that passes.
func (a *Analysis) Undecided() bool {
	return slices.ContainsFunc(a.Steps, func(s Step) bool { return s.stumble != nil && s.stumble.before > 0 })
}

func countVisits(reqs []Request) Visits {
	bad := make(map[string]bool)
	for _, r := range reqs {
		if r.Phase == Crowd && r.Session != "" {
			bad[r.Session] = bad[r.Session] || r.Failed
		}
	}
	for _, r := range reqs {
		if r.NotSent {
			delete(bad, r.Session)
		}
	}
	v := Visits{Total: len(bad)}
	for _, b := range bad {
		if !b {
			v.Clean++
		}
	}
	return v
}

// --- one step ---

type stepWork struct {
	info   StepInfo
	before []Request
	crowd  []Request // by start time
	after  []Request
	limit  float64 // slow threshold in ms; 0 = no baseline
	groups []group
	climbs bool // the load rose while the step was in use
	// trouble is what the step had in the crowd, hit are the visitors who met it, early those
	// who did before the step got worse, and been are all who had come to the step by the end of
	// the crowd.
	trouble          trouble
	hit, early, been map[int64]bool
	called           map[int64]bool // who comes again in any case: the first of them, if that was when it got worse, and see unlike
	turn             int            // the request of the crowd from which on it did worse, 0 when it didn't
	badAt            map[string]int // how often each address met the trouble; nil when they aren't known

	blocked bool
	aside   []Request // the ones that say nothing about the step itself, see Input.judgeable
	skipped int       // how many of them are of the crowd and behind an error, see Step.Skipped
	behind  int       // and how many of the lone visitors
	// lost is set when no lone visitor got this far any more once the crowd had gone.
	lost         bool
	stopped, cut bool           // see Input.StoppedEarly and Input.CutShort
	asking       bool           // see Input.asking
	logins       int            // see Step.logins
	got          map[int64]bool // see gotThrough
	used         allowance      // what the logins may have used up, and usedUp if that is sure
	usedUp       bool
	// allowed is the allowance whose refusals count as good answers here, and rest is the same
	// work seen like that, if there is one.
	allowed allowance
	rest    *stepWork
	known   map[string]bool // see addresses
	// left are the addresses that were left out here, see others. whole is the work with them, as
	// long as that isn't sure.
	left  held
	whole *stepWork
}

// sawLittle reports whether nobody knows how the step does while it is busy. What comes
// behind an error is left out, see Input.judgeable. When a coupon runs out early, that is
// nearly everything from then on, and a few good answers from the calm start remain.
func (w *stepWork) sawLittle(curve *loadCurve) bool {
	if w.skipped <= len(w.crowd) {
		return false
	}
	busy := 0
	for _, r := range w.crowd {
		if curve.at(r.start()).RPS >= curve.peak.RPS/2 {
			busy++
		}
	}
	return busy < thinCalls
}

// down reports whether the step was in trouble to the very end or beyond.
func (w *stepWork) down() bool { return w.stopped || w.lost || w.sample(w.after).Share() > 0.5 }

// group is a run of consecutive requests of one step, judged together.
type group struct{ from, to int } // crowd[from:to]

func newStepWork(info StepInfo, reqs []Request, curve *loadCurve, rules Rules) *stepWork {
	w := &stepWork{info: info}
	for _, r := range reqs {
		switch r.Phase {
		case Alone:
			w.before = append(w.before, r)
		case Replay:
			w.after = append(w.after, r)
		default:
			w.crowd = append(w.crowd, r)
		}
	}
	sort.SliceStable(w.crowd, func(i, j int) bool { return w.crowd[i].start().Before(w.crowd[j].start()) })
	if len(w.before) > 0 {
		w.before[0].first = true
	}
	w.limit = slowLimit(w.before, w.crowd, curve, rules)
	w.groups = w.grouped(rules)
	// Only a climb says something about load: under a constant one, a step that
	// cannot take it fails from the start as well.
	if len(w.crowd) > 0 {
		// The first seconds alone would mislead: every run begins with first steps only.
		width := math.Max(loadWindow, curve.arrived/10)
		early := curve.average(w.crowd[0].start().Sub(curve.t0).Seconds()+width/2, width)
		w.climbs = early.RPS*2 <= curve.peak.RPS
	}
	return w
}

func (w *stepWork) grouped(rules Rules) (groups []group) {
	size := w.groupSize(rules)
	for from := 0; from < len(w.crowd); from += size {
		to := from + size
		// A short tail joins the last full group instead of being judged alone.
		if len(w.crowd)-to < size {
			to = len(w.crowd)
		}
		groups = append(groups, group{from, to})
		if to == len(w.crowd) {
			break
		}
	}
	return groups
}

func (w *stepWork) groupSize(rules Rules) int {
	return max(rules.GroupSize, int(math.Ceil(float64(len(w.crowd))/maxGroups)))
}

// slowLimit derives the step's own definition of slow from how fast it answers
// when nothing else is going on. The median is used, not a high percentile:
// the first request of a run pays for connection setup and cold caches, and in
// a small sample the 95th percentile is exactly that request.
func slowLimit(before, crowd []Request, curve *loadCurve, rules Rules) float64 {
	calm := make([]float64, 0, len(before))
	for _, r := range before {
		if !r.Failed {
			calm = append(calm, r.LatencyMs)
		}
	}
	if len(calm) < minCalm {
		// No solo walk reached this step often enough; fall back to the quietest
		// quarter of the crowd phase.
		edge := curve.t0.Add(curve.t1.Sub(curve.t0) / 4)
		for _, r := range crowd {
			if !r.Failed && r.start().Before(edge) {
				calm = append(calm, r.LatencyMs)
			}
		}
	}
	if len(calm) < minCalm {
		return 0
	}
	base := quantile(calm, 0.5)
	return math.Max(base*rules.SlowFactor, base+rules.SlowFloorMs)
}

// slow reports whether r was answered, but too late. The very first request to a step
// is let off: it pays for connections, caches and compilers that are still cold, which
// nobody after it has to do.
func (w *stepWork) slow(r Request) bool {
	return !r.Failed && !r.first && w.limit > 0 && r.LatencyMs > w.limit
}

func (w *stepWork) bad(r Request) bool { return r.Failed || w.slow(r) }

func (w *stepWork) sample(reqs []Request) Sample {
	s := Sample{Calls: len(reqs), fine: w.allowed.status}
	if len(reqs) == 0 {
		return s
	}
	lat := make([]float64, 0, len(reqs))
	for _, r := range reqs {
		if r.Failed {
			s.Failed++
		} else if w.slow(r) {
			s.Slow++
		}
		switch {
		case r.Class == obs.TimeoutClass:
			s.Timeouts++
		case r.Class == obs.IncompleteClass:
			s.Incomplete++
		case r.Class == obs.LoginClass:
			s.Login++
		}
		if r.Status > 0 {
			if s.Statuses == nil {
				s.Statuses = make(map[int]int)
			}
			s.Statuses[r.Status]++
		}
		lat = append(lat, r.LatencyMs)
	}
	s.P50, s.P95, s.Max = quantile(lat, 0.5), quantile(lat, 0.95), quantile(lat, 1)
	return s
}

// unjudged is the step with no more than what was known about it before the run.
func (w *stepWork) unjudged() Step {
	return Step{
		ID: w.info.ID, Label: w.info.Label, SignIn: w.info.SignIn,
		login: w.info.Login, empty: w.info.Empty, writes: w.info.Writes, sameBody: w.info.Same, fresh: w.info.Fresh,
		logins: w.logins, addresses: len(w.addresses()),
	}
}

// judge turns the step's requests into its result. tests is how many groups are
// judged across the whole run; dividing Alpha by it keeps the chance of one
// false alarm anywhere in the run at Alpha, however many steps there are.
func (w *stepWork) judge(curve *loadCurve, rules Rules, tests int, crowdSent bool) Step {
	st := w.unjudged()
	st.SlowAfterMs, st.Skipped = w.limit, w.skipped
	st.Before, st.Crowd, st.After = w.sample(w.before), w.sample(w.crowd), w.sample(w.after)
	st.Worst = st.Crowd
	st.Failures = w.failures()

	if st.Before.Calls+st.Crowd.Calls+st.After.Calls+st.Skipped == 0 {
		if st.State = StateUnseen; w.behind > 0 {
			st.State, st.Skipped = StateThin, w.behind
		}
		return st
	}
	if w.blocked {
		st.Alone = Tries{Calls: st.Before.Calls + st.After.Calls, Bad: st.Before.Failed + st.After.Failed}
		st.State, st.Symptom, st.Cause = StateBlocked, SymptomErrors, CauseBug
		st.usual = share(st.Before.Failed+st.Crowd.Failed, st.Before.Calls+st.Crowd.Calls)
		st.OnlyURLs = nil
		if st.Crowd.Calls == 0 {
			st.Worst = st.Before
		}
		return st
	}

	onset, end, turn, worse := -1, len(w.crowd), 0, false
	if st.stumble = w.stumbled(curve, rules); st.stumble == nil {
		onset, end = w.onset(curve, rules, tests)
		turn, worse = w.turned(onset, end)
	}
	if onset >= 0 {
		st.State, st.gaveWay = StateBroken, worse
		at := curve.at(w.crowd[onset].start())
		switch {
		case end < len(w.crowd):
			st.Passed = w.crowd[end-1].start().Sub(w.crowd[onset].start()).Seconds()
		case len(w.before) == 0 && !w.climbs:
			// Under a load that never rose nothing gives way to it. Either the step went
			// wrong all along, or something piled up over time.
			if st.FromStart = curve.atOnce > 0 || !st.gaveWay; st.FromStart {
				onset, at = 0, curve.usual()
			} else {
				st.afterSeconds = at.Second
			}
		case !st.gaveWay && w.steady(rules):
			// "Broke at 40 requests/s" would be a coincidence dressed up as a finding. If it
			// takes a crowd at all, the smallest one is enough.
			st.steady, at, onset = true, curve.at(w.crowd[slices.IndexFunc(w.crowd, w.bad)].start()), 0
		}
		st.BrokeAt = &at
		st.Worst = w.sample(w.crowd[onset:end])
	}

	c := w.weigh(onset, end, turn, worse, rules)
	st.evidence, st.Alone, st.besides = c, Tries{Calls: c.alone() + c.SameCalls, Bad: c.aloneBad() + c.SameBad}, w.besides()
	anyBad := st.Crowd.Bad() + st.Before.Bad() + st.After.Bad()
	if anyBad == 0 {
		st.State = StateOK
		if st.Crowd.Calls < thinCalls && crowdSent {
			st.State = StateThin
		}
		return st
	}
	if st.State == "" {
		st.State = StateFailing
	}
	st.Symptom = SymptomErrors
	if w.trouble == tooSlow {
		st.Symptom = SymptomSlow
	}
	all := w.tally(w.crowd)
	st.usual = share(all.Bad+c.BeforeBad, all.Calls+c.BeforeCalls)
	urls, others := w.soldOut()
	gone := len(urls) > 0
	if !gone {
		urls, others = w.onlyURLs()
	}
	switch {
	case rateLimited(st.Worst):
		// The target said "too many requests" itself. No replay can add to that.
		st.Cause = CauseLoad
	case len(urls) > 0 && w.failsAloneFor(urls, worse || gone):
		// The same few inputs fail for everybody, at any load, and nothing else does. But if
		// they worked at first, the run has used them up.
		st.Cause, st.Symptom = CauseBug, SymptomErrors
		if (worse || gone) && w.everWorked(urls) {
			st.Cause = CauseLasting
		}
	case w.lost && onset >= 0 && c.BeforeBad == 0:
		st.Cause = CauseLasting
	default:
		st.Cause = c.Cause(rules.Alpha)
		if (st.Cause == CauseBug || st.Cause == CauseBoth) && w.leftLikeThis(rules.Alpha) {
			st.Cause = CauseLasting
		}
	}
	if urls, _ := w.suspects(rules.Alpha); len(urls) == 1 && st.Alone.Bad+st.besides.tries > 1 {
		st.suspect = urls[0]
	}
	if (st.stumble != nil || st.Passed > 0) && (st.Cause == CauseLoad || st.Cause == CauseUnclear) {
		st.Cause = CauseUnclear // the load was the same before or after
		return st
	}
	if st.Cause == CauseUnclear {
		if all := st.overall(); onset < 0 && all.Failed == 0 && binomTail(all.Bad(), all.Calls, nuisanceRate) > rules.Alpha {
			// A few slow answers, no more than any healthy server has.
			st.State, st.Symptom, st.Cause, st.Failures = StateOK, "", "", nil
			return st
		}
		st.TriesLeft = c.TriesLeft(rules.Alpha)
		if st.steady {
			// Neither the climb nor the lone visitors speak for the load.
			st.State, st.BrokeAt = StateFailing, nil
		}
		return st
	}
	if st.Cause == CauseLoad {
		return st
	}
	if st.Worst.Bad() == 0 {
		// The crowd had no trouble here, or never came: what failed was a visitor alone.
		st.Worst = w.sample(slices.Concat(w.before, w.after))
	}
	st.OnlyURLs, st.BrokenURLs, st.otherURLs = urls[:min(len(urls), 3)], len(urls), others
	if len(urls) > 0 {
		st.once = w.failedOnce()
		st.otherURLs = max(0, others-st.once) + w.slowBesides(urls, rules)
	}
	st.again = w.walkedAgain()
	if c.dependsOnWho(rules.Alpha) && !(c.Refused && st.fickle()) {
		st.Again = &st.again
	}
	if st.Cause == CauseLasting {
		st.Passed = 0 // it still goes wrong
		if len(urls) > 0 {
			// The step as such works. How many had come by then has used up what these few
			// addresses need, and not how many came at once.
			st.State, st.gaveWay, st.BrokeAt = StateFailing, false, nil
			st.Worst = st.Crowd
		}
	}
	if st.Cause == CauseBug {
		st.newcomers = c.onlyTheFirstTime(rules.Alpha)
		if onset >= 0 {
			// A bug is there from the first visitor on.
			st.BrokeAt, st.Passed = nil, 0
			if st.Crowd.Bad() > 0 {
				st.Worst = st.Crowd
			}
		}
	}
	return st
}

// onset finds the stretch of the crowd in which the step had given way. It begins with
// the request from and ends before the request to; from is -1 when there is none. A
// stretch counts when its first group is bad beyond chance and the step stays bad on
// average until the end, so a short hiccup the target recovers from is not called a
// break. Neither is one so close to the end that nobody saw the recovery: a machine that
// stands still for half a second makes everything slow that is under way, on its own.
// When nothing lasted until the end, trouble that took long all the same is the answer.
//
// A step that fails alone as well is no exception here. Taking what a handful of lone
// tries did for its normal state would let one hiccup among them hide a break from
// sight; whether the load is to blame is for the cause to say.
func (w *stepWork) onset(curve *loadCurve, rules Rules, tests int) (from, to int) {
	if len(w.groups) == 0 {
		return -1, len(w.crowd)
	}
	alpha := rules.Alpha / float64(max(tests, 1))
	if curve.atOnce > 0 {
		if w.wrongAtOnce(curve.atOnce, rules, alpha) {
			return 0, len(w.crowd)
		}
		return -1, len(w.crowd)
	}
	enough := oneMoment
	if curve.arrived < oneMoment || w.down() {
		enough = 0
	}
	count := func(from, to int) (bad, n int) {
		for _, r := range w.crowd[from:to] {
			if w.bad(r) {
				bad++
			}
		}
		return bad, to - from
	}
	broken := make([]bool, len(w.groups))
	for i, g := range w.groups {
		bad, n := count(g.from, g.to)
		broken[i] = float64(bad) >= rules.BrokenShare*float64(n) && binomTail(bad, n, nuisanceRate) < alpha
	}
	for i, g := range w.groups {
		if !broken[i] {
			continue
		}
		rest := 0
		for _, b := range broken[i:] {
			if b {
				rest++
			}
		}
		if rest*2 < len(broken)-i {
			continue // it recovered; keep looking
		}
		if bad, n := count(g.from, len(w.crowd)); float64(bad) < rules.BrokenShare*float64(n) {
			continue
		}
		first, last := -1, -1
		for j := g.from; j < len(w.crowd); j++ {
			if w.bad(w.crowd[j]) {
				if first < 0 {
					first = j
				}
				last = j
			}
		}
		if w.crowd[last].start().Sub(w.crowd[first].start()).Seconds() >= enough {
			return w.began(first), len(w.crowd)
		}
	}
	for _, s := range w.spells() {
		n := s.to - s.from + 1
		if w.second(s.to, curve)-w.second(s.from, curve) < enduring ||
			share(s.bad, n) < rules.BrokenShare || binomTail(s.bad, n, nuisanceRate) >= alpha {
			continue
		}
		if over, _, _ := w.passed(s, curve); over {
			return s.from, s.to + 1
		}
		return s.from, len(w.crowd)
	}
	return -1, len(w.crowd)
}

// slowAtOnce is the share of slow answers from which a step is said to go wrong when
// everybody comes at the same moment. What is normal for it can only be guessed from the
// first answers then, so a few late ones prove nothing.
const slowAtOnce = 0.25

// wrongAtOnce judges a step of a run in which everybody came at the same moment. There is
// nothing but that moment to go by, and who came first in it is chance. A single visitor
// is no statistic at all: whatever fails then is what the user wants to hear about.
func (w *stepWork) wrongAtOnce(visitors int, rules Rules, alpha float64) bool {
	s := w.sample(w.crowd)
	if visitors == 1 {
		return s.Failed > 0
	}
	enough := func(bad int, share float64) bool {
		return float64(bad) >= share*float64(s.Calls) && binomTail(bad, s.Calls, nuisanceRate) < alpha
	}
	return enough(s.Failed, rules.BrokenShare) || enough(s.Bad(), slowAtOnce)
}

// turned finds the request of the crowd from which on the step did worse than before. That
// is where it broke, or where it would have if it had gone wrong more often. sure tells
// whether the difference is beyond chance, the lone visits included. The place was picked
// for it, hence the high bar.
func (w *stepWork) turned(onset, end int) (at int, sure bool) {
	if at = onset; at < 0 {
		at = max(0, w.began(len(w.crowd)-1))
	}
	alone, before, after := w.sample(w.before), w.sample(w.crowd[:at]), w.sample(w.crowd[at:end])
	return at, FisherLess(alone.Bad()+before.Bad(), alone.Calls+before.Calls, after.Bad(), after.Calls) < 0.001
}

// steady reports whether the step went wrong at one and the same rate all the way up:
// that explains what was seen better than any point from which on it got worse.
func (w *stepWork) steady(rules Rules) bool {
	bad := make([]bool, len(w.crowd))
	for i, r := range w.crowd {
		bad[i] = w.bad(r)
	}
	return w.climbs && trend(bad, w.groupSize(rules)) < 0
}

// began goes back from the first bad request of the first group that is bad beyond
// chance to where it most likely started: where the requests before and after, each
// failing at a rate of its own, explain best what was seen. When only one in five
// requests fails it takes a while until a group stands out, and the load has gone on
// rising meanwhile. The number told would then be a quarter too high.
func (w *stepWork) began(first int) int {
	all := 0
	for _, r := range w.crowd {
		if w.bad(r) {
			all++
		}
	}
	at, best, before := first, math.Inf(-1), 0
	for i := 0; i <= first; i++ {
		if !w.bad(w.crowd[i]) {
			continue
		}
		if l := logBest(before, i) + logBest(all-before, len(w.crowd)-i); l > best {
			at, best = i, l
		}
		before++
	}
	return at
}

// rateLimited reports whether most failures are the target's own 429.
func rateLimited(s Sample) bool { return s.Failed > 0 && s.Statuses[429]*2 > s.Failed }

// walkedAgain counts the visits that went wrong here in the crowd and were walked
// again alone, and how many of them went wrong again.
func (w *stepWork) walkedAgain() Again {
	bad := make(map[string]bool)
	for _, r := range w.after {
		if counts, met := w.says(r); counts && w.hit[r.Visitor] {
			bad[r.Session] = bad[r.Session] || met
		}
	}
	a := Again{Visits: len(bad)}
	for _, b := range bad {
		if b {
			a.Bad++
		}
	}
	return a
}

// failsAloneFor reports whether lone visitors met the failure of these inputs, too,
// and never saw them work. When the step had worked at first, only those count who came
// after the crowd.
func (w *stepWork) failsAloneFor(urls []string, workedAtFirst bool) bool {
	lone := [][]Request{w.before, w.after}
	if workedAtFirst {
		lone = lone[1:]
	}
	met := false
	for _, part := range lone {
		for _, r := range part {
			if slices.Contains(urls, r.URL) {
				if !r.Failed {
					return false
				}
				met = true
			}
		}
	}
	return met
}

// everWorked reports whether anybody ever got one of these inputs.
func (w *stepWork) everWorked(urls []string) bool {
	return slices.ContainsFunc(slices.Concat(w.before, w.crowd, w.after), func(r Request) bool {
		return !r.Failed && slices.Contains(urls, r.URL)
	})
}

// slowBesides counts the slow answers to all other inputs. Every server has a few.
func (w *stepWork) slowBesides(urls []string, rules Rules) int {
	slow, calls := 0, 0
	for _, r := range w.crowd {
		if slices.Contains(urls, r.URL) {
			continue
		}
		calls++
		if w.slow(r) {
			slow++
		}
	}
	if binomTail(slow, calls, nuisanceRate) > rules.Alpha {
		return 0
	}
	return slow
}

// onlyURLs finds failures that belong to a few inputs: every (or nearly every)
// request to them fails, and hardly any other request of the step does. That
// is the difference between "checkout is flaky" and "product 57 is broken". others is
// how many failures there are besides.
func (w *stepWork) onlyURLs() (urls []string, others int) {
	type tally struct{ bad, n int }
	byURL := make(map[string]*tally)
	totalBad := 0
	for _, r := range slices.Concat(w.before, w.crowd, w.after) {
		if r.URL == "" {
			return nil, 0
		}
		t := byURL[r.URL]
		if t == nil {
			t = &tally{}
			byURL[r.URL] = t
		}
		t.n++
		if r.Failed {
			t.bad++
			totalBad++
		}
	}
	if len(byURL) < 2 || totalBad < 3 {
		return nil, 0
	}
	explained := 0
	for u, t := range byURL {
		if t.n >= 2 && float64(t.bad) >= 0.9*float64(t.n) {
			urls = append(urls, u)
			explained += t.bad
		}
	}
	if len(urls) == 0 || len(urls)*2 > len(byURL) || float64(explained) < 0.9*float64(totalBad) {
		return nil, 0
	}
	sortURLs(urls, func(u string) int { return byURL[u].bad })
	return urls, totalBad - explained
}

// addresses are those the step was asked for, until the crowd had gone.
func (w *stepWork) addresses() map[string]bool {
	if w.known == nil {
		w.known = make(map[string]bool)
		for _, part := range [][]Request{w.before, w.crowd} {
			for _, r := range part {
				w.known[r.URL] = true
			}
		}
	}
	return w.known
}

// failedOnce counts the addresses that were asked for once and failed. One such try proves
// nothing, but whoever fixes the others should know of them.
func (w *stepWork) failedOnce() int {
	calls, bad := make(map[string]int), make(map[string]bool)
	for _, r := range slices.Concat(w.before, w.crowd, w.after) {
		calls[r.URL]++
		bad[r.URL] = r.Failed
	}
	n := 0
	for u, c := range calls {
		if c == 1 && bad[u] {
			n++
		}
	}
	return n
}

// sortURLs puts those first that failed most often.
func sortURLs(urls []string, bad func(string) int) {
	slices.SortFunc(urls, func(a, b string) int { return cmp.Or(bad(b)-bad(a), cmp.Compare(a, b)) })
}

// soldOut finds inputs that worked at first and then failed for good, while others went on
// working: a product of which the run has bought the last piece. A few failures are enough
// to tell, because they all come at the end. Ten orders that went through and then thirteen
// that were refused are no coincidence. others is how many failures there are besides.
func (w *stepWork) soldOut() (urls []string, others int) {
	type story struct{ good, bad, again int } // again: it worked after it had failed
	byURL, since, totalBad := make(map[string]*story), make(map[string]bool), 0
	for _, r := range slices.Concat(w.before, w.crowd, w.after) {
		if r.URL == "" {
			return nil, 0
		}
		s := byURL[r.URL]
		if s == nil {
			s = &story{}
			byURL[r.URL] = s
		}
		switch {
		case r.Failed:
			s.bad++
			totalBad++
		case s.bad > 0:
			s.again++
		default:
			s.good++
		}
		if totalBad > 0 {
			since[r.URL] = true
		}
	}
	explained, luck := 0, 0.0 // the log of how likely it is that chance puts them in that order
	for u, s := range byURL {
		// Orders that are under way at the same time may overtake each other.
		if s.good > 0 && s.bad > 1 && s.again*9 <= s.bad {
			urls = append(urls, u)
			explained += s.bad
			luck += math.Log(float64(s.again+1)) + logChoose(s.bad-1+s.again, s.again) - logChoose(s.good+s.bad+s.again, s.bad)
		}
	}
	if len(urls) == 0 || len(urls)*2 > len(since) || float64(explained) < 0.9*float64(totalBad) || luck > math.Log(0.001) {
		return nil, 0
	}
	sortURLs(urls, func(u string) int { return byURL[u].bad })
	return urls, totalBad - explained
}
