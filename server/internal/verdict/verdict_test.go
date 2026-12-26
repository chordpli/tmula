package verdict

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// world simulates a target so the statistics can be tested by repetition: each
// step answers with a latency and an outcome that may depend on the load.
type world struct {
	rng   *rand.Rand
	steps []StepInfo
	// answer returns the latency and status of one request at the given load
	// (0 = alone) and time.
	answer func(rng *rand.Rand, step domain.ID, visitors float64, after bool) (ms float64, status int)
	// knockOn, when set, is the status a step answers with once an earlier step of
	// the same visit has failed.
	knockOn map[domain.ID]int
	// broken, when set, says for which visitors a step always fails: a bug of one
	// product or one account.
	broken func(step domain.ID, visitor int64) bool
	// refusing is what the server answers then, 500 when it is 0, and class why that is no
	// usable answer, if the status doesn't say so.
	refusing int
	class    string
	// deal, when set, is what the server makes of a request that it was about to answer with
	// this status. What the visitor asks for depends on walk, see visitLike.
	deal func(step domain.ID, visitor int64, status int) int
	walk int64
	// logins is how many the visitors share, in turn, if there are fewer than visitors.
	logins int
	// url, when set, is the address a visitor asks for at a step, and sent stands for all that
	// goes out there.
	url  func(step domain.ID, visitor int64) string
	sent func(step domain.ID, visitor int64) uint64
	hold int // seconds for which the crowd stays at its peak
	// outage, when set, is what happens to the server on the side.
	outage *outage
	reqs   []Request
	t0     time.Time
	n      int
}

func newWorld(seed int64, answer func(*rand.Rand, domain.ID, float64, bool) (float64, int)) *world {
	return &world{
		rng:    rand.New(rand.NewSource(seed)),
		steps:  []StepInfo{{ID: "browse", Label: "GET /browse"}, {ID: "product", Label: "GET /product"}, {ID: "cart", Label: "POST /cart"}, {ID: "checkout", Label: "POST /checkout"}},
		answer: answer,
		t0:     time.Unix(1_800_000_000, 0),
	}
}

func (w *world) visit(phase Phase, at time.Time, visitors float64, upTo int) {
	w.n++
	w.visitBy(int64(w.n), fmt.Sprintf("v%d", w.n), phase, at, visitors, upTo)
}

func (w *world) visitBy(visitor int64, id string, phase Phase, at time.Time, visitors float64, upTo int) {
	w.visitLike(visitor, visitor, id, phase, at, visitors, upTo)
}

// visitLike is a visit of somebody who asks for the same things as another visitor.
func (w *world) visitLike(walk, visitor int64, id string, phase Phase, at time.Time, visitors float64, upTo int) {
	failed := false
	w.walk = walk
	for i, s := range w.steps {
		if i > upTo {
			break
		}
		ms, status := w.answer(w.rng, s.ID, visitors, phase == Replay)
		class := ""
		if w.broken != nil && w.broken(s.ID, walk) {
			status, class = cmp.Or(w.refusing, 500), w.class
		}
		if w.deal != nil {
			status = w.deal(s.ID, visitor, status)
		}
		if failed && w.knockOn[s.ID] != 0 {
			status = w.knockOn[s.ID]
		}
		bad := status >= 400 || class != ""
		failed = failed || bad
		at = at.Add(time.Duration(ms * float64(time.Millisecond)))
		w.reqs = append(w.reqs, Request{Step: s.ID, Phase: phase, End: at, LatencyMs: ms, Status: status, Class: class, Failed: bad, Session: id, Visitor: visitor})
		if w.url != nil {
			w.reqs[len(w.reqs)-1].URL = w.url(s.ID, walk)
		}
		if w.sent != nil {
			w.reqs[len(w.reqs)-1].Sent = w.sent(s.ID, walk)
		}
		if w.logins > 0 {
			w.reqs[len(w.reqs)-1].Login = w.login(visitor)
		}
		at = at.Add(200 * time.Millisecond)
		// Not everyone goes on: 40% leave after each step, like real traffic.
		if phase == Crowd && w.rng.Float64() < 0.4 {
			return
		}
	}
}

func (w *world) login(visitor int64) int { return int(visitor-1)%w.logins + 1 }

// run plays alone -> crowd -> replays and analyzes it. The crowd climbs
// linearly to peak visitors per second over 40 seconds.
func (w *world) run(solo int, peak float64, replays int) Analysis {
	return Analyze(w.input(solo, peak, replays))
}

func (w *world) input(solo int, peak float64, replays int) Input {
	at := w.t0
	for i := 0; i < solo; i++ {
		w.visit(Alone, at, 0, len(w.steps)-1)
		at = at.Add(time.Second)
	}
	start := at.Add(time.Second)
	const climb = 40
	secs := climb + w.hold
	for ms := 0; ms < secs*1000; ms += 10 {
		frac := min(1, float64(ms)/(climb*1000))
		if w.rng.Float64() < peak*frac/100 {
			w.visit(Crowd, start.Add(time.Duration(ms)*time.Millisecond), peak*frac, len(w.steps)-1)
		}
	}
	if w.outage != nil {
		w.outage.hit(w.rng, w.reqs, start)
	}
	at = start.Add(time.Duration(secs+5) * time.Second)
	for i := 0; i < replays; i++ {
		w.visit(Replay, at, 0, len(w.steps)-1)
		at = at.Add(time.Second)
	}
	return Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, CrowdSent: true, CrowdSeconds: climb, Logins: w.logins, SignedIn: w.logins > 0}
}

// settle plays alone -> crowd and then walks failed visits again until every open
// question is answered or patience runs out, the way a real run does.
func (w *world) settle(solo int, peak float64, patience int) Analysis {
	return w.settleOn(w.input(solo, peak, 0), patience)
}

func (w *world) settleOn(in Input, patience int) Analysis {
	at := in.Requests[len(in.Requests)-1].End.Add(5 * time.Second)
	walk := func(session string, who Comer) []Request {
		like, err := strconv.ParseInt(session[1:], 10, 64)
		if err != nil {
			panic(err)
		}
		visitor := like
		if who != SameVisitor {
			w.n++
			visitor = int64(w.n)
		}
		if who == SomebodyElse {
			like = visitor
		}
		from := len(w.reqs)
		w.visitLike(like, visitor, fmt.Sprintf("again%d", at.Unix()), Replay, at, 0, len(w.steps)-1)
		at = at.Add(time.Second)
		return w.reqs[from:]
	}
	questions := Questions(in)
	for i, q := range questions {
		share := patience / (len(questions) - i)
		for n := 0; n < share && !q.Settled(); n++ {
			patience--
			visit := walk(q.Next())
			for _, other := range questions {
				other.Add(visit)
			}
		}
	}
	in.Requests = w.reqs
	return Analyze(in)
}

// again is the next of those who come again.
func again(q *Question) string {
	for {
		if session, who := q.Next(); who == SameVisitor {
			return session
		}
	}
}

func healthy(rng *rand.Rand, _ domain.ID, _ float64, _ bool) (float64, int) {
	return 8 + rng.ExpFloat64()*4, 200
}

func TestHealthyRunHolds(t *testing.T) {
	t.Parallel()
	// 300 healthy runs. Alpha promises at most 5% false alarms; a healthy world
	// with no failures at all must raise none.
	for seed := int64(0); seed < 300; seed++ {
		a := newWorld(seed, healthy).run(10, 30, 0)
		if a.Outcome != OutcomeHeld {
			t.Fatalf("seed %d: outcome %q, want held: %+v", seed, a.Outcome, a.Steps)
		}
	}
}

func TestHiccupsAreNotBugs(t *testing.T) {
	// One answer in a hundred takes half a second longer, whatever the load: a
	// garbage collection, a busy machine. Sometimes it hits a lone visitor.
	t.Parallel()
	hiccup := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if rng.Float64() < 0.01 {
			ms += 500
		}
		return ms, status
	}
	accused, alone := 0, 0
	const runs = 300
	for seed := int64(0); seed < runs; seed++ {
		a := newWorld(seed, hiccup).settle(10, 30, 60)
		for _, st := range a.Steps {
			if st.Before.Bad() > 0 {
				alone++
			}
			if st.Cause == CauseBug || st.Cause == CauseBoth || st.State == StateBroken {
				accused++
			}
		}
	}
	if alone < runs/4 {
		t.Fatalf("a hiccup hit a lone visitor only %d times; this test shows nothing", alone)
	}
	if accused > runs/20 {
		t.Errorf("hiccups led to %d accusations in %d runs, alpha allows %d", accused, runs, runs/20)
	}
}

