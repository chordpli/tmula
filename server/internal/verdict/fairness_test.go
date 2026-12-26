package verdict

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// These tests are about answers that used to be wrong because something was taken for
// the trouble of the crowd that was none of it.

// overloaded is a target whose checkout answers 503 to the given share of requests as
// soon as more than 15 visitors a second come.
func overloaded(share float64) func(*rand.Rand, domain.ID, float64, bool) (float64, int) {
	return func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "checkout" && v > 15 && rng.Float64() < share {
			status = 503
		}
		return ms, status
	}
}

// coldStart makes the first request to every step take most of a second.
func coldStart(answer func(*rand.Rand, domain.ID, float64, bool) (float64, int)) func(*rand.Rand, domain.ID, float64, bool) (float64, int) {
	warm := make(map[domain.ID]bool)
	return func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := answer(rng, s, v, after)
		if !warm[s] {
			warm[s] = true
			ms += 900
		}
		return ms, status
	}
}

func TestAColdStartDoesNotHideABreak(t *testing.T) {
	const runs = 40
	right := 0
	for seed := int64(0); seed < runs; seed++ {
		a := newWorld(seed, coldStart(overloaded(0.3))).settle(5, 30, 60)
		if a.Outcome == OutcomeBroke && a.Step == "checkout" && a.StepByID("checkout").Cause == CauseLoad {
			right++
		}
		if n := a.StepByID("browse").Before.Slow; n > 0 {
			t.Fatalf("seed %d: the first request to a step pays for its cold caches, but was called slow", seed)
		}
	}
	if right < runs*9/10 {
		t.Errorf("checkout was blamed on the load in %d of %d runs", right, runs)
	}
}

// TestATotalCollapseIsTheLoad: the more of the crowd fails, the plainer it is that the
// crowd did it. When nearly everybody failed, those who then got through alone used to
// count as a sign that the run had used something up.
func TestATotalCollapseIsTheLoad(t *testing.T) {
	t.Parallel()
	const runs = 40
	for _, share := range []float64{0.95, 0.99, 1} {
		right := 0
		causes := map[Cause]int{}
		for seed := int64(0); seed < runs; seed++ {
			a := newWorld(seed, overloaded(share)).settle(5, 60, 60)
			st := a.StepByID("checkout")
			causes[st.Cause]++
			if a.Outcome == OutcomeBroke && a.Step == "checkout" && st.Cause == CauseLoad {
				right++
			}
		}
		if right < runs*95/100 {
			t.Errorf("%.0f%% fail in the crowd and nobody alone: blamed on the load in %d of %d runs: %v", 100*share, right, runs, causes)
		}
	}
}

func TestATargetThatStaysDownIsLastingDamageDespiteAHiccupBefore(t *testing.T) {
	calls := 0
	a := newWorld(5, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "checkout" && v == 0 && !after {
			if calls++; calls == 3 {
				ms += 700 // one lone visitor had to wait, for whatever reason
			}
		}
		if s == "checkout" && (v > 15 || after) {
			status = 503
		}
		return ms, status
	}).run(5, 30, 7)
	if st := a.StepByID("checkout"); st.Before.Slow != 1 || st.Cause != CauseLasting {
		t.Errorf("waiting once is not failing, so checkout worked before and is down now; got %q: %+v", st.Cause, st)
	}
}

func TestARefusedReplayProvesNothing(t *testing.T) {
	t.Parallel()
	// The order was taken although the answer was an error, so walking the visit again
	// is refused as a duplicate. That is not the error the crowd got.
	const runs = 40
	right := 0
	for seed := int64(0); seed < runs; seed++ {
		answer := overloaded(0.4)
		w := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := answer(rng, s, v, after)
			if s == "checkout" && after {
				status = 409
			}
			return ms, status
		})
		a := w.settle(10, 30, 60)
		st := a.StepByID("checkout")
		switch {
		case a.Outcome == OutcomeBroke && st.Cause == CauseLoad:
			right++
		case st.Cause != CauseUnclear:
			t.Fatalf("seed %d: got %q from replays that were refused for another reason", seed, st.Cause)
		}
		if st.Alone.Calls != st.Before.Calls || st.Alone.Bad != 0 {
			t.Fatalf("seed %d: refused replays count for nothing, got %+v", seed, st.Alone)
		}
		if a.Outcome == OutcomeBroke && !strings.Contains(a.Text[LangEnglish].Why, "failed for another reason (409)") {
			t.Fatalf("seed %d: the numbers show failures alone, and nothing explains them: %q", seed, a.Text[LangEnglish].Why)
		}
	}
	if right < runs*9/10 {
		t.Errorf("checkout was blamed on the load in %d of %d runs", right, runs)
	}
}

func TestABugOfSomeVisitorsIsNeverLastingDamage(t *testing.T) {
	t.Parallel()
	// The visits walked again are the ones that failed. When it is always the same
	// visitors who fail, they fail again, and it looks as if the step never came back.
	for _, one := range []int64{3, 5, 12} {
		lasting := 0
		const runs = 60
		for seed := int64(0); seed < runs; seed++ {
			w := newWorld(seed, healthy)
			w.broken = func(s domain.ID, visitor int64) bool { return s == "cart" && (visitor*7919+seed)%one == 0 }
			if a := w.settle(5, 30, 40); a.StepByID("cart").Cause == CauseLasting {
				lasting++
			}
		}
		if lasting > 0 {
			t.Errorf("a bug that one visitor in %d always meets was called lasting damage in %d of %d runs", one, lasting, runs)
		}
	}
}

