package verdict

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// outage is something that happens to a server for a while whatever the load: a garbage
// collection, a restart, a backup.
type outage struct {
	from, to float64 // seconds since the crowd came
	// fails is the share of the requests that get an error then. With 0 all of them wait
	// until it is over.
	fails float64
	step  domain.ID // the only step it hits, "" for all
}

func (o outage) hit(rng *rand.Rand, reqs []Request, came time.Time) {
	over := came.Add(time.Duration(o.to * float64(time.Second)))
	for i := range reqs {
		r := &reqs[i]
		at := r.start()
		if s := at.Sub(came).Seconds(); r.Phase != Crowd || s < o.from || s >= o.to || o.step != "" && r.Step != o.step {
			continue
		}
		if o.fails == 0 {
			r.LatencyMs += float64(over.Sub(at)) / float64(time.Millisecond)
			r.End = at.Add(time.Duration(r.LatencyMs * float64(time.Millisecond)))
		} else if rng.Float64() < o.fails {
			r.Status, r.Failed = 503, true
		}
	}
}

// TestAPauseIsNoBreak: one garbage collection of three seconds was enough to read "it is
// the load, not a bug" about a server that then took the same load for half a minute.
func TestAPauseIsNoBreak(t *testing.T) {
	const runs = 30
	for _, long := range []float64{1, 2, 3, 5} {
		for _, fails := range []float64{0, 0.5, 1} {
			for _, step := range []domain.ID{"", "product"} {
				t.Run(fmt.Sprintf("%v s, %v fail, step %q", long, fails, step), func(t *testing.T) {
					t.Parallel()
					held, told, last := 0, 0, ""
					for seed := int64(0); seed < runs; seed++ {
						w := newWorld(seed, healthy)
						w.hold = 20
						from := 3 + rand.New(rand.NewSource(seed)).Float64()*(60-3-long-3)
						w.outage = &outage{from: from, to: from + long, fails: fails, step: step}
						a := w.settle(5, 30, 40)
						if a.Outcome == OutcomeHeld && len(Findings("r", &a, obs.Stats{}, nil)) == 0 {
							held++
						} else {
							last = fmt.Sprintf("seed %d, second %.0f: %s %s", seed, from, a.Outcome, a.Text[LangEnglish].Headline)
						}
						if why := a.Text[LangEnglish].Why; strings.Contains(why, "and then coped with the same load") {
							told++
						}
					}
					if held < runs-1 {
						t.Errorf("held in %d of %d runs; %s", held, runs, last)
					}
					if long >= 2 && step == "" && told < runs*9/10 {
						t.Errorf("only %d of %d runs said a word about it", told, runs)
					}
				})
			}
		}
	}
}

func TestAPauseIsTold(t *testing.T) {
	w := newWorld(1, healthy)
	w.hold = 20
	w.outage = &outage{from: 30, to: 33, fails: 1}
	a := w.settle(5, 30, 40)
	en, ko := a.Text[LangEnglish], a.Text[LangKorean]
	// Who got an error at the first step says nothing about the ones behind it.
	for _, want := range []string{"GET /browse and 1 more step went wrong for about 3 seconds (", " requests in that time) and then coped", "So it was a pause and not too much load"} {
		if !strings.Contains(en.Why, want) {
			t.Errorf("%q says nothing of %q", en.Why, want)
		}
	}
	if !strings.Contains(ko.Why, "GET /browse 단계와 다른 1단계에서 3초쯤 문제가 생겼다가(그 사이의 요청 ") {
		t.Errorf("in Korean: %q", ko.Why)
	}
	if got := en.Steps["browse"]; got != "went wrong for about 3 seconds only" {
		t.Errorf("next to the step: %q", got)
	}

	// The run is over before anybody can see it pass, but it had stood the load for long.
	w = newWorld(1, healthy)
	w.hold = 20
	w.outage = &outage{from: 58, to: 70, fails: 1}
	a = w.run(5, 30, 10)
	if why := a.Text[LangEnglish].Why; a.Outcome != OutcomeHeld || !a.Undecided() ||
		!strings.Contains(why, "In the last 2 seconds of the crowd ") || !strings.Contains(why, "The same load had been fine for 17 seconds before") {
		t.Errorf("at the very end: %s, undecided %v: %s", a.Outcome, a.Undecided(), why)
	}
	if a.Settled(60) {
		t.Error("nothing is settled then")
	}
}