func TestRareNoiseIsNotABreak(t *testing.T) {
	t.Parallel()
	// A step that loses 1% of requests at any load is a nuisance, not a break.
	noisy := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if rng.Float64() < 0.01 {
			status = 502
		}
		return ms, status
	}
	broke := 0
	const runs = 300
	for seed := int64(0); seed < runs; seed++ {
		if newWorld(seed, noisy).run(10, 30, 30).Outcome == OutcomeBroke {
			broke++
		}
	}
	if broke > runs/20 {
		t.Errorf("%d of %d noisy but healthy runs were called broken, alpha allows %d", broke, runs, runs/20)
	}
}

func TestLoadBreakIsFoundAndBlamedOnLoad(t *testing.T) {
	t.Parallel()
	// Checkout holds up to 15 visitors/s, then fails 40% of the time.
	overload := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "checkout" && v > 15 && rng.Float64() < 0.4 {
			status = 503
		}
		return ms, status
	}
	right := 0
	const runs = 200
	for seed := int64(0); seed < runs; seed++ {
		a := newWorld(seed, overload).settle(10, 30, 60)
		st := a.StepByID("checkout")
		if a.Outcome == OutcomeBroke && a.Step == "checkout" && st.Cause == CauseLoad && st.BrokeAt.Second > 15 && st.BrokeAt.Second < 30 {
			right++
		}
	}
	// The crowd passes 15 visitors/s at second 20.
	if right < runs*95/100 {
		t.Errorf("found and explained the break in %d of %d runs, want at least 95%%", right, runs)
	}
}

func TestPlainBugIsNeverBlamedOnLoad(t *testing.T) {
	t.Parallel()
	// The demo's cart: 8% of requests fail whatever the load. The old three-try
	// rule called this load-dependent 78% of the time.
	buggy := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "cart" && rng.Float64() < 0.08 {
			status = 500
		}
		return ms, status
	}
	load, bug := 0, 0
	const runs = 300
	for seed := int64(0); seed < runs; seed++ {
		a := newWorld(seed, buggy).settle(10, 30, 150)
		switch a.StepByID("cart").Cause {
		case CauseLoad:
			load++
		case CauseBug:
			bug++
		}
	}
	if load > runs/20 {
		t.Errorf("a plain bug was blamed on load in %d of %d runs, alpha allows %d", load, runs, runs/20)
	}
	if bug < runs*85/100 {
		t.Errorf("a plain bug was recognized in %d of %d runs, want at least 85%%", bug, runs)
	}
}

func TestKnockOnErrorsAreNotBlamedOnTheNextStep(t *testing.T) {
	t.Parallel()
	// The cart gives in above 15 visitors/s. Checkout is perfectly healthy, but it
	// refuses an empty cart, so it "fails" whenever the cart did.
	overload := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "cart" && v > 15 && rng.Float64() < 0.5 {
			status = 503
		}
		return ms, status
	}
	const runs = 100
	for seed := int64(0); seed < runs; seed++ {
		w := newWorld(seed, overload)
		w.knockOn = map[domain.ID]int{"checkout": 409}
		a := w.run(10, 30, 20)
		checkout := a.StepByID("checkout")
		if a.Step != "cart" || checkout.State == StateBroken || checkout.State == StateFailing {
			t.Fatalf("seed %d: blamed %q, checkout came out %q (%+v)", seed, a.Step, checkout.State, checkout.Worst)
		}
		if checkout.Skipped == 0 {
			t.Fatalf("seed %d: no knock-on request was left out", seed)
		}
	}
}

func TestKnockOnErrorsDoNotSettleAReplay(t *testing.T) {
	w := newWorld(5, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "checkout" && v > 15 && rng.Float64() < 0.5 {
			status = 503
		}
		return ms, status
	})
	q := Questions(w.input(10, 30, 0))[0]
	at := w.t0
	req := func(step domain.ID, failed bool) Request {
		return Request{Step: step, Phase: Replay, End: at, Failed: failed, Status: 200}
	}
	q.Add([]Request{req("cart", true), req("checkout", true)})
	if q.known().AfterCalls != 0 {
		t.Errorf("a checkout after a failed cart was counted as a try: %+v", q.known())
	}
	q.Add([]Request{req("cart", false), req("checkout", false)})
	if q.known().AfterCalls != 1 || q.known().AfterBad != 0 {
		t.Errorf("a clean visit must count once, got %+v", q.known())
	}
}

func TestBlockedStepDoesNotHideTheStepsBehindIt(t *testing.T) {
	// Login is refused every time (no password in a log). When the user wants to go
	// on anyway, the rest still has to be judged.
	w := newWorld(9, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "browse" {
			status = 401
		}
		if s == "product" && v > 15 && rng.Float64() < 0.5 {
			status = 503
		}
		return ms, status
	})
	a := w.run(10, 30, 20)
	if a.StepByID("browse").State != StateBlocked || a.Outcome != OutcomeBroke || a.Step != "product" {
		t.Errorf("want product broken behind a blocked step, got %q %q: %+v", a.Outcome, a.Step, a.Steps)
	}
}

func TestRequestsThatNeverLeftAreNotTheServersFault(t *testing.T) {
	w := newWorld(11, healthy)
	in := w.input(10, 30, 0)
	want := Analyze(in)
	lost := 0
	for i := 0; i < len(w.reqs)/4; i++ {
		// One more visitor, whose requests this machine could not send.
		r := w.reqs[len(w.reqs)-1-i]
		in.Requests = append(in.Requests, Request{Step: r.Step, Phase: Crowd, End: r.End, NotSent: true, Class: obs.NotSentClass, Session: fmt.Sprintf("lost%d", i)})
		lost++
	}
	got := Analyze(in)
	if got.Outcome != OutcomeHeld || got.NotSent != lost || got.Peak != want.Peak || got.Visits != want.Visits {
		t.Errorf("unsent requests changed the result: %q, %d unsent (want %d), peak %+v (want %+v), visits %+v (want %+v)",
			got.Outcome, got.NotSent, lost, got.Peak, want.Peak, got.Visits, want.Visits)
	}
	for lang, phrase := range map[string]string{LangEnglish: "never left it", LangKorean: "보내지도 못했어요"} {
		if why := got.Text[lang].Why; !strings.Contains(why, phrase) {
			t.Errorf("%s: the answer must admit it, got %q", lang, why)
		}
	}
	// The server may be fine then. Nobody asked it.
	none := Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: in.Requests[len(in.Requests)-lost:], CrowdSent: true})
	if en := none.Text[LangEnglish]; none.Outcome != OutcomeThin || en.Headline != "No request could be sent." || !strings.HasPrefix(en.Why, "This computer could not open") {
		t.Errorf("nothing left this machine: got %q: %s %s", none.Outcome, en.Headline, en.Why)
	}
}

func TestSlowdownCountsAsBreaking(t *testing.T) {
	slow := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "product" && v > 12 {
			ms += 900
		}
		return ms, status
	}
	a := newWorld(7, slow).run(10, 30, 20)
	st := a.StepByID("product")
	if a.Outcome != OutcomeBroke || a.Step != "product" || st.Symptom != SymptomSlow || st.Cause != CauseLoad {
		t.Fatalf("want product broken by load with symptom slow, got %q step %q %+v", a.Outcome, a.Step, st)
	}
	if !strings.Contains(a.Text[LangEnglish].Why, "took over") {
		t.Errorf("the wording must say it got slow, got %q", a.Text[LangEnglish].Why)
	}
}