func TestStepsThatGiveWayTogetherAreNamedTogether(t *testing.T) {
	const runs = 40
	gives := func(cartAt, checkoutAt float64) func(*rand.Rand, domain.ID, float64, bool) (float64, int) {
		return func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, v, after)
			if (s == "cart" && v > cartAt || s == "checkout" && v > checkoutAt) && rng.Float64() < 0.4 {
				status = 503
			}
			return ms, status
		}
	}
	together, ordered, wrong := 0, 0, 0
	for seed := int64(0); seed < runs; seed++ {
		a := newWorld(seed, gives(15, 15)).run(10, 30, 20)
		if a.Outcome != OutcomeBroke {
			t.Fatalf("seed %d: got %q", seed, a.Outcome)
		}
		if len(a.With) == 1 {
			together++
			if h := a.Text[LangEnglish].Headline; !strings.Contains(h, "POST /cart and POST /checkout break together") && !strings.Contains(h, "POST /checkout and POST /cart break together") {
				t.Fatalf("seed %d: %q does not name both", seed, h)
			}
		}
		a = newWorld(seed, gives(12, 24)).run(10, 30, 20)
		switch {
		case a.Step == "checkout":
			wrong++
		case a.Outcome == OutcomeBroke && a.Step == "cart" && len(a.With) == 0:
			ordered++
		}
	}
	if together < runs*8/10 {
		t.Errorf("both give way at the same load, but only %d of %d runs said so", together, runs)
	}
	if ordered < runs*8/10 || wrong > 0 {
		t.Errorf("cart gives way at half the load of checkout: %d of %d runs said so, %d said the opposite", ordered, runs, wrong)
	}
}

// freeze makes the computer the run is played on stand still: whatever is under way
// waits until it goes on.
func freeze(in *Input, every, length time.Duration) {
	from, to := in.Requests[0].start(), in.Requests[len(in.Requests)-1].End
	for at := from.Add(every); at.Before(to); at = at.Add(every) {
		in.Stalls = append(in.Stalls, Stall{From: at, For: length})
	}
	for i := range in.Requests {
		r := &in.Requests[i]
		began := r.start()
		for _, s := range in.Stalls {
			goesOn := s.From.Add(s.For)
			if s.From.Before(r.End) && goesOn.After(began) {
				held := goesOn.Sub(began)
				if s.From.After(began) {
					held = s.For
				}
				r.End = r.End.Add(held)
				r.LatencyMs += float64(held) / float64(time.Millisecond)
			}
		}
	}
}

func TestABusyComputerIsNotHeldAgainstTheTarget(t *testing.T) {
	const runs = 20
	broke := 0
	for seed := int64(0); seed < runs; seed++ {
		in := newWorld(seed, healthy).input(5, 30, 0)
		freeze(&in, 1300*time.Millisecond, 400*time.Millisecond)
		blind := in
		blind.Stalls = nil
		if got := Analyze(blind).Outcome; got == OutcomeBroke || got == OutcomeBug {
			broke++
		}
		a := Analyze(in)
		if a.Outcome == OutcomeBroke || a.Outcome == OutcomeBug {
			t.Fatalf("seed %d: a healthy target was blamed for our own standstills: %s", seed, a.Text[LangEnglish].Headline)
		}
		if a.Stood == nil || a.Stood.Times != len(in.Stalls) {
			t.Fatalf("seed %d: the result must say that this computer stood still, got %+v", seed, a.Stood)
		}
		if a.Outcome == OutcomeUnsure {
			stalled := slices.IndexFunc(a.Steps, func(s Step) bool { return s.Stalled })
			if stalled < 0 || !strings.Contains(a.Text[LangEnglish].Why, a.Steps[stalled].Label) || a.Steps[stalled].BrokeAt != nil || a.Steps[stalled].Cause != CauseUnclear {
				t.Fatalf("seed %d: what cannot be told is about a step, got %q %+v", seed, a.Text[LangEnglish].Why, a.Steps)
			}
		}
	}
	if broke < runs/2 {
		t.Fatalf("without knowing about the standstills only %d of %d runs blame the target, so this proves nothing", broke, runs)
	}
}

// TestNothingGotSlowMeanwhile: a few requests failed while this computer stood still, and
// no step got slow. The sentence that names the slow ones had a hole then.
func TestNothingGotSlowMeanwhile(t *testing.T) {
	seen := 0
	for seed := range int64(60) {
		w := newWorld(seed, healthy)
		w.steps = w.steps[:2]
		in := w.input(5, 30, 10)
		freeze(&in, 1300*time.Millisecond, 400*time.Millisecond)
		for i, k := 100, 0; i < len(in.Requests) && k < 4; i++ {
			if r := &in.Requests[i]; r.Phase == Crowd && r.Step == w.steps[k%2].ID {
				r.Status, r.Failed = 500, true
				k++
			}
		}
		a := Analyze(in)
		if a.Outcome != OutcomeUnsure || slices.ContainsFunc(a.Steps, func(s Step) bool { return s.Stalled }) {
			continue
		}
		seen++
		if en, ko := a.Text[LangEnglish].Why, a.Text[LangKorean].Why; strings.Contains(en+ko, "  ") ||
			!strings.Contains(en, "Requests went wrong meanwhile") || !strings.Contains(ko, "그 사이에 잘못된 요청이 있었는데") {
			t.Errorf("seed %d: %s %s", seed, en, ko)
		}
	}
	if seen == 0 {
		t.Error("something got slow in every run, so this proves nothing")
	}
}