// TestALongOutageIsToldForWhatItWas: ten seconds of errors matter, but too much load it
// can't have been when the server takes more of it afterwards.
func TestALongOutageIsToldForWhatItWas(t *testing.T) {
	t.Parallel()
	const runs = 40
	right := 0
	for seed := int64(0); seed < runs; seed++ {
		w := newWorld(seed, healthy)
		w.hold = 20
		w.outage = &outage{from: 20, to: 32, fails: 0.9}
		a := w.settle(5, 30, 40)
		st := a.StepByID(a.Step)
		if a.Outcome == OutcomeBroke && st.Cause == CauseUnclear && st.Passed > 9 && st.Passed < 13 && !a.Settled(60) {
			right++
		} else {
			t.Logf("seed %d: %s %s", seed, a.Outcome, a.Text[LangEnglish].Headline)
			continue
		}
		en, ko := a.Text[LangEnglish], a.Text[LangKorean]
		if !strings.Contains(en.Headline, " broke") || !strings.Contains(en.Headline, " seconds, at about ") || !strings.Contains(en.Why, "After that it coped with just as much load") ||
			!strings.Contains(en.Next[0], "what happened in those seconds") || !strings.Contains(ko.Headline, "초 동안 ") || !strings.Contains(ko.Why, "그 뒤로는 같은 부하를 잘 버텼어요") {
			t.Fatalf("seed %d: %+v %+v", seed, en, ko)
		}
	}
	if right < runs*9/10 {
		t.Errorf("only %d of %d runs told it for what it was", right, runs)
	}
}

// TestAServerThatNeverComesBack: it went down for good in the last second. That is no
// stumble, however long it had stood the load.
func TestAServerThatNeverComesBack(t *testing.T) {
	for _, tried := range []bool{true, false} {
		for seed := int64(0); seed < 20; seed++ {
			w := newWorld(seed, healthy)
			w.hold = 20
			w.outage = &outage{from: 58.7, to: 99, fails: 1}
			in := w.input(5, 30, 0)
			in.NeverBack = true
			at := in.Requests[len(in.Requests)-1].End
			for i := 0; tried && i < 5; i++ {
				at = at.Add(time.Second)
				in.Requests = append(in.Requests, Request{Step: "browse", Phase: Replay, End: at, Class: obs.TransportClass, Failed: true, Session: fmt.Sprint("again", i)})
			}
			a := Analyze(in)
			if a.Outcome != OutcomeBroke || a.StepByID("browse").State != StateBroken {
				t.Fatalf("seed %d, tried again %v: %s %s", seed, tried, a.Outcome, a.Text[LangEnglish].Headline)
			}
			// Those behind the first step count as well. Nobody got to them any more, and what
			// they did before the crowd came is no reason to say that they are fine alone.
			for _, s := range a.broken() {
				why := in.brokeWhy(LangEnglish, a, s)
				if s.Cause != CauseLasting || strings.Contains(why, "not a bug") || s.After.Calls == 0 && !strings.Contains(why, "not even a single visitor gets this far, so the server hasn't recovered") {
					t.Errorf("seed %d, tried again %v: %s is %q: %s", seed, tried, s.ID, s.Cause, why)
				}
			}
		}
	}
	// Called off because nothing worked any more: nobody can say that it would have passed.
	w := newWorld(3, healthy)
	w.hold = 20
	w.outage = &outage{from: 53, to: 99, fails: 1}
	in := w.input(5, 30, 10)
	in.StoppedEarly = true
	if a := Analyze(in); a.Outcome != OutcomeBroke {
		t.Errorf("%s: %s", a.Outcome, a.Text[LangEnglish].Headline)
	}
}