func TestStepThatDoesNotRecoverIsLasting(t *testing.T) {
	stuck := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "checkout" && (v > 15 || after) {
			status = 503
		}
		return ms, status
	}
	a := newWorld(3, stuck).run(10, 30, 12)
	if st := a.StepByID("checkout"); a.Outcome != OutcomeBroke || st.Cause != CauseLasting {
		t.Fatalf("want lasting, got %q %+v", a.Outcome, st)
	}
}

// TestALoginThatRunsOut: whoever is told to look at the database looks in the wrong place.
func TestALoginThatRunsOut(t *testing.T) {
	expired := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if v > 15 || after {
			status = 401
		}
		return ms, status
	}
	a := newWorld(3, expired).run(10, 30, 12)
	en, ko := a.Text[LangEnglish], a.Text[LangKorean]
	if a.Outcome != OutcomeBroke || !strings.Contains(en.Why, "So the login has run out, or the server has lost it.") || !strings.Contains(ko.Why, "로그인의 기한이 지났거나") {
		t.Errorf("%s: %s %s", a.Outcome, en.Why, ko.Why)
	}
	if strings.Contains(en.Why, "connection pool") || strings.Contains(ko.Why, "커넥션 풀") {
		t.Errorf("the database has nothing to do with it: %s %s", en.Why, ko.Why)
	}
	if !strings.HasPrefix(en.Next[0], "See how long a login lasts") || !strings.HasPrefix(ko.Next[0], "이 서버의 로그인이 얼마나 오래가는지") {
		t.Errorf("%v %v", en.Next, ko.Next)
	}
}

// TestTroubleThatOnlyComesAfterTheLoad: the crowd had none of it, and still the answer said
// "0 of 574 requests failed, mostly with dropped connections".
func TestTroubleThatOnlyComesAfterTheLoad(t *testing.T) {
	for name, c := range map[string]struct {
		ms      float64
		status  int
		alone   bool // the crowd never got as far as this step
		outcome Outcome
		en, ko  [3]string // in the headline, in what follows it, and next to the step
	}{
		"errors": {10, 500, false, OutcomeBug, [3]string{
			"GET /browse fails now that the load is gone.",
			"requests went through while the load lasted. It worked for one visitor before the load, but goes wrong now that the load is gone (12 of 12).",
			"fails now that the load is gone",
		}, [3]string{
			"GET /browse 단계가 부하가 사라진 뒤부터 실패해요.",
			"부하를 보내는 동안에는 요청 574건이 모두 괜찮았어요. 부하를 주기 전에는 괜찮았는데, 부하가 사라진 지금은 혼자여도 12번 중 12번 잘못돼요.",
			"부하가 사라진 뒤부터 실패해요",
		}},
		"a step that only lone visitors reached": {10, 500, true, OutcomeBug, [3]string{
			"GET /browse fails now that the load is gone.",
			"No visitor of the crowd got this far. It worked for one visitor before the load, but goes wrong now that the load is gone (12 of 12).",
			"fails now that the load is gone",
		}, [3]string{
			"GET /browse 단계가 부하가 사라진 뒤부터 실패해요.",
			"부하를 보내는 동안에는 여기까지 온 방문자가 없었어요. 부하를 주기 전에는 괜찮았는데, 부하가 사라진 지금은 혼자여도 12번 중 12번 잘못돼요.",
			"부하가 사라진 뒤부터 실패해요",
		}},
		"a login that runs out": {10, 401, false, OutcomeBug, [3]string{
			"GET /browse fails now that the load is gone.", "So the login has run out, or the server has lost it.", "fails now that the load is gone",
		}, [3]string{
			"GET /browse 단계가 부하가 사라진 뒤부터 실패해요.", "로그인의 기한이 지났거나, 서버가 로그인 상태를 잃어버린 거예요.", "부하가 사라진 뒤부터 실패해요",
		}},
		"slow answers": {3000, 200, false, OutcomeHeld, [3]string{
			"It held.", "worked before the load, but went wrong 12 of 12 times after it.", "is slow now that the load is gone",
		}, [3]string{
			"버텼어요.", "단계는 부하를 주기 전에는 괜찮았는데, 부하가 사라진 뒤에는 12번 중 12번 잘못됐어요.", "부하가 사라진 뒤부터 느려요",
		}},
	} {
		in := newWorld(3, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			if after {
				return c.ms, c.status
			}
			return healthy(rng, s, v, after)
		}).input(10, 30, 12)
		in.Requests = slices.DeleteFunc(in.Requests, func(r Request) bool {
			return c.alone && r.Phase == Crowd && r.Step == "browse"
		})
		a := Analyze(in)
		if a.Outcome != c.outcome {
			t.Errorf("%s: %s, want %s", name, a.Outcome, c.outcome)
		}
		for lang, want := range map[string][3]string{LangEnglish: c.en, LangKorean: c.ko} {
			text := a.Text[lang]
			for i, got := range []string{text.Headline, text.Why, text.Steps["browse"]} {
				if !strings.Contains(got, want[i]) {
					t.Errorf("%s: %q does not say %q", name, got, want[i])
				}
			}
		}
	}
}

func TestShortHiccupIsNotABreak(t *testing.T) {
	// The target stumbles for two seconds around second 12 and then copes with
	// more load than before, as an autoscaled service does.
	w := newWorld(11, healthy)
	in := w.input(10, 30, 0)
	start := in.Requests[0].End
	for _, r := range in.Requests {
		if r.Phase == Crowd {
			start = r.start()
			break
		}
	}
	for i := range in.Requests {
		r := &in.Requests[i]
		if s := r.start().Sub(start).Seconds(); r.Phase == Crowd && r.Step == "browse" && s > 12 && s < 14 {
			r.Status, r.Failed = 503, true
		}
	}
	if a := Analyze(in); a.Outcome == OutcomeBroke {
		t.Errorf("a two-second stumble was reported as breaking: %+v", a.StepByID("browse"))
	}
}

func TestAMomentOfStandstillAtTheEndIsNotABreak(t *testing.T) {
	t.Parallel()
	// The machine stands still for half a second just before the climb is over, so
	// whatever is under way takes that much longer. Nothing comes after it that could
	// show a recovery.
	for seed := int64(0); seed < 100; seed++ {
		w := newWorld(seed, healthy)
		in := w.input(10, 60, 0)
		end := in.Requests[len(in.Requests)-1].End.Add(-2 * time.Second)
		caught := 0
		for i := range in.Requests {
			r := &in.Requests[i]
			if r.Phase == Crowd && r.End.After(end) && r.start().Before(end.Add(500*time.Millisecond)) {
				r.End, r.LatencyMs = r.End.Add(500*time.Millisecond), r.LatencyMs+500
				caught++
			}
		}
		if caught < 5 {
			t.Fatalf("seed %d: only %d requests were caught in it, that proves nothing", seed, caught)
		}
		if a := Analyze(in); a.Outcome != OutcomeHeld {
			t.Errorf("seed %d: %s", seed, a.Text[LangEnglish].Headline)
		}
	}
}