func TestABugIsABugHoweverBusyThisComputerIs(t *testing.T) {
	const runs = 20
	unsure := 0
	for seed := int64(0); seed < runs; seed++ {
		w := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, v, after)
			if s == "cart" && rng.Float64() < 0.4 {
				status = 500
			}
			return ms, status
		})
		in := w.input(10, 30, 20)
		freeze(&in, 1300*time.Millisecond, 400*time.Millisecond)
		a := Analyze(in)
		if a.Outcome != OutcomeBug || a.Step != "cart" {
			t.Fatalf("seed %d: cart fails for a lone visitor as well, got %q %q", seed, a.Outcome, a.Step)
		}
		for lang, want := range map[string]string{LangEnglish: "too busy to tell", LangKorean: "바빠서 알 수 없었어요"} {
			head := a.Text[lang].Headline
			if a.unsure != strings.Contains(head, want) || !strings.Contains(head, "POST /cart") {
				t.Fatalf("seed %d: unsure about the load is %v, but it says %q", seed, a.unsure, head)
			}
		}
		if a.unsure {
			unsure++
		}
	}
	if unsure == 0 {
		t.Error("no run was hidden by the standstills, so this proves nothing")
	}
}

func TestABusyComputerDoesNotHideWhatReallyBroke(t *testing.T) {
	for seed := int64(0); seed < 20; seed++ {
		w := newWorld(seed, overloaded(0.6))
		in := w.input(5, 30, 20)
		freeze(&in, 2*time.Second, 200*time.Millisecond)
		a := Analyze(in)
		if a.Outcome != OutcomeBroke || a.Step != "checkout" || a.StepByID("checkout").Cause != CauseLoad {
			t.Fatalf("seed %d: checkout answers 503 however busy this computer is, got %q %q: %s", seed, a.Outcome, a.Step, a.Text[LangEnglish].Why)
		}
		if !strings.Contains(a.Text[LangEnglish].Why, "This computer stood still for") {
			t.Fatalf("seed %d: the standstills are not mentioned: %q", seed, a.Text[LangEnglish].Why)
		}
	}
}

// TestWhoeverStandsStillCannotTime: a computer that stands still for a good part of a run is
// slow in between as well, and so is what else runs on it. Taking off the standstills was
// not enough then, and healthy servers were said to give way to the load. What is an error
// remains one.
func TestWhoeverStandsStillCannotTime(t *testing.T) {
	busy := func(status int) func(*rand.Rand, domain.ID, float64, bool) (float64, int) {
		return func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, ok := healthy(rng, s, v, after)
			if s != "cart" || v < 12 || rng.Float64() < 0.4 {
				return ms, ok
			}
			return ms + 700, status
		}
	}
	for _, c := range []struct {
		name          string
		status        int
		class         string
		every, length time.Duration
		want          Outcome
	}{
		{"slow, a tenth of the time lost", 200, "", 2 * time.Second, 200 * time.Millisecond, OutcomeBroke},
		{"slow, a third of it lost", 200, "", time.Second, 400 * time.Millisecond, OutcomeUnsure},
		{"no answer in time, a tenth lost", 599, obs.TimeoutClass, 2 * time.Second, 200 * time.Millisecond, OutcomeBroke},
		{"no answer in time, a third lost", 599, obs.TimeoutClass, time.Second, 400 * time.Millisecond, OutcomeUnsure},
		{"errors, a third lost", 503, "", time.Second, 400 * time.Millisecond, OutcomeBroke},
	} {
		for seed := int64(0); seed < 10; seed++ {
			in := newWorld(seed, busy(c.status)).input(10, 30, 20)
			for i := range in.Requests {
				if r := &in.Requests[i]; r.Status == 599 {
					r.Status, r.Class = 0, c.class
				}
			}
			freeze(&in, c.every, c.length)
			a := Analyze(in)
			if a.Outcome != c.want {
				t.Fatalf("%s, seed %d: got %q, want %q: %s", c.name, seed, a.Outcome, c.want, a.Text[LangEnglish].Why)
			}
			if cart := a.StepByID("cart"); cart.Stalled != (c.want == OutcomeUnsure) || cart.Crowd.P95 < 1 {
				t.Fatalf("%s, seed %d: the step shows %+v", c.name, seed, cart)
			}
		}
	}

	// In a short run half a second is a good part of it.
	t0 := time.Unix(1_800_000_000, 0)
	in := Input{Steps: []StepInfo{{ID: "a", Label: "GET /a"}}, Stalls: []Stall{{From: t0.Add(2 * time.Second), For: 500 * time.Millisecond}}, CrowdSent: true, CrowdSeconds: 1}
	for i := range 50 {
		r := Request{Step: "a", Phase: Crowd, LatencyMs: 10, End: t0.Add(time.Duration(i*30) * time.Millisecond), Status: 200, Session: fmt.Sprint(i)}
		if i >= 20 && i%5 == 0 {
			r.LatencyMs, r.End = 400, r.End.Add(390*time.Millisecond)
		}
		in.Requests = append(in.Requests, r)
	}
	found := func() []domain.Finding {
		a := Analyze(in)
		return Findings("run", &a, obs.Stats{}, nil)
	}
	if got := found(); len(got) != 0 {
		t.Errorf("it was this computer that was slow, but there is %+v to fix", got)
	}
	in.Stalls = nil
	if len(found()) == 0 {
		t.Error("nothing would have been found anyway, so this proves nothing")
	}
}