// TestStoppedAtTheFirstSightOfTrouble: whoever watches a run stops it when it starts to
// fail. That is too soon to say that it broke, and no bug that shows now and then.
func TestStoppedAtTheFirstSightOfTrouble(t *testing.T) {
	for _, c := range []struct {
		after float64 // seconds from the first error to the stop
		want  Outcome
	}{{1, OutcomeStopped}, {3, OutcomeBroke}} {
		w := newWorld(3, healthy)
		w.outage = &outage{from: 25, to: 99, fails: 1}
		in := w.input(5, 30, 0)
		came := time.Time{}
		for _, r := range in.Requests {
			if r.Phase == Crowd && (came.IsZero() || r.start().Before(came)) {
				came = r.start()
			}
		}
		in.CutShort = true
		in.Requests = slices.DeleteFunc(in.Requests, func(r Request) bool { return r.End.Sub(came).Seconds() > 25+c.after })
		a := Analyze(in)
		en, ko := a.Text[LangEnglish], a.Text[LangKorean]
		if a.Outcome != c.want {
			t.Errorf("stopped %v s after the first error: %s: %s", c.after, a.Outcome, en.Headline)
		}
		if c.want == OutcomeStopped && (!strings.Contains(en.Why, "When you stopped, GET /browse") || !strings.Contains(en.Why, "had just begun to go wrong (") ||
			!strings.Contains(ko.Why, "멈추기 직전에 GET /browse") || en.Steps["browse"] != "began to go wrong when you stopped") {
			t.Errorf("%s %s %q", en.Why, ko.Why, en.Steps["browse"])
		}
	}
}

// TestSettled: a bug that visitors meet from the start says nothing about what the server
// can take, so it is no reason to stop.
func TestSettled(t *testing.T) {
	bug := newWorld(1, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "cart" && rng.Float64() < 0.4 {
			status = 500
		}
		return ms, status
	}).run(10, 30, 0)
	if bug.Settled(60) {
		t.Errorf("a plain bug settles nothing: %+v", bug.StepByID("cart"))
	}
	broke := newWorld(1, overloaded(0.6)).run(10, 30, 0)
	at := broke.StepByID("checkout").BrokeAt.Second
	if broke.Settled(at+enduring-1) || !broke.Settled(at+enduring+1) {
		t.Errorf("it broke at second %.0f; settled one second before %v, after %v", at, broke.Settled(at+enduring-1), broke.Settled(at+enduring+1))
	}
}