func TestACrowdThatComesAllAtOnce(t *testing.T) {
	t.Parallel()
	// Everybody starts in the same second and nobody walks alone, so each step is over
	// within a moment. That must not hide a step at which many of them fail.
	full := func(rng *rand.Rand, step domain.ID, _ float64, _ bool) (float64, int) {
		if step == "cart" && rng.Float64() < 0.4 {
			return 40 + rng.ExpFloat64()*10, 503
		}
		return 40 + rng.ExpFloat64()*60, 200
	}
	for _, visitors := range []int{100, 400} {
		for seed := int64(0); seed < 100; seed++ {
			burst := func(answer func(*rand.Rand, domain.ID, float64, bool) (float64, int)) Analysis {
				w := newWorld(seed, answer)
				for i := 0; i < visitors; i++ {
					w.visit(Crowd, w.t0.Add(time.Duration(w.rng.Intn(300))*time.Millisecond), float64(visitors), len(w.steps)-1)
				}
				return Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, CrowdSent: true})
			}
			// How many came says more than requests per second that lasted for a moment.
			if a := burst(full); a.Outcome != OutcomeBroke || a.Step != "cart" || a.StepByID("cart").Cause != CauseUnclear ||
				a.Text[LangEnglish].Headline != fmt.Sprintf("POST /cart fails with %d visitors at once.", visitors) ||
				a.Text[LangKorean].Headline != fmt.Sprintf("방문자 %d명이 한꺼번에 오자 POST /cart 단계가 실패했어요.", visitors) {
				t.Errorf("%d visitors, seed %d: %s", visitors, seed, a.Text[LangEnglish].Headline)
			}
			if a := burst(healthy); a.Outcome != OutcomeHeld ||
				a.Text[LangEnglish].Headline != fmt.Sprintf("No errors with %d visitors at once.", visitors) {
				t.Errorf("%d visitors, seed %d: a healthy server: %s", visitors, seed, a.Text[LangEnglish].Headline)
			}
		}
	}

	// A single request each, over within a few milliseconds.
	w := newWorld(1, func(*rand.Rand, domain.ID, float64, bool) (float64, int) { return 3, 500 })
	for i := 0; i < 100; i++ {
		w.visit(Crowd, w.t0.Add(time.Duration(i)*50*time.Microsecond), 100, 0)
	}
	a := Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, CrowdSent: true})
	if got := a.Text[LangEnglish]; got.Headline != "GET /browse fails with 100 visitors at once." || !strings.HasPrefix(got.Why, "All requests failed, mostly with 500.") {
		t.Errorf("%s %s", got.Headline, got.Why)
	}
	if a.Peak.RPS != 100 {
		t.Errorf("the load was %.0f requests/s, want the 100 that came in that second", a.Peak.RPS)
	}
}

// TestASingleVisitor: a quick check with one visitor failed "at about 2 requests/s", and
// whether that was the load nobody could say.
func TestASingleVisitor(t *testing.T) {
	w := newWorld(1, func(_ *rand.Rand, s domain.ID, _ float64, _ bool) (float64, int) {
		if s == "cart" {
			return 3, 500
		}
		return 3, 200
	})
	w.visit(Crowd, w.t0, 1, len(w.steps)-1)
	a := Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, CrowdSent: true})
	for lang, want := range map[string][3]string{
		LangEnglish: {"POST /cart fails for a single visitor.", "All requests failed, mostly with 500. Nobody else was there, so it isn't the load.", "Look in the server log for the 500 errors of POST /cart."},
		LangKorean:  {"방문자가 한 명뿐인데도 POST /cart 단계가 실패했어요.", "다른 방문자가 없었으니 부하 때문은 아니에요.", "서버 로그에서 POST /cart 단계의 500 오류를 찾아보세요."},
	} {
		if got := a.Text[lang]; got.Headline != want[0] || !strings.HasSuffix(got.Why, want[1]) || got.Next[0] != want[2] {
			t.Errorf("%s\n%s\n%s", got.Headline, got.Why, got.Next[0])
		}
	}
	if f := Findings("r", &a, obs.Stats{}, nil); len(f) != 1 || f[0].Where != "cart" {
		t.Errorf("a pipeline that checks with one visitor would go on: %+v", f)
	}
}

// TestNobodyKnowsHowFastItUsuallyIs: a checkout that took eighty times as long as usual was
// said to have held. Every answer of the run was that slow, and there was nothing to
// compare them with.
func TestNobodyKnowsHowFastItUsuallyIs(t *testing.T) {
	slow := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "checkout" {
			ms = 9800
		}
		return ms, status
	}
	play := func(visitors int, over time.Duration, fails int64) Analysis {
		w := newWorld(3, slow)
		w.broken = func(s domain.ID, visitor int64) bool { return s == "browse" && visitor == fails }
		for i := range visitors {
			w.visit(Crowd, w.t0.Add(over*time.Duration(i)/time.Duration(visitors)), 1, len(w.steps)-1)
		}
		return Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, CrowdSent: true})
	}
	for name, c := range map[string]struct {
		a      Analysis
		en, ko string
	}{
		"all at once": {play(160, 300*time.Millisecond, 0), "No errors with 160 visitors at once.", "방문자 160명이 한꺼번에 와도 오류가 없었어요."},
		"evenly":      {play(1200, time.Minute, 0), "No errors up to 49 requests/s.", "초당 49건까지 오류가 없었어요."},
		"one error":   {play(400, 300*time.Millisecond, 7), "Hardly any errors with 400 visitors at once.", "방문자 400명이 한꺼번에 와도 오류가 거의 없었어요."},
	} {
		en, ko := c.a.Text[LangEnglish], c.a.Text[LangKorean]
		if c.a.Outcome != OutcomeHeld || en.Headline != c.en || ko.Headline != c.ko {
			t.Errorf("%s: %s: %s %s", name, c.a.Outcome, en.Headline, ko.Headline)
		}
		if !strings.Contains(en.Why, "POST /checkout was the slowest step: half of its answers took 9.8 s or longer. Whether that is slower than usual, this run can't tell") ||
			!strings.Contains(ko.Why, "POST /checkout 단계가 가장 느렸어요. 답의 절반이 9.8초 넘게 걸렸어요. 평소보다 느린 것인지는") {
			t.Errorf("%s: %s %s", name, en.Why, ko.Why)
		}
		if !strings.HasPrefix(en.Next[0], "Let one visitor go first") {
			t.Errorf("%s: %s", name, en.Next)
		}
	}
	// Whoever comes all by themselves is the visitor to compare with.
	w := newWorld(3, slow)
	for i := range 12 {
		w.visitBy(1, "v1", Crowd, w.t0.Add(time.Duration(i)*time.Minute), 1, len(w.steps)-1)
		w.visitBy(1, "v1", Crowd, w.t0.Add(time.Duration(i)*time.Minute+30*time.Second), 1, len(w.steps)-1)
	}
	for name, a := range map[string]Analysis{
		"a single visitor":     Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, CrowdSent: true}),
		"one before the crowd": newWorld(1, healthy).run(5, 30, 0),
	} {
		if h := a.Text[LangEnglish].Headline; !strings.HasPrefix(h, "It held. Nothing broke ") {
			t.Errorf("%s: %s", name, h)
		}
	}
}

// TestALoadThatNeverRose: nothing "breaks at 21 requests/s" when there never were fewer.
func TestALoadThatNeverRose(t *testing.T) {
	t.Parallel()
	steady := func(seed int64, answer func(rng *rand.Rand, second float64) int) Analysis {
		w := newWorld(seed, nil)
		var now time.Time
		w.answer = func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, v, after)
			if s == "browse" {
				status = answer(rng, now.Sub(w.t0).Seconds())
			}
			return ms, status
		}
		for ms := 0; ms < 40_000; ms += 10 {
			if now = w.t0.Add(time.Duration(ms) * time.Millisecond); w.rng.Float64() < 0.2 {
				w.visit(Crowd, now, 20, len(w.steps)-1)
			}
		}
		return Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, CrowdSent: true})
	}
	for seed := int64(0); seed < 100; seed++ {
		a := steady(seed, func(rng *rand.Rand, _ float64) int {
			if rng.Float64() < 0.2 {
				return 500
			}
			return 200
		})
		en := a.Text[LangEnglish]
		if !strings.HasPrefix(en.Headline, "GET /browse fails at about ") || !strings.HasPrefix(en.Why, "1 in ") {
			t.Errorf("one in five fails all the time, seed %d: %s %s", seed, en.Headline, en.Why)
		}
		// It fills up after a while, like a disk or a pool that leaks.
		a = steady(seed, func(rng *rand.Rand, second float64) int {
			if second > 25 && rng.Float64() < 0.5 {
				return 500
			}
			return 200
		})
		en = a.Text[LangEnglish]
		var after float64
		if _, err := fmt.Sscanf(en.Why, "After %f seconds at about ", &after); err != nil || after < 24 || after > 28 || !strings.HasPrefix(en.Headline, "GET /browse breaks first, at about ") {
			t.Errorf("it gives way after 25 s, seed %d: %s %s", seed, en.Headline, en.Why)
		}
	}
}