// TestWhatCameTooLateMayHaveBeenDone: everybody orders once, and this computer is so busy that
// some of the answers don't come in time. The server may have taken the order all the same, and
// turns those people away when they come again. That was called a bug that is there since the load
// has gone. With few logins it hid that each of them can order only once.
func TestWhatCameTooLateMayHaveBeenDone(t *testing.T) {
	for name, c := range map[string]struct {
		logins int
		done   float64 // how many of the orders without an answer were taken
	}{"all were taken": {0, 1}, "half of them": {0, 0.5}, "few logins": {40, 1}} {
		turnedAway := 0
		for seed := int64(0); seed < 10; seed++ {
			luck, crowd := rand.New(rand.NewSource(seed)), false
			w := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
				crowd = v > 0
				return healthy(rng, s, v, after)
			})
			w.logins = c.logins
			ordered := make(map[int64]bool)
			w.deal = func(step domain.ID, visitor int64, status int) int {
				if c.logins > 0 {
					visitor = int64(w.login(visitor))
				}
				before := ordered[visitor]
				switch late := crowd && luck.Float64() < 0.06; {
				case late:
					ordered[visitor] = before || step == "cart" && luck.Float64() < c.done
					return 599
				case step == "cart" && before:
					return 409
				case step == "cart":
					ordered[visitor] = true
				}
				return status
			}
			in := w.input(5, 20, 0)
			came := make(map[string]bool)
			for i := range in.Requests {
				r := &in.Requests[i]
				if came[r.Session] = true; r.Status == 599 {
					r.Status, r.Class, r.LatencyMs = 0, obs.TimeoutClass, 10_000
				}
			}
			for at := in.Requests[0].End; at.Before(w.t0.Add(3 * time.Minute)); at = at.Add(time.Second) {
				in.Stalls = append(in.Stalls, Stall{From: at, For: 400 * time.Millisecond})
			}
			a := w.settleOn(in, 30)
			for _, r := range w.reqs {
				if r.Phase == Replay && r.Status == 409 {
					turnedAway++
				}
			}
			why := a.Text[LangEnglish].Why
			if first := judgeAll(in.withoutStalls()).steps[0]; first.Skipped > 0 {
				t.Errorf("%s, seed %d: nothing comes before it, and still %d requests are behind an error", name, seed, first.Skipped)
			}
			if c.logins == 0 {
				if cart := a.StepByID("cart"); a.Outcome != OutcomeHeld && a.Outcome != OutcomeUnsure || cart.Cause == CauseLasting {
					t.Errorf("%s, seed %d: got %q, and cart is %q: %s", name, seed, a.Outcome, cart.Cause, why)
				}
			} else if want := fmt.Sprintf("The %d visitors share 40 logins. Each login got through once", len(came)); a.Fix != FixLogins || !strings.Contains(why, want) {
				t.Errorf("%s, seed %d: got %q, fix %q: %s", name, seed, a.Outcome, a.Fix, why)
			}
		}
		if turnedAway < 20 {
			t.Errorf("%s: only %d who came again were turned away, so this proves nothing", name, turnedAway)
		}
	}
}