// TestABugDoesNotHideHowFarItGot: "has a bug" as the only answer leaves out what the run
// was made for.
func TestABugDoesNotHideHowFarItGot(t *testing.T) {
	flaky := func(share float64, alone bool) Analysis {
		return newWorld(4, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, v, after)
			if s == "cart" && (alone || v > 0) && rng.Float64() < share {
				status = 500
			}
			return ms, status
		}).settle(10, 30, 60)
	}
	a := flaky(0.2, true)
	if h := a.Text[LangEnglish].Headline; a.Outcome != OutcomeBug || !strings.HasPrefix(h, "Nothing broke up to ") || !strings.HasSuffix(h, " requests/s, but POST /cart has a bug.") {
		t.Errorf("%s: %s", a.Outcome, h)
	}
	if h := a.Text[LangKorean].Headline; !strings.HasPrefix(h, "초당 ") || !strings.HasSuffix(h, "건까지 부하로 무너진 단계는 없어요. 대신 POST /cart 단계에 버그가 있어요.") {
		t.Errorf("%s", h)
	}
	// One in 33: too rarely to call it broken, too often to call it nothing, and nobody
	// knows yet whether it takes a crowd.
	rare := func(seed int64) Analysis {
		return newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, v, after)
			if s == "cart" && rng.Float64() < 0.03 {
				status = 500
			}
			return ms, status
		}).run(5, 30, 0)
	}
	seen := false
	for seed := int64(0); seed < 40 && !seen; seed++ {
		if a = rare(seed); a.StepByID("cart").Cause != CauseUnclear || a.Outcome != OutcomeBug {
			continue
		}
		seen = true
		en, ko := a.Text[LangEnglish], a.Text[LangKorean]
		if !strings.Contains(en.Headline, ", but POST /cart fails about 1 in ") || strings.Contains(en.Headline, "busy") || !strings.Contains(en.Why, "whether load or a bug causes it") {
			t.Errorf("%s %s", en.Headline, en.Why)
		}
		if !strings.Contains(ko.Headline, "대신 POST /cart 단계가 ") || !strings.HasSuffix(ko.Headline, "번에 1번꼴로 실패해요.") || strings.Contains(ko.Steps["cart"], "붐비면") {
			t.Errorf("%s %s", ko.Headline, ko.Steps["cart"])
		}
		if got := problems(Findings("r", &a, obs.Stats{}, nil)); !slices.Equal(got, []string{"fails/cart"}) {
			t.Errorf("the gates have to know it, too: %v", got)
		}
	}
	if !seen {
		t.Error("no run met the rare failure without explaining it")
	}
}

// TestHeldMeansNothingToFix: the answer said "It held", and the command ended with the
// code for "there is a problem".
func TestHeldMeansNothingToFix(t *testing.T) {
	t.Parallel()
	for seed := int64(0); seed < 200; seed++ {
		share := float64(seed%8) / 100
		a := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, v, after)
			if s == "cart" && rng.Float64() < share {
				status = 500
			}
			return ms, status
		}).settle(5, 30, 40)
		fs := Findings("r", &a, obs.Stats{}, nil)
		if a.Outcome == OutcomeHeld && len(fs) > 0 || a.Outcome != OutcomeHeld && len(fs) == 0 {
			t.Fatalf("seed %d: %s with %v", seed, a.Outcome, problems(fs))
		}
	}
}

// TestTooFewForEveryStep: a climb of five seconds through a journey of 25 steps. Each of
// them was "too few to judge", and the answer was "It held".
func TestTooFewForEveryStep(t *testing.T) {
	t.Parallel()
	for seed := int64(1); seed <= 20; seed++ {
		a := newWorld(seed, healthy).run(10, 0.7, 0)
		most := 0
		for _, s := range a.Steps {
			most = max(most, s.Crowd.Calls)
		}
		want := OutcomeThin
		if most >= thinCalls {
			want = OutcomeHeld
		}
		if a.Outcome != want {
			t.Errorf("seed %d: %s with %d requests to the busiest step", seed, a.Outcome, most)
		}
		if en, ko := a.Text[LangEnglish].Why, a.Text[LangKorean].Why; want == OutcomeThin &&
			(!strings.Contains(en, fmt.Sprintf("no step got more than %d request", most)) || !strings.Contains(ko, fmt.Sprintf("요청이 %d건 넘게 가지 않았어요", most))) {
			t.Errorf("seed %d: %s %s", seed, en, ko)
		}
	}
}