func TestTheWorstStumbleIsTheOneMentioned(t *testing.T) {
	w := newWorld(3, healthy)
	in := w.input(10, 30, 0)
	start := in.Requests[len(in.Requests)-1].End.Add(-20 * time.Second)
	n := 0
	for i := range in.Requests {
		r := &in.Requests[i]
		if r.Phase != Crowd {
			continue
		}
		if r.Step == "browse" {
			if n++; n%150 == 0 {
				r.Status, r.Failed = 503, true
			}
		}
		if s := r.start().Sub(start).Seconds(); r.Step == "product" && s > 0 && s < 4 {
			r.Status, r.Failed = 503, true
		}
	}
	a := Analyze(in)
	if why := a.Text[LangEnglish].Why; a.Outcome != OutcomeHeld || !strings.Contains(why, "GET /product went wrong for about 4 seconds (") {
		t.Errorf("%s: %s", a.Outcome, why)
	}
	// The same up to a point at which the user had enough: nothing broke, but nobody
	// can say that it held.
	in.CutShort = true
	if a = Analyze(in); a.Outcome != OutcomeStopped || !strings.HasPrefix(a.Text[LangEnglish].Headline, "Stopped early. Nothing had broken up to ") {
		t.Errorf("%s: %s", a.Outcome, a.Text[LangEnglish].Headline)
	}
	in.Requests, in.CrowdSent = in.Requests[:6], false
	if a = Analyze(in); a.Outcome != OutcomeStopped || a.Text[LangEnglish].Headline != "Stopped before any load was sent." {
		t.Errorf("%s: %s", a.Outcome, a.Text[LangEnglish].Headline)
	}
}

func TestOneBrokenItemIsNamed(t *testing.T) {
	w := newWorld(5, healthy)
	in := w.input(10, 30, 0)
	items := []string{"/items/12", "/items/34", "/items/57", "/items/90"}
	n := 0
	for i := range in.Requests {
		r := &in.Requests[i]
		r.URL = "/" + string(r.Step)
		if r.Step == "product" {
			r.URL = items[n%len(items)]
			n++
			if r.URL == "/items/57" {
				r.Status, r.Failed = 500, true
			}
		}
	}
	a := Analyze(in)
	st := a.StepByID("product")
	if st.Cause != CauseBug || len(st.OnlyURLs) != 1 || st.OnlyURLs[0] != "/items/57" {
		t.Fatalf("want a bug on /items/57 only, got %+v", st)
	}
	if a.Outcome != OutcomeBug || !strings.Contains(a.Text[LangKorean].Why, "/items/57") {
		t.Errorf("outcome %q, text %q", a.Outcome, a.Text[LangKorean].Why)
	}
}

func TestABugOfOneAccountIsNotLastingDamage(t *testing.T) {
	// One visit in forty fails at the cart, always the same ones: a broken account.
	// Before the crowd nobody walked one of those.
	w := newWorld(4, healthy)
	in := w.input(10, 30, 0)
	n := 0
	for i := range in.Requests {
		if r := &in.Requests[i]; r.Phase == Crowd && r.Step == "cart" {
			if n++; n%40 == 0 {
				r.Status, r.Failed = 500, true
			}
		}
	}
	at := in.Requests[len(in.Requests)-1].End.Add(5 * time.Second)
	for i, q := 0, Questions(in)[0]; i < 10; i++ {
		session := again(q)
		visitor, _ := strconv.ParseInt(session[1:], 10, 64)
		in.Requests = append(in.Requests, Request{Step: "cart", Phase: Replay, End: at, LatencyMs: 9, Status: 500, Failed: true, Session: fmt.Sprintf("again%d", i), Visitor: visitor})
	}
	a := Analyze(in)
	if st := a.StepByID("cart"); a.Outcome != OutcomeBug || a.Step != "cart" || st.Cause != CauseBug {
		t.Fatalf("want a bug in the cart, got %q: %+v", a.Outcome, st)
	}
	if why := a.Text[LangEnglish].Why; !strings.Contains(why, "certain visits only") || !strings.Contains(why, "10 of 10") {
		t.Errorf("the wording must say who is hit: %q", why)
	}
}

func TestTheLoadToldIsWhereItBegan(t *testing.T) {
	t.Parallel()
	// 15 visitors a second make 32.6 requests a second. However few of the requests fail
	// from there on, that is the number people need to hear, not a comfortable one.
	const truth = 15 * (1 + 0.6 + 0.36 + 0.216)
	for _, overload := range []float64{0.2, 0.4, 0.9} {
		var told []float64
		for seed := int64(0); seed < 60; seed++ {
			if a := (Server{Takes: 15, Overload: overload}).Run(seed); a.Outcome == OutcomeBroke {
				told = append(told, a.StepByID("checkout").BrokeAt.RPS)
			}
		}
		if len(told) < 50 {
			t.Fatalf("%.0f%% fail: only %d of 60 runs saw it break", 100*overload, len(told))
		}
		if got := quantile(told, 0.5); got < truth*0.9 || got > truth*1.15 {
			t.Errorf("%.0f%% fail: it broke at %.1f requests/s, but the median told is %.1f", 100*overload, truth, got)
		}
	}
}

func TestARareBugIsFoundNextToABreak(t *testing.T) {
	t.Parallel()
	// The product of one visitor in 25 is broken, and checkout cannot take the load.
	// Most replays are about checkout; they say nothing about that product.
	found, wrong := 0, 0
	const runs = 200
	for seed := int64(0); seed < runs; seed++ {
		w := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, v, after)
			if s == "checkout" && v > 15 && rng.Float64() < 0.6 {
				status = 503
			}
			return ms, status
		})
		w.broken = func(s domain.ID, visitor int64) bool { return s == "product" && visitor%25 == 7 }
		a := w.settle(6, 30, 60)
		if a.Outcome != OutcomeBroke || a.Step != "checkout" || a.StepByID("checkout").Cause != CauseLoad {
			t.Fatalf("seed %d: outcome %q %q, cause %q", seed, a.Outcome, a.Step, a.StepByID("checkout").Cause)
		}
		switch st := a.StepByID("product"); {
		case st.Cause == CauseBug && st.Again != nil && st.Again.Bad == st.Again.Visits:
			found++
			// The visits walked again are the ones that failed; counting them would make a
			// rare bug look common.
			if st.usual > 0.08 {
				t.Errorf("seed %d: one visitor in 25 meets the bug, but it says %.0f%%", seed, 100*st.usual)
			}
		case st.Cause != CauseUnclear:
			wrong++
		}
		for _, id := range []domain.ID{"browse", "cart"} {
			if st := a.StepByID(id); st.State != StateOK {
				t.Fatalf("seed %d: %s is accused: %+v", seed, id, st)
			}
		}
	}
	t.Logf("found %d of %d, called load %d", found, runs, wrong)
	if found < runs*95/100 || wrong > runs*2/100 {
		t.Errorf("found the bug in %d of %d runs, blamed the load in %d", found, runs, wrong)
	}
}

// TestEveryBugIsNamed: a server that cut one connection in five was said to have a bug in
// its checkout, and not a word about the three other steps.
func TestEveryBugIsNamed(t *testing.T) {
	step := func(id domain.ID, cause Cause, usual float64) Step {
		return Step{ID: id, Label: string(id), Cause: cause, usual: usual}
	}
	load, first := step("pay", CauseLoad, 0.9), step("pay", CauseBug, 0.9)
	rare, common, other := step("rare", CauseBug, 0.01), step("common", CauseBug, 0.3), step("other", CauseBug, 0.2)
	for _, c := range []struct {
		steps  []Step
		en, ko string
	}{
		{[]Step{load, step("fine", "", 0)}, "", ""},
		{[]Step{load, common},
			" Separately, common has a bug that has nothing to do with load: it fails about 1 in 3 times, even alone.",
			" 이와 별개로 common 단계에는 부하와 상관없는 버그가 있어요. 혼자여도 3번에 1번꼴로 실패해요."},
		{[]Step{load, rare, common},
			" Separately, common has a bug that has nothing to do with load: it fails about 1 in 3 times, even alone. rare has one, too.",
			" 이와 별개로 common 단계에는 부하와 상관없는 버그가 있어요. 혼자여도 3번에 1번꼴로 실패해요. rare 단계에도 버그가 있어요."},
		{[]Step{first, common},
			" common has one, too: it fails about 1 in 3 times, even alone.",
			" common 단계에도 버그가 있어요. 혼자여도 3번에 1번꼴로 실패해요."},
		{[]Step{first, rare, common, other}, " common, other, rare have one, too.", " common, other, rare 단계에도 버그가 있어요."},
	} {
		a := Analysis{Step: "pay", Steps: c.steps}
		if got, next := (Input{}).otherFaults(LangEnglish, a); got != c.en || len(next) > 0 {
			t.Errorf("got %q and %q, want %q", got, next, c.en)
		}
		if got, next := (Input{}).otherFaults(LangKorean, a); got != c.ko || len(next) > 0 {
			t.Errorf("got %q and %q, want %q", got, next, c.ko)
		}
	}
}