func TestWhoHasBeenThere(t *testing.T) {
	fine, late := Request{Status: 200}, Request{Class: obs.TimeoutClass, Failed: true, NotSent: true} // see withoutStalls
	broken, turnedAway := Request{Status: 500, Failed: true}, Request{Status: 409, Failed: true}
	never := Request{Class: obs.NotSentClass, NotSent: true}
	at := time.Unix(1_800_000_000, 0)
	by := func(visitor int64, phase Phase, step domain.ID, r Request) Request {
		at = at.Add(time.Second)
		r.Visitor, r.Phase, r.Session, r.Step, r.End, r.LatencyMs = visitor, phase, fmt.Sprint(phase, visitor), step, at, 10
		return r
	}
	in := Input{Requests: []Request{
		by(8, Alone, "home", broken), by(8, Alone, "book", fine),
		by(1, Crowd, "book", fine), by(2, Crowd, "book", broken), by(0, Crowd, "book", fine),
		by(3, Crowd, "book", fine), by(3, Crowd, "book", late), by(4, Crowd, "book", late),
		by(5, Crowd, "home", broken), by(5, Crowd, "book", fine), by(6, Crowd, "book", never),
		by(7, Replay, "home", broken), by(7, Replay, "book", fine),
	}}
	if n := in.visitors(); n != 7 {
		t.Errorf("%d visitors, but it is 0 to 5 and 8: one never left this computer, and one only came after the crowd", n)
	}
	byStep, aside, _ := in.judgeable(nil)
	w := &stepWork{crowd: byStep["book"], aside: aside["book"]}
	want := map[int64]bool{1: true, 3: true, 4: false, 5: true}
	if w.got = w.gotThrough(); !maps.Equal(w.got, want) {
		t.Errorf("got %v, want %v", w.got, want)
	}

	for name, c := range map[string]struct {
		after []Request
		left  int
	}{
		"whoever was there may be turned away":   {[]Request{by(1, Replay, "book", turnedAway), by(4, Replay, "book", turnedAway), by(5, Replay, "book", turnedAway)}, 0},
		"anybody else may not":                   {[]Request{by(1, Replay, "book", turnedAway), by(2, Replay, "book", turnedAway), by(6, Replay, "book", turnedAway), by(9, Replay, "book", turnedAway)}, 3},
		"it worked for one who may not have":     {[]Request{by(1, Replay, "book", turnedAway), by(4, Replay, "book", fine)}, 1},
		"it worked for one who had been there":   {[]Request{by(1, Replay, "book", turnedAway), by(3, Replay, "book", fine)}, 2},
		"an error is one whoever has been there": {[]Request{by(1, Replay, "book", broken)}, 1},
	} {
		if left := w.notAgain(c.after); len(left) != c.left {
			t.Errorf("%s: %d of %d are left, want %d", name, len(left), len(c.after), c.left)
		}
	}
}

// TestOnlyTheCrowdMayHaveHadToWaitForUs: when this computer stood still for a good part of the run,
// a crowd without an answer says nothing. Whoever came alone had the computer to themselves.
func TestOnlyTheCrowdMayHaveHadToWaitForUs(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	req := func(phase Phase, second int, r Request) Request {
		r.Phase, r.End, r.LatencyMs, r.Failed = phase, t0.Add(time.Duration(second)*time.Second), 900, true
		return r
	}
	late, broken := Request{Class: obs.TimeoutClass}, Request{Status: 503}
	in := Input{Requests: []Request{req(Alone, 1, late), req(Crowd, 4, late), req(Crowd, 5, broken), req(Replay, 10, late)}}
	for stood, want := range map[time.Duration][]bool{time.Second: {false, false, false, false}, 3 * time.Second: {false, true, false, false}} {
		in.Stalls = []Stall{{From: t0.Add(2 * time.Second), For: stood}}
		for i, r := range in.withoutStalls().Requests {
			if r.NotSent != want[i] || r.unknown() != want[i] {
				t.Errorf("stood still for %s: request %d counts as not sent: %v", stood, i, r.NotSent)
			}
		}
	}
}

func TestTimeOfAStallIsTakenOffWhatWasUnderWay(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	ms := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Millisecond) }
	req := func(from, to int) Request {
		return Request{End: ms(to), LatencyMs: float64(to - from), Status: 200}
	}
	in := Input{
		Stalls: []Stall{{From: ms(500), For: 100 * time.Millisecond}, {From: ms(100), For: 300 * time.Millisecond}},
		Requests: []Request{
			req(0, 50),    // over before anything stood still
			req(50, 450),  // one stall in the middle
			req(200, 420), // began during it
			req(150, 350), // nothing but standstill
			req(90, 700),  // both
			{End: ms(450), LatencyMs: 400, Status: 503, Failed: true},
		},
	}
	want := []float64{50, 100, 20, 0, 210, 400}
	out := in.withoutStalls()
	for i, r := range out.Requests {
		if r.LatencyMs != want[i] || !r.start().Equal(in.Requests[i].start()) {
			t.Errorf("request %d: %v ms from %v, want %v ms from %v", i, r.LatencyMs, r.start(), want[i], in.Requests[i].start())
		}
	}
	if in.Requests[1].LatencyMs != 400 {
		t.Error("the measured numbers were changed")
	}
}

func TestThePeakIsWhatTheLoadWasKeptUpAt(t *testing.T) {
	sum := 0.0
	const runs = 20
	for seed := int64(0); seed < runs; seed++ {
		w := newWorld(seed, healthy)
		w.hold = 20
		in := w.input(5, 30, 0)
		n := 0
		began := in.Requests[0].start()
		for _, r := range in.Requests {
			if r.Phase == Crowd && (n == 0 || r.start().Before(began)) {
				began = r.start()
				n++
			}
		}
		held := 0.0
		for _, r := range in.Requests {
			if s := r.start().Sub(began).Seconds(); r.Phase == Crowd && s >= 40 && s < 60 {
				held++
			}
		}
		sum += Analyze(in).Peak.RPS / (held / 20)
	}
	if avg := sum / runs; avg < 1 || avg > 1.1 {
		t.Errorf("the peak is %.2f times what the load was held at", avg)
	}
}