// TestAStepNobodyGotTo: a long journey and a short run. The last step was tried nine
// times, and the answer was "It held".
func TestAStepNobodyGotTo(t *testing.T) {
	w := newWorld(2, healthy)
	in := w.input(5, 30, 0)
	left := 9
	in.Requests = slices.DeleteFunc(in.Requests, func(r Request) bool {
		if r.Step != "checkout" || r.Phase != Crowd {
			return false
		}
		left--
		return left < 0
	})
	in.Steps = slices.Clone(in.Steps)
	for i := range in.Steps {
		in.Steps[i].PerVisit = []float64{1, 0.6, 0.36, 0.22}[i]
	}
	a := Analyze(in)
	en, ko := a.Text[LangEnglish], a.Text[LangKorean]
	if a.Outcome != OutcomeThin || en.Headline != "Too few visitors got to POST /checkout to tell whether it holds." || !strings.Contains(en.Why, "but only 9 requests came to POST /checkout") {
		t.Errorf("%s: %s %s", a.Outcome, en.Headline, en.Why)
	}
	if ko.Headline != "POST /checkout 단계까지 간 방문자가 너무 적어서 버티는지 알 수 없어요." {
		t.Errorf("in Korean: %s", ko.Headline)
	}
	// Few people get there in real life, too. More time would hardly change it.
	in.Steps[3].PerVisit = 0.02
	if a = Analyze(in); a.Outcome != OutcomeHeld || !strings.Contains(a.Text[LangEnglish].Why, "Too few visitors came to POST /checkout to say anything about it.") {
		t.Errorf("%s: %s", a.Outcome, a.Text[LangEnglish].Why)
	}
	// And when the journey never leads there, waiting for more is no use at all.
	in.Steps[3].PerVisit = 0
	in.Requests = slices.DeleteFunc(slices.Clone(in.Requests), func(r Request) bool { return r.Step == "checkout" })
	if a = Analyze(in); a.Outcome != OutcomeHeld || !strings.Contains(a.Text[LangEnglish].Why, "Nobody came to POST /checkout, so there is nothing to say about it.") ||
		!strings.Contains(a.Text[LangKorean].Why, "POST /checkout 단계에는 아무도 가지 않아서 판단할 것이 없어요.") {
		t.Errorf("%s: %s %s", a.Outcome, a.Text[LangEnglish].Why, a.Text[LangKorean].Why)
	}

	// Three lone visitors had been there, each after an error. "No visitor got this far", said
	// the answer.
	in.Requests, in.CrowdSent = slices.DeleteFunc(slices.Clone(in.Requests), func(r Request) bool { return r.Phase != Alone }), false
	at := in.Requests[len(in.Requests)-1].End
	for i := range 3 {
		visit := fmt.Sprintf("late%d", i)
		in.Requests = append(in.Requests,
			Request{Step: "cart", Session: visit, Phase: Alone, End: at.Add(time.Second), LatencyMs: 5, Status: 500, Failed: true},
			Request{Step: "checkout", Session: visit, Phase: Alone, End: at.Add(2 * time.Second), LatencyMs: 5, Status: 200})
	}
	a = Analyze(in)
	if st := a.StepByID("checkout"); st.State != StateThin || st.Skipped != 3 || a.stepPhrase(LangKorean, *st) != "앞에서 막힌 방문이 많아 판단하기 일러요" {
		t.Errorf("%s, %d left out: %s", st.State, st.Skipped, a.stepPhrase(LangKorean, *st))
	}
}