// TestAFewTurnedAwayAreTheLimitAsWell: three in a hundred got a 429, and the advice was to
// look for requests that get in each other's way.
func TestAFewTurnedAwayAreTheLimitAsWell(t *testing.T) {
	told := 0
	for seed := range int64(30) {
		a := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, v, after)
			if s == "cart" && v > 10 && rng.Float64() < 0.03 {
				status = 429
			}
			return ms, status
		}).settle(5, 30, 60)
		en, ko := a.Text[LangEnglish], a.Text[LangKorean]
		if strings.Contains(en.Why, "in each other's way") || strings.Contains(ko.Why, "부딪치는") {
			t.Fatalf("seed %d: %s %s", seed, en.Why, ko.Why)
		}
		if strings.Contains(en.Why, "this is its rate limit speaking") && strings.Contains(ko.Why, "걸어 둔 호출 제한에") {
			told++
		}
	}
	if told < 15 {
		t.Errorf("only %d of 30 runs say that it is the limit", told)
	}
}

func TestRateLimiterIsNamedAsSuch(t *testing.T) {
	limited := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		// The limiter still refuses right after the crowd, which must not make it
		// look like a step that failed to recover.
		if s == "browse" && (v > 15 || after) {
			status = 429
		}
		return ms, status
	}
	a := newWorld(2, limited).run(10, 30, 5)
	if st := a.StepByID("browse"); st.Cause != CauseLoad {
		t.Fatalf("a 429 is the target saying it is load, got %q", st.Cause)
	}
	if !strings.Contains(a.Text[LangEnglish].Why, "429") {
		t.Errorf("wording must name the rate limit: %q", a.Text[LangEnglish].Why)
	}

	// A limit for all of the site refuses some requests of every step. They share the
	// limit, and not a connection pool.
	shared := 0
	for seed := range int64(10) {
		a := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, v, after)
			if v > 15 && rng.Float64() < 0.4 {
				status = 429
			}
			return ms, status
		}).run(10, 30, 20)
		if a.Together || len(a.With) > 0 {
			shared++
		}
		if en, ko := a.Text[LangEnglish].Why, a.Text[LangKorean].Why; !strings.Contains(en, "rate limit") || strings.Contains(en, "connection pool") || strings.Contains(ko, "커넥션 풀") {
			t.Errorf("seed %d: %s %s", seed, en, ko)
		}
	}
	if shared < 5 {
		t.Errorf("only %d of 10 runs had several steps refused at once", shared)
	}
}

func TestBlockedStepStopsBeforeLoad(t *testing.T) {
	for _, c := range []struct {
		code      int
		step      StepInfo // what is known about the cart
		why, next string
	}{
		{401, StepInfo{}, "signed-in visitor", "Copy as cURL"},
		{401, StepInfo{SignIn: true}, "doesn't accept this login", "user name and the password"},
		{401, StepInfo{Login: true}, "doesn't accept this login", "user name and the password"},
		{401, StepInfo{Login: true, Empty: true}, "It answered 401 every time. This login is sent empty", "Sign in with a test account"},
		{400, StepInfo{Login: true, Empty: true}, "access logs don't record user names and passwords", "Sign in with a test account"},
		{500, StepInfo{Login: true, Empty: true}, "This login is sent empty", "Sign in with a test account"},
		{404, StepInfo{Login: true, Empty: true}, "path doesn't exist", "Correct the path"},
		{401, StepInfo{Empty: true}, "signed-in visitor", "Copy as cURL"},
		{400, StepInfo{Empty: true}, "Access logs don't record bodies", "Fill in a sample body"},
		{500, StepInfo{Empty: true}, "maybe because the request has no body", "If it fails with a body, too, it is a bug"},
		{503, StepInfo{Empty: true}, "a bug you can fix", "Fix it first"},
		{400, StepInfo{}, "doesn't accept what this step sends", "Correct what this step sends"},
		{400, StepInfo{SignIn: true}, "doesn't accept what this step sends", "Nobody gets any further"},
		{404, StepInfo{}, "path doesn't exist", "leave the step out"},
		{409, StepInfo{}, "It answered 409 (Conflict) every time.", "Check this step on the server, or leave the step out."},
		{499, StepInfo{}, "It answered 499 every time.", "leave the step out"},
		{500, StepInfo{}, "a bug you can fix", "leave the step out"},
		{500, StepInfo{SignIn: true}, "a bug you can fix", "Nobody gets any further"},
	} {
		wall := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, v, after)
			if s == "cart" {
				status = c.code
			}
			return ms, status
		}
		w := newWorld(1, wall)
		for i := range w.steps {
			if s := &w.steps[i]; s.ID == "cart" {
				s.SignIn, s.Login, s.Empty = c.step.SignIn, c.step.Login, c.step.Empty
			}
		}
		for i := 0; i < 3; i++ {
			w.visit(Alone, w.t0.Add(time.Duration(i)*time.Second), 0, len(w.steps)-1)
		}
		a := Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs})
		if a.Outcome != OutcomeBlocked || a.Step != "cart" {
			t.Fatalf("%d: want blocked at cart, got %q at %q", c.code, a.Outcome, a.Step)
		}
		text := a.Text[LangEnglish]
		if !strings.Contains(text.Why, c.why) || !strings.Contains(text.Next[0], c.next) {
			t.Errorf("%d, %+v: %q, %q; want %q, %q", c.code, c.step, text.Why, text.Next[0], c.why, c.next)
		}
		if text := a.Text[LangKorean]; !strings.Contains(text.Why, "매번") || len(text.Next) != 1 {
			t.Errorf("%d, %+v in Korean: %+v", c.code, c.step, text)
		}
	}
}

// Behind a login that is refused everything fails. The steps are listed in the order most
// visitors take, and a few of them skip the login: the account page may stand before it.
func TestTheStepWhereAVisitorGotStuckFirstIsNamed(t *testing.T) {
	w := newWorld(1, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		if s == "cart" || s == "checkout" {
			return 5, 401
		}
		return healthy(rng, s, v, after)
	})
	for i := range 3 {
		w.visit(Alone, w.t0.Add(time.Duration(i)*time.Second), 0, len(w.steps)-1)
	}
	w.steps[2], w.steps[3] = w.steps[3], w.steps[2] // the checkout is listed before the cart
	a := Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs})
	if a.Outcome != OutcomeBlocked || a.Step != "cart" {
		t.Errorf("got %q at %q, want blocked at the cart, which comes first in every visit", a.Outcome, a.Step)
	}
}

// "Nothing broke under load" is not for a run that was stopped on its way up to say.
func TestARunStoppedEarlyWithABug(t *testing.T) {
	in := newWorld(1, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		if s == "product" && rng.Float64() < 0.2 {
			return 5, 500
		}
		return healthy(rng, s, v, after)
	}).input(60, 200, 0)
	in.CutShort = true
	a := Analyze(in)
	if a.Outcome != OutcomeBug || a.Step != "product" {
		t.Fatalf("got %q at %q, want the bug", a.Outcome, a.Step)
	}
	if en, ko := a.Text[LangEnglish].Headline, a.Text[LangKorean].Headline; en != "Stopped early. GET /product has a bug. Whether anything breaks under load takes a full run." ||
		ko != "중간에 멈췄어요. GET /product 단계에 버그가 있어요. 부하로 무너지는 단계가 있는지는 끝까지 돌려야 알 수 있어요." {
		t.Errorf("headlines: %q, %q", en, ko)
	}
}