func TestABreakAtTheVeryTopIsSeenWhenTheLoadIsHeld(t *testing.T) {
	const runs = 40
	seen := func(hold int) (n int) {
		for seed := int64(0); seed < runs; seed++ {
			w := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
				ms, status := healthy(rng, s, v, after)
				if s == "browse" && v > 29 && rng.Float64() < 0.4 {
					status = 503
				}
				return ms, status
			})
			w.hold = hold
			if a := w.run(5, 30, 10); a.Outcome == OutcomeBroke && a.Step == "browse" {
				n++
			}
		}
		return n
	}
	without, with := seen(0), seen(20)
	t.Logf("seen in %d of %d runs without holding the load, in %d with", without, runs, with)
	if with < runs*95/100 {
		t.Errorf("a step that gives way at 97%% of the peak was seen in %d of %d runs", with, runs)
	}
}

// TestABugOfNewcomersIsNotTheLoad: a cart fails now and then when it is made, and never
// again. Only visitors who had failed were tried once more, all of them came through, and
// the answer was "So it's the load, not a bug" in half of the runs.
func TestABugOfNewcomersIsNotTheLoad(t *testing.T) {
	t.Parallel()
	const runs = 40
	for _, share := range []float64{0.1, 0.15, 0.3} {
		bug, load, told := 0, 0, 0
		var last Analysis
		for seed := int64(0); seed < runs; seed++ {
			w := newWorld(seed, healthy)
			w.hold = 20
			made := make(map[int64]bool)
			w.broken = func(s domain.ID, visitor int64) bool {
				if s != "cart" || made[visitor] {
					return false
				}
				made[visitor] = true
				return w.rng.Float64() < share
			}
			a := w.settle(5, 30, 150)
			switch st := a.StepByID("cart"); st.Cause {
			case CauseBug:
				bug++
				if st.newcomers {
					told++
					last = a
				}
			case CauseLoad:
				load++
			}
		}
		t.Logf("%.0f%% of the newcomers: a bug in %d of %d runs, the load in %d; %d say who meets it", share*100, bug, runs, load, told)
		if bug < runs*9/10 || load > runs/20 {
			t.Errorf("a bug that %.0f%% of the newcomers meet was called one in %d of %d runs, and blamed on the load in %d", share*100, bug, runs, load)
		}
		if share < 0.3 {
			continue
		}
		if told < runs/2 {
			t.Errorf("only %d of %d runs say that it is about newcomers", told, runs)
		}
		en, ko := last.Text[LangEnglish], last.Text[LangKorean]
		if !strings.Contains(en.Why, " for newcomers only, alone (") || !strings.Contains(en.Why, "Those who came a second time got through (") || !strings.Contains(ko.Why, "처음 온 방문자만 ") {
			t.Errorf("%s %s", en.Why, ko.Why)
		}
	}
}

// TestAFlatRateIsNoBreak: three in a hundred fail from the lowest load to the highest.
// "Breaks at 41 requests/s" would be a coincidence dressed up as a finding.
func TestAFlatRateIsNoBreak(t *testing.T) {
	t.Parallel()
	const runs = 60
	broke, unclear, told := 0, 0, 0
	for seed := int64(0); seed < runs; seed++ {
		w := newWorld(seed, healthy)
		w.hold = 20
		w.broken = func(s domain.ID, visitor int64) bool { return s == "cart" && w.rng.Float64() < 0.07 }
		a := w.run(5, 30, 10) // often too few lone visits to meet it
		switch st := a.StepByID("cart"); {
		case a.Outcome != OutcomeBug:
			broke++
		case st.Cause == CauseUnclear:
			unclear++
			if st.BrokeAt != nil || st.State != StateFailing {
				t.Errorf("seed %d: %s, broke at %+v", seed, st.State, st.BrokeAt)
			}
			if strings.Contains(a.Text[LangEnglish].Why, "The share hardly changed as the load grew") && strings.Contains(a.Text[LangKorean].Why, "부하가 커져도 그 비율은 거의 그대로였어요") {
				told++
			}
		}
	}
	t.Logf("%d of %d runs say that it broke; %d can't tell why, and %d of those say that the share hardly changed", broke, runs, unclear, told)
	if broke > runs/10 || unclear < runs/10 || told < unclear*3/4 {
		t.Errorf("%d of %d runs say that it broke; %d can't tell why, but only %d of those say that the share hardly changed", broke, runs, unclear, told)
	}
}

// TestAShareThatDidChange: one in twelve fails as soon as a third of the load is there. Of
// that, too, it was said that the share hardly changed and that it looks more like a bug.
func TestAShareThatDidChange(t *testing.T) {
	for seed := range int64(60) {
		w := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, v, after)
			if s == "cart" && v > 10 && rng.Float64() < 0.08 {
				status = 503
			}
			return ms, status
		})
		w.hold = 20
		a := w.settle(5, 30, 30)
		if en, ko := a.Text[LangEnglish].Why, a.Text[LangKorean].Why; strings.Contains(en, "The share hardly changed") || strings.Contains(ko, "그 비율은 거의 그대로") {
			t.Errorf("seed %d: no visitor failed while there were few: %s %s", seed, en, ko)
		}
	}
}