// TestAStepThatCouldNotBeSent: a value that no step gives kept a step from being sent at
// all, and the answer was "It held. 0 of 0 visits went through".
func TestAStepThatCouldNotBeSent(t *testing.T) {
	w := newWorld(2, healthy)
	in := w.input(5, 30, 0)
	for i := range in.Requests {
		if r := &in.Requests[i]; r.Step == "checkout" {
			r.NotSent, r.Failed, r.Status, r.Class = true, true, 0, obs.UnpreparedClass
		}
	}
	in.Steps = slices.Clone(in.Steps)
	in.Steps[3].PerVisit = 0.22
	a := Analyze(in)
	en, ko := a.Text[LangEnglish], a.Text[LangKorean]
	if a.Outcome != OutcomeThin || !strings.Contains(en.Why, "POST /checkout could not be sent ") || !strings.Contains(en.Next[0], "where the values of POST /checkout come from") {
		t.Errorf("%s: %+v", a.Outcome, en)
	}
	if !strings.Contains(ko.Why, "필요한 값을 앞에서 준 단계가 없었어요") {
		t.Errorf("in Korean: %s", ko.Why)
	}
	// All of them: nothing was tested, and the server is not to blame.
	for i := range in.Requests {
		r := &in.Requests[i]
		r.NotSent, r.Failed, r.Status, r.Class = true, true, 0, obs.UnpreparedClass
	}
	if a = Analyze(in); a.Outcome != OutcomeThin || !strings.HasSuffix(a.Text[LangEnglish].Headline, " could not be sent, so nothing was tested.") {
		t.Errorf("%s: %s", a.Outcome, a.Text[LangEnglish].Headline)
	}
	// Missing because the step that gives it had failed: that failure is the news.
	w = newWorld(2, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		if s == "cart" && v > 15 {
			return 5, 503
		}
		return healthy(rng, s, v, after)
	})
	in = w.input(5, 30, 0)
	failed := make(map[string]bool)
	for i := range in.Requests {
		r := &in.Requests[i]
		if r.Step == "checkout" && failed[r.Session] {
			r.NotSent, r.Failed, r.Status, r.Class = true, true, 0, obs.UnpreparedClass
		}
		failed[r.Session] = failed[r.Session] || r.Failed
	}
	if a = Analyze(in); a.Outcome != OutcomeBroke || a.Step != "cart" || strings.Contains(a.Text[LangEnglish].Why, "could not be sent") {
		t.Errorf("%s at %s: %s", a.Outcome, a.Step, a.Text[LangEnglish].Why)
	}
}