// When it was tmula that sent no more, the answer must not be about the server.
func TestOurOwnLimitsAreAdmitted(t *testing.T) {
	in := newWorld(1, healthy).input(20, 200, 0)
	peak := Analyze(in).Peak.RPS
	for name, c := range map[string]struct {
		limit, away int
		machine     bool
		want        string
		capped      bool // more requests per second would change nothing
	}{
		"far from the limit": {limit: int(3 * peak), want: "To find the limit, push further."},
		"at the limit":       {limit: int(peak), want: "own limit of 225 requests/s held the load back, so the server may take more. To go further, ask for more requests per second."},
		"all one machine has": {limit: int(peak), machine: true,
			want: "own limit of 225 requests/s held the load back, so the server may take more. One machine sends no more than that, so use several to go further."},
		"a few stayed out":   {limit: int(3 * peak), away: 5, want: "To find the limit, push further."},
		"too many were open": {limit: int(3 * peak), away: 500, want: "at most 2,000 visits open", capped: true},
		"both, one matters":  {limit: int(peak), away: 5000, want: "at most 2,000 visits open", capped: true},
		"there is no limit":  {want: "To find the limit, push further."},
	} {
		in.MostRPS, in.TurnedAway, in.MostAtOnce, in.ByMachine = c.limit, c.away, 2000, c.machine
		a := Analyze(in)
		if a.Outcome != OutcomeHeld {
			t.Fatalf("%s: %q", name, a.Outcome)
		}
		if a.Capped != c.capped || !strings.Contains(a.Text[LangEnglish].Next[0], c.want) {
			t.Errorf("%s: capped %v, %q", name, a.Capped, a.Text[LangEnglish].Next)
		}
	}
}

func TestUnreachableTarget(t *testing.T) {
	w := newWorld(1, func(*rand.Rand, domain.ID, float64, bool) (float64, int) { return 0, 0 })
	w.visit(Alone, w.t0, 0, 0)
	for i := range w.reqs {
		w.reqs[i].Failed, w.reqs[i].Class = true, "transport"
	}
	a := Analyze(Input{Target: "http://localhost:9000", Steps: w.steps, Requests: w.reqs})
	if a.Outcome != OutcomeUnreachable || !strings.Contains(a.Text[LangEnglish].Headline, "http://localhost:9000") {
		t.Fatalf("got %q: %q", a.Outcome, a.Text[LangEnglish].Headline)
	}
	if a.Visits.Clean != 0 {
		t.Errorf("no visit can be clean when nothing answered, got %d", a.Visits.Clean)
	}
}

func TestEveryReasonForSilenceHasItsOwnAdvice(t *testing.T) {
	w := newWorld(1, func(*rand.Rand, domain.ID, float64, bool) (float64, int) { return 0, 0 })
	w.visit(Alone, w.t0, 0, 0)
	for i := range w.reqs {
		w.reqs[i].Failed, w.reqs[i].Class = true, obs.TransportClass
	}
	said := map[string]Problem{}
	for _, p := range []Problem{ProblemRefused, ProblemNotFound, ProblemTimeout, ProblemTLS, ProblemOther} {
		a := Analyze(Input{Target: "https://shop.test", Steps: w.steps, Requests: w.reqs, Problem: p})
		for _, lang := range []string{LangEnglish, LangKorean} {
			text := a.Text[lang]
			if a.Outcome != OutcomeUnreachable || text.Why == "" || len(text.Next) != 1 || text.Next[0] == "" {
				t.Errorf("%s/%s: %q %+v", p, lang, a.Outcome, text)
			}
			if other, taken := said[text.Why]; taken {
				t.Errorf("%s and %s are explained with the same words: %q", p, other, text.Why)
			}
			said[text.Why] = p
		}
	}
}

func TestALoginWithoutATokenIsExplained(t *testing.T) {
	w := newWorld(1, healthy)
	for i := 0; i < 5; i++ {
		w.visit(Alone, w.t0.Add(time.Duration(i)*time.Second), 0, 3)
	}
	for i := range w.reqs {
		switch r := &w.reqs[i]; r.Step {
		case "product": // answers 200, but without the value the cart needs
			r.Failed, r.Class = true, obs.IncompleteClass
		case "cart", "checkout":
			r.Failed, r.NotSent, r.Status, r.Class = true, true, 0, obs.UnpreparedClass
		}
	}
	a := Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs})
	if a.Outcome != OutcomeBlocked || a.Step != "product" {
		t.Fatalf("got %q at %q, want blocked at the step that kept the value back", a.Outcome, a.Step)
	}
	if why := a.Text[LangEnglish].Why; !strings.Contains(why, "lacks the value") {
		t.Errorf("the answer looked fine, so the reason has to be told: %q", why)
	}
	if st := a.StepByID("cart"); st.State != StateUnseen {
		t.Errorf("the cart was never asked, but came out %q", st.State)
	}
}

func TestTooLittleTrafficIsAdmitted(t *testing.T) {
	a := newWorld(1, healthy).run(1, 0.5, 0)
	if a.Outcome != OutcomeThin {
		t.Fatalf("got %q with %d requests", a.Outcome, a.Visits.Total)
	}
	if a := Analyze(Input{}); a.Outcome != OutcomeThin {
		t.Fatalf("empty input: got %q", a.Outcome)
	}
}

func TestMultipleOfTheBusiestMinute(t *testing.T) {
	overload := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "checkout" && v > 15 {
			status = 503
		}
		return ms, status
	}
	in := newWorld(4, overload).input(10, 30, 20)
	in.BusiestRPS = 5
	a := Analyze(in)
	at := a.StepByID("checkout").BrokeAt
	if at == nil || at.Multiple < at.RPS/5-0.01 || at.Multiple > at.RPS/5+0.01 {
		t.Fatalf("multiple must be rps over the busiest minute, got %+v", at)
	}
	if h := a.Text[LangEnglish].Headline; !strings.Contains(h, "your busiest minute") {
		t.Errorf("headline should compare with the user's own traffic: %q", h)
	}
}

// TestRedirectsAreNoVisitors: the target has to answer every one, but nobody is another
// visitor for it. A crowd of a seventh, with six redirects each, was said to be 31 times
// the busiest minute, and a checkout that gives way at 23 times to have held.
func TestRedirectsAreNoVisitors(t *testing.T) {
	for name, server := range map[string]func(*rand.Rand, domain.ID, float64, bool) (float64, int){"held": healthy, "broke": overloaded(0.5)} {
		in := newWorld(4, server).input(10, 30, 20)
		in.BusiestRPS, in.VisitSeconds = 5, 60
		plain := Analyze(in)
		if strings.Contains(plain.Text[LangEnglish].Why, "redirect") || strings.Contains(plain.Text[LangKorean].Why, "리다이렉트") {
			t.Errorf("%s: there are none: %s", name, plain.Text[LangEnglish].Why)
		}
		for i := range in.Requests {
			in.Requests[i].More = 3
		}
		a := Analyze(in)
		same := func(what string, sent, visitors func(Load) float64, x, y Load) {
			if near := func(a, b float64) bool { return a > 0.99*b && a < 1.01*b }; !near(sent(x), 4*sent(y)) || !near(visitors(x), visitors(y)) {
				t.Errorf("%s, %s: %+v with three redirects each, %+v without", name, what, x, y)
			}
		}
		rps := func(l Load) float64 { return l.RPS }
		same("multiple", rps, func(l Load) float64 { return l.Multiple }, a.Peak, plain.Peak)
		same("people", rps, func(l Load) float64 { return l.People }, a.Peak, plain.Peak)
		en, ko := a.Text[LangEnglish].Why, a.Text[LangKorean].Why
		if name == "held" && (!strings.Contains(en, "75% of the requests only followed a redirect") || !strings.Contains(ko, "요청의 75%는 리다이렉트를 따라간 거라")) {
			t.Errorf("fewer visitors came, and nobody says so: %s %s", en, ko)
		}
		if name == "broke" && (!strings.Contains(en, "requests/s on, redirects included, ") || !strings.Contains(ko, "리다이렉트까지 초당 ")) {
			t.Errorf("%s %s", en, ko)
		}
	}
}