// TestEveryBrokenAddressCounts: with eleven broken products the answer named three and
// said that every other one was fine.
func TestEveryBrokenAddressCounts(t *testing.T) {
	product := func(visitor int64) int64 { return visitor * 7919 % 100 }
	run := func(broken int64, stray bool) Analysis {
		w := newWorld(1, healthy)
		w.url = func(s domain.ID, visitor int64) string {
			if s == "product" {
				return fmt.Sprintf("/product/%d", product(visitor))
			}
			return "/" + string(s)
		}
		n := 0
		w.broken = func(s domain.ID, visitor int64) bool {
			if n++; stray && n%500 == 0 && s == "product" {
				return true
			}
			return s == "product" && product(visitor) < broken
		}
		return w.settle(5, 60, 60)
	}
	a := run(2, false)
	if st, en := a.StepByID("product"), a.Text[LangEnglish]; st.BrokenURLs != 2 || !strings.HasPrefix(en.Why, "It fails only for /product/0, /product/1, alone or in a crowd. Every other request to this step is fine.") {
		t.Errorf("%d: %s", st.BrokenURLs, en.Why)
	}
	a = run(11, false)
	st, en, ko := a.StepByID("product"), a.Text[LangEnglish], a.Text[LangKorean]
	if st.Cause != CauseBug || st.BrokenURLs != 11 || len(st.OnlyURLs) != 3 || !strings.HasPrefix(en.Why, "It fails only for 11 addresses, such as /product/") || !strings.Contains(ko.Why, " 외 주소 8개의 요청에서만 실패해요.") {
		t.Errorf("%s, %d, %v: %s %s", st.Cause, st.BrokenURLs, st.OnlyURLs, en.Why, ko.Why)
	}
	// Two products that nobody asked for twice are broken as well. Whoever mends the three
	// that are named must not think that this was all.
	w := newWorld(1, healthy)
	w.url = func(s domain.ID, visitor int64) string {
		switch {
		case s != "product":
			return "/" + string(s)
		case visitor == 50 || visitor == 90:
			return fmt.Sprintf("/product/rare%d", visitor)
		}
		return fmt.Sprintf("/product/%d", visitor%20)
	}
	w.broken = func(s domain.ID, visitor int64) bool {
		return s == "product" && (visitor == 50 || visitor == 90 || visitor%20 < 2)
	}
	w.input(5, 60, 0)
	for _, visitor := range []int64{20, 21, 40} {
		w.n++
		w.visitBy(visitor, fmt.Sprint("again", visitor), Replay, w.reqs[len(w.reqs)-1].End.Add(time.Second), 0, 1)
	}
	b := Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, CrowdSent: true, CrowdSeconds: 40})
	if st, en, ko := b.StepByID("product"), b.Text[LangEnglish], b.Text[LangKorean]; st.BrokenURLs != 2 || st.once != 2 ||
		!strings.HasPrefix(en.Why, "It always fails for at least /product/1, /product/0, alone or in a crowd. 2 more addresses failed the only time anybody asked for them. Every other request to this step is fine.") ||
		!strings.HasPrefix(ko.Why, "적어도 /product/1, /product/0 요청에서 늘 실패해요. 혼자든 여럿이든 똑같아요. 한 번만 보냈는데 실패한 주소도 2개 더 있어요. 이 단계의 나머지 요청은 모두 괜찮아요.") {
		t.Errorf("%d and %d: %s %s", st.BrokenURLs, st.once, en.Why, ko.Why)
	}
	// One of the broken ones that is fine alone settles nothing, named or not.
	for i := range a.Steps {
		if a.Steps[i].ID == "product" && !strings.Contains(en.Steps["product"], "fails only for 11 addresses") {
			t.Errorf("next to the step: %q", en.Steps["product"])
		}
	}
}

// TestWhatTheRunHasUsedUp: one product sells out in the course of the run. That is no bug
// that needs no load, and nothing that gives way at so many requests per second: it takes
// the orders that came before.
func TestWhatTheRunHasUsedUp(t *testing.T) {
	const products = 20
	bought := func(visitor int64) int64 { return visitor * 7919 % products }
	for _, named := range []bool{true, false} {
		right, runs := 0, 0
		for seed := range 40 {
			w := newWorld(int64(seed), healthy)
			if named {
				w.url = func(s domain.ID, visitor int64) string {
					if s == "checkout" {
						return fmt.Sprintf("/checkout/%d", bought(visitor))
					}
					return "/" + string(s)
				}
			}
			left := 10
			w.broken = func(s domain.ID, visitor int64) bool {
				if s != "checkout" || bought(visitor) != 3 {
					return false
				}
				left--
				return left < 0
			}
			a := w.settle(5, 60, 60)
			st, en, ko := a.StepByID("checkout"), a.Text[LangEnglish], a.Text[LangKorean]
			if st.Crowd.Failed < 4 && !named || st.Crowd.Failed == 0 {
				continue // too few refusals to tell when they began, or none at all
			}
			runs++
			if st.Cause != CauseLasting {
				continue
			}
			right++
			who, whoKo := "The visits that went wrong still do, now that they come alone (", "그런데 부하 중에 잘못된 방문은 혼자 다시 보내도 잘못되고("
			if named {
				who, whoKo = "By now it always fails for /checkout/3, alone as well", "지금은 /checkout/3 요청이 혼자여도 늘 실패해요"
				if a.Outcome != OutcomeBug || !strings.HasPrefix(en.Headline, "Nothing broke up to ") || !strings.HasSuffix(en.Headline, "but POST /checkout by now fails for /checkout/3.") {
					t.Fatalf("seed %d: %s: %s", seed, a.Outcome, en.Headline)
				}
			}
			if !st.usedUp() { // too few came for something else to say that they get through
				who, whoKo = "or the run used something up, like stock", "재고나 일회용 코드처럼 쓰면 없어지는 것이 바닥난 거예요"
			}
			if !strings.Contains(en.Why, who) || !strings.Contains(ko.Why, whoKo) || st.usedUp() && !strings.Contains(en.Next[0], "the stock of a product") {
				t.Fatalf("seed %d, by its address %v: %s %v %s", seed, named, en.Why, en.Next, ko.Why)
			}
		}
		t.Logf("by its address %v: %d of %d", named, right, runs)
		if runs < 15 || right < runs*map[bool]int{true: 100, false: 80}[named]/100 {
			t.Errorf("by its address %v: said so in %d of %d runs", named, right, runs)
		}
	}
}