// TestWhatToFixFirst: each reason why no load was sent has its own way out.
func TestWhatToFixFirst(t *testing.T) {
	alone := func(visits int, answer func(step domain.ID) (status int, class string)) Input {
		w := newWorld(1, healthy)
		in := Input{Target: "http://shop", Steps: w.steps}
		at := w.t0
		for v := 0; v < visits; v++ {
			for _, s := range w.steps {
				at = at.Add(time.Second)
				status, class := answer(s.ID)
				in.Requests = append(in.Requests, Request{Step: s.ID, Phase: Alone, End: at, LatencyMs: 5, Status: status, Class: class,
					Failed: status >= 400 || class != "", Session: fmt.Sprint("v", v), Visitor: int64(v + 1)})
			}
		}
		return in
	}
	only := func(step domain.ID, status int, class string) func(domain.ID) (int, string) {
		return func(s domain.ID) (int, string) {
			if s == step {
				return status, class
			}
			return 200, ""
		}
	}
	all := func(status int, class string) func(domain.ID) (int, string) {
		return func(domain.ID) (int, string) { return status, class }
	}
	signedIn := func(in Input) Input { in.SignedIn = true; return in }
	alike := func(in Input) Input { in.Alike = true; return in }
	cart := func(step StepInfo, in Input) Input {
		at := slices.IndexFunc(in.Steps, func(s StepInfo) bool { return s.ID == "cart" })
		in.Steps = slices.Clone(in.Steps)
		in.Steps[at].Login, in.Steps[at].Empty = step.Login, step.Empty
		return in
	}
	login, blank := StepInfo{Login: true}, StepInfo{Login: true, Empty: true}
	for _, c := range []struct {
		name     string
		in       Input
		fix      Fix
		headline string
		why      string
	}{
		{"401", alone(3, only("cart", 401, "")), FixLogin, "POST /cart doesn't work even for one visitor", "wants a signed-in visitor"},
		{"401 with a login", signedIn(alone(3, only("cart", 401, ""))), FixLogin, "POST /cart doesn't work even for one visitor", "the login that the visitors come with is not accepted"},
		{"the login page", alone(3, only("cart", 200, obs.LoginClass)), FixLogin, "POST /cart doesn't work even for one visitor", "The server sent it to the login page every time: this step wants a signed-in visitor"},
		{"the login page with a login", signedIn(alone(3, only("cart", 200, obs.LoginClass))), FixLogin, "POST /cart doesn't work even for one visitor", "to the login page every time: the login that the visitors come with is not accepted"},
		{"a login from a log", cart(blank, alone(3, only("cart", 401, ""))), FixRequest, "POST /cart doesn't work even for one visitor", "It answered 401 every time. This login is sent empty"},
		{"a login from a log, and a login page", cart(blank, alone(3, only("cart", 200, obs.LoginClass))), FixRequest, "POST /cart doesn't work even for one visitor", "The server sent it back to the login page every time. This login is sent empty"},
		{"a login from a log that runs into an error", cart(blank, alone(3, only("cart", 500, ""))), FixRequest, "POST /cart doesn't work even for one visitor", "It answered 500 every time. This login is sent empty"},
		{"a wrong password", cart(login, alone(3, only("cart", 401, ""))), FixRequest, "POST /cart doesn't work even for one visitor", "the server doesn't accept this login"},
		{"a wrong password, and a login page", cart(login, signedIn(alone(3, only("cart", 200, obs.LoginClass)))), FixRequest, "POST /cart doesn't work even for one visitor", "sent every login back to the login page"},
		{"no body, and an error", cart(StepInfo{Empty: true}, alone(3, only("cart", 500, ""))), FixRequest, "POST /cart doesn't work even for one visitor", "maybe because the request has no body"},
		{"one path is wrong", alone(3, only("cart", 404, "")), FixRequest, "POST /cart doesn't work even for one visitor", "this path doesn't exist on this server"},
		{"all paths are wrong", alone(3, all(404, "")), FixAddress, "Nothing of this journey exists at http://shop", "another server than the one the journey belongs to"},
		{"the same page everywhere", alike(alone(3, all(200, ""))), FixAddress, "Every step got the very same page", "sends its one page for every address"},
		{"the same page, but nothing can be written", alike(alone(3, only("cart", 404, ""))), FixAddress, "Every step got the very same page", ""},
		{"a body it does not like", alone(3, only("cart", 422, "")), FixRequest, "POST /cart doesn't work even for one visitor", "doesn't accept what this step sends"},
		{"an error of the server", alone(3, only("cart", 500, "")), FixServer, "POST /cart doesn't work even for one visitor", "a bug you can fix without any load test"},
		{"no answer", alone(3, only("cart", 0, obs.TimeoutClass)), FixServer, "POST /cart doesn't work even for one visitor", "No answer came in time"},
	} {
		a := Analyze(c.in)
		en := a.Text[LangEnglish]
		if a.Outcome != OutcomeBlocked || a.Fix != c.fix || !strings.HasPrefix(en.Headline, c.headline) || !strings.Contains(en.Why, c.why) {
			t.Errorf("%s: %s, fix %q: %s %s", c.name, a.Outcome, a.Fix, en.Headline, en.Why)
		}
		if len(en.Next) != 1 || len(a.Text[LangKorean].Next) != 1 {
			t.Errorf("%s: one thing to do first, got %q and %q", c.name, en.Next, a.Text[LangKorean].Next)
		}
	}
	// Whoever comes with a login doesn't have to sign in on the way.
	text := Analyze(cart(blank, signedIn(alone(3, only("cart", 401, ""))))).Text
	if en, ko := text[LangEnglish].Next[0], text[LangKorean].Next[0]; !strings.Contains(en, "so leave this step out") || !strings.Contains(ko, "이 단계는 빼세요") {
		t.Errorf("%s %s", en, ko)
	}
	// When the load is sent all the same nothing is blocked. The step is refused as before.
	for status, want := range map[int]Fix{404: FixRequest, 401: FixLogin, 500: ""} {
		in := alone(3, only("cart", status, ""))
		in.CrowdSent = true
		if a := Analyze(in); a.Outcome != OutcomeBug || a.Fix != want {
			t.Errorf("%d: %s, fix %q", status, a.Outcome, a.Fix)
		}
	}
}