func TestLoadCurveMeasuresWhatArrived(t *testing.T) {
	// 10 requests/s for 10 s, each visit one 500 ms request: 10 rps, 5 visitors.
	t0 := time.Unix(1_800_000_000, 0)
	var reqs []Request
	for i := 0; i < 100; i++ {
		start := t0.Add(time.Duration(i) * 100 * time.Millisecond)
		reqs = append(reqs, Request{Step: "a", Phase: Crowd, End: start.Add(500 * time.Millisecond), LatencyMs: 500, Status: 200, Session: fmt.Sprint(i)})
	}
	c := newLoadCurve(Input{Requests: reqs})
	l := c.window(5)
	if l.RPS < 9.5 || l.RPS > 10.5 || l.Visitors < 4.5 || l.Visitors > 5.5 {
		t.Errorf("load at second 5 = %+v, want about 10 rps and 5 visitors", l)
	}
	if c.peak.RPS > 11.5 {
		t.Errorf("peak %v must not exceed what was sent", c.peak.RPS)
	}
}

func TestLevelsShowWhereTheClimbWentWrong(t *testing.T) {
	overload := func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "cart" && v > 15 && rng.Float64() < 0.5 {
			status = 503
		}
		return ms, status
	}
	in := newWorld(6, overload).input(10, 30, 0) // 40 s; the crowd passes 15 visitors/s halfway
	in.CrowdSeconds = 40
	a := Analyze(in)
	cart := a.StepByID("cart")
	if len(a.Levels) != loadLevels || len(cart.Levels) != loadLevels {
		t.Fatalf("%d levels, %d for the cart, want %d", len(a.Levels), len(cart.Levels), loadLevels)
	}
	calls, failed := 0, 0
	for i, l := range cart.Levels {
		calls, failed = calls+l.Calls, failed+l.Failed
		if early := i < loadLevels/2; early && l.Failed > 0 || !early && l.Failed == 0 {
			t.Errorf("level %d (%.0f requests/s): %d of %d failed", i, a.Levels[i].RPS, l.Failed, l.Calls)
		}
		if i > 1 && a.Levels[i].RPS <= a.Levels[i-2].RPS {
			t.Errorf("the load climbs, but level %d has %.1f requests/s after %.1f", i, a.Levels[i].RPS, a.Levels[i-2].RPS)
		}
	}
	if calls != cart.Crowd.Calls || failed != cart.Crowd.Failed {
		t.Errorf("the levels hold %d requests and %d failures, the step %d and %d", calls, failed, cart.Crowd.Calls, cart.Crowd.Failed)
	}

	// Seen while the run is going on, the rest of the climb is still ahead.
	in.CrowdSeconds = 80
	a = Analyze(in)
	if l := a.Levels; l[4].RPS == 0 || l[6].RPS != 0 || a.StepByID("cart").Levels[6].Calls != 0 {
		t.Errorf("halfway through, got %+v", l)
	}
}

func TestFailuresTellWhatToLookFor(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	w := &stepWork{limit: 300}
	add := func(second int, status int, ms float64, url, answer string) {
		end := t0.Add(time.Duration(second)*time.Second + time.Duration(ms)*time.Millisecond)
		w.crowd = append(w.crowd, Request{Step: "a", Phase: Crowd, End: end, LatencyMs: ms, Status: status, Failed: status >= 400, URL: url, Session: fmt.Sprint("s", second), Answer: answer})
	}
	add(1, 200, 10, "/items/1", "")
	add(2, 404, 10, "/items/57", "item 57 is gone")
	add(3, 503, 20, "/items/2", "pool exhausted")
	add(4, 503, 20, "/items/3", "pool exhausted")
	add(5, 200, 400, "/items/4", "")
	add(6, 200, 900, "/items/5", "")
	add(7, 503, 20, "/items/6", "pool exhausted")
	add(8, 404, 10, "/items/9", "item 9 is gone")

	got := w.failures()
	want := []Failure{
		{Count: 3, Status: 503, Answer: "pool exhausted", At: t0.Add(3 * time.Second), LatencyMs: 20, URL: "/items/2", Session: "s3"},
		{Count: 2, Status: 404, Answer: "item 57 is gone", At: t0.Add(2 * time.Second), LatencyMs: 10, URL: "/items/57", Session: "s2"},
		{Count: 2, Status: 200, Slow: true, At: t0.Add(6 * time.Second), LatencyMs: 900, URL: "/items/5", Session: "s6"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}

	for i := range 20 {
		add(10+i, 500+i, 10, "/", "")
	}
	if n := len(w.failures()); n != maxFailures {
		t.Errorf("%d kinds are kept, want %d", n, maxFailures)
	}
}

// A queue that only grows makes visitors wait first and give up later. Neither "failed"
// nor "slow" says that alone, and no error in the server's log tells of it.
func TestAQueueIsSaidInWaitingAndGivingUp(t *testing.T) {
	w := newWorld(4, func(r *rand.Rand, s domain.ID, v float64, a bool) (float64, int) {
		ms, st := healthy(r, s, v, a)
		if s == "checkout" && v > 12 {
			return 2000 + 1000*r.Float64(), st
		}
		return ms, st
	})
	in := w.input(10, 30, 40)
	late := 0
	for i := range in.Requests {
		r := &in.Requests[i]
		if r.Step != "checkout" || r.LatencyMs < 2000 {
			continue
		}
		if late++; late%5 >= 2 {
			r.LatencyMs, r.Status, r.Failed, r.Class = 10_000, 0, true, obs.TimeoutClass
		}
	}
	a := Analyze(in)
	if a.Outcome != OutcomeBroke || a.Step != "checkout" {
		t.Fatalf("got %q: %s", a.Outcome, a.Text[LangEnglish].Headline)
	}
	for lang, want := range map[string][]string{
		LangEnglish: {"failed (mostly timeouts) or took over", "Find what POST /checkout waits for"},
		LangKorean:  {"실패하거나(주로 시간 초과)", "넘게 걸렸어요", "무엇을 기다리는지 찾아보세요"},
	} {
		said := a.Text[lang].Why + " " + strings.Join(a.Text[lang].Next, " ")
		for _, w := range want {
			if !strings.Contains(said, w) {
				t.Errorf("%q is missing in %q", w, said)
			}
		}
	}
}

func TestWordingExistsInBothLanguages(t *testing.T) {
	// Every phrase must be translated: no English sentence may leak into the
	// Korean text and no placeholder may survive.
	worlds := map[string]func(*rand.Rand, domain.ID, float64, bool) (float64, int){
		"held": healthy,
		"load": func(r *rand.Rand, s domain.ID, v float64, a bool) (float64, int) {
			ms, st := healthy(r, s, v, a)
			if s == "checkout" && v > 15 {
				st = 503
			}
			return ms, st
		},
		"bug": func(r *rand.Rand, s domain.ID, v float64, a bool) (float64, int) {
			ms, st := healthy(r, s, v, a)
			if s == "cart" && r.Float64() < 0.1 {
				st = 500
			}
			return ms, st
		},
	}
	for name, f := range worlds {
		a := newWorld(9, f).run(10, 30, 40)
		en, ko := a.Text[LangEnglish], a.Text[LangKorean]
		for _, s := range append([]string{en.Headline, en.Why}, en.Next...) {
			if strings.ContainsAny(s, "가나다라마바사아자차카타파하요") || strings.Contains(s, "%!") || s == "" {
				t.Errorf("%s: bad English text %q", name, s)
			}
		}
		for _, s := range append([]string{ko.Headline, ko.Why}, ko.Next...) {
			if !strings.Contains(s, "요") || strings.Contains(s, "%!") || strings.Contains(s, "니다") {
				t.Errorf("%s: Korean text should be plain 해요체, got %q", name, s)
			}
		}
		if len(en.Steps) != len(a.Steps) || len(ko.Steps) != len(a.Steps) {
			t.Errorf("%s: every step needs a phrase", name)
		}
		if _, err := json.Marshal(a); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		t.Logf("%s\n  en: %s %s\n  ko: %s %s", name, en.Headline, en.Why, ko.Headline, ko.Why)
	}
}