// TestAProductThatNeverWorkedIsNotSoldOut is the other side of it: the same share of
// orders fails, but from the first one on.
func TestAProductThatNeverWorkedIsNotSoldOut(t *testing.T) {
	t.Parallel()
	const products = 20
	for _, named := range []bool{true, false} {
		wrong, runs := 0, 60
		for seed := range runs {
			w := newWorld(int64(seed), healthy)
			if named {
				w.url = func(s domain.ID, visitor int64) string {
					return fmt.Sprintf("/%s/%d", s, visitor*7919%products)
				}
			}
			w.broken = func(s domain.ID, visitor int64) bool { return s == "checkout" && visitor*7919%products == 3 }
			if a := w.settle(5, 60, 60); a.StepByID("checkout").Cause == CauseLasting {
				wrong++
			}
		}
		t.Logf("by its address %v: %d of %d", named, wrong, runs)
		if wrong > 2 {
			t.Errorf("by its address %v: %d of %d runs are said to have used it up", named, wrong, runs)
		}
	}
}

// TestVisitorsWhoShareALogin: with one login for all visitors they empty each other's
// cart, the more of them come the more often. The shop was fine, and got the blame.
func TestVisitorsWhoShareALogin(t *testing.T) {
	same := false // all of them send the very same body
	run := func(step domain.ID, status, logins int) (string, Cause, string) {
		w := newWorld(2, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, code := healthy(rng, s, v, after)
			if s == step && v > 12 && rng.Float64() < 0.4 {
				code = status
			}
			return ms, code
		})
		in := w.input(5, 30, 20)
		in.SignedIn, in.Logins = true, logins
		in.Steps = slices.Clone(in.Steps)
		for i := range in.Steps {
			in.Steps[i].Writes = strings.HasPrefix(in.Steps[i].Label, "POST")
			in.Steps[i].Same = same && in.Steps[i].Writes
		}
		a := Analyze(in)
		if a.Outcome != OutcomeBroke || a.Step != step {
			t.Fatalf("%s at %s", a.Outcome, a.Step)
		}
		if en, ko := strings.Contains(a.Text[LangEnglish].Why, "If they get in each other's way"), strings.Contains(a.Text[LangKorean].Why, "서로 방해한 탓일 수도 있어요"); en != ko {
			t.Errorf("only one of the languages says it")
		}
		return a.Text[LangEnglish].Why, a.StepByID(step).Cause, a.Text[LangEnglish].Next[0]
	}
	const one = "All visitors come with the same login"
	for _, c := range []struct {
		step   domain.ID
		status int
		logins int
		want   string
		cause  Cause
	}{
		{"checkout", 409, 1, one, CauseUnclear}, // "the cart is empty"
		{"checkout", 503, 1, one, CauseLoad},    // they may wait for each other
		{"product", 404, 1, one, CauseUnclear},  // it is gone, somebody else took it
		{"product", 503, 1, "", CauseLoad},      // a page has nothing to do with who asks for it
		{"product", 429, 1, "", CauseLoad},      // that is a limit
		{"checkout", 409, 3, "There are only 3 logins here for up to ", CauseUnclear},
		{"checkout", 409, 5000, "", CauseLoad},
		{"checkout", 409, 0, "", CauseLoad},
	} {
		why, cause, next := run(c.step, c.status, c.logins)
		if c.want == "" && strings.Contains(why, "login") || !strings.Contains(why, c.want) || cause != c.cause {
			t.Errorf("%s answers %d, %d logins: %s: %s", c.step, c.status, c.logins, cause, why)
		}
		// Whoever reads "so it's the load" stops reading there.
		if unclear := cause == CauseUnclear; unclear == strings.Contains(why, "the load, not a bug") && c.status != 429 || unclear != strings.Contains(next, "a login of their own") {
			t.Errorf("%s answers %d, %d logins: %s Next: %s", c.step, c.status, c.logins, why, next)
		}
	}
	// The same e-mail address for everybody is as good as one login.
	same = true
	for status, want := range map[int]Cause{409: CauseUnclear, 503: CauseLoad} {
		why, cause, next := run("checkout", status, 0)
		if told := strings.Contains(why, "Every visitor sends the very same body") && strings.Contains(next, "{{.visitor}}"); cause != want || told != (status == 409) {
			t.Errorf("all send the same, %d: %s: %s Next: %s", status, cause, why, next)
		}
	}
}
