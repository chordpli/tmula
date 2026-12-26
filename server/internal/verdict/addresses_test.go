package verdict

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// shelf is a shop in which some products of twenty never work, or no longer do after so many of
// them were sold. On top of that the product page may take longer or give up above 15 visitors a
// second, or fail now and then at any time. named tells whether the products can be told by their
// addresses.
type shelf struct {
	slow, gives, fails float64
	dead               []int64 // product 3 when there are none
	sold               int
	named              bool
	refusing           int
}

func product(visitor int64) int64 { return visitor * 7919 % 20 }

func (s shelf) open(seed int64) *world {
	w := newWorld(seed, func(rng *rand.Rand, step domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, step, v, after)
		if step == "product" && v > 15 {
			if rng.Float64() < s.slow {
				ms += 700
			}
			if rng.Float64() < s.gives {
				status = 503
			}
		}
		if step == "product" && s.fails > 0 && rng.Float64() < s.fails {
			status = 502
		}
		return ms, status
	})
	if s.named {
		w.url = func(step domain.ID, visitor int64) string { return fmt.Sprintf("/%s/%d", step, product(visitor)) }
	}
	if s.dead == nil {
		s.dead = []int64{3}
	}
	left := s.sold
	w.refusing = s.refusing
	w.broken = func(step domain.ID, visitor int64) bool {
		if step != "product" || !slices.Contains(s.dead, product(visitor)) {
			return false
		}
		left--
		return left < 0
	}
	return w
}

// TestSoldOutWhileItWasQuiet: there were only three pieces, so hardly anybody in the crowd got
// one. It did work at first, though, and that is no bug. It was called one.
func TestSoldOutWhileItWasQuiet(t *testing.T) {
	for name, c := range map[string]struct {
		shelf
		want Cause
	}{
		"three pieces": {shelf{sold: 3, named: true}, CauseLasting},
		"none at all":  {shelf{named: true}, CauseBug},
	} {
		for seed := range int64(20) {
			a := c.open(seed).settle(5, 60, 60)
			if st := a.StepByID("product"); st.Cause != c.want || !slices.Equal(st.OnlyURLs, []string{"/product/3"}) {
				t.Errorf("%s, seed %d: %s for %v: %s", name, seed, st.Cause, st.OnlyURLs, a.Text[LangEnglish].Why)
			}
		}
	}
}

// TestABrokenProductDoesNotHideABreak: the page gives way to the load, and one product never
// works. "Nothing broke" was the answer then, because the lone visitors met that product.
func TestABrokenProductDoesNotHideABreak(t *testing.T) {
	t.Parallel()
	const runs = 20
	for name, c := range map[string]struct {
		shelf
		most int // runs in which it may say something else
	}{
		"slow":                          {shelf{slow: 0.6, named: true}, 0},
		"errors":                        {shelf{gives: 0.4, named: true}, 0},
		"few errors":                    {shelf{gives: 0.2, named: true}, 0},
		"slow, sells out":               {shelf{slow: 0.6, named: true, sold: 10}, 0},
		"errors, sells out":             {shelf{gives: 0.4, named: true, sold: 10}, 0},
		"slow, no addresses":            {shelf{slow: 0.6}, 2},
		"errors, no addresses":          {shelf{gives: 0.4}, 2},
		"slow, sells out, no addresses": {shelf{slow: 0.6, sold: 10}, 2},
	} {
		right, told, lasting := 0, 0, 0
		for seed := range int64(runs) {
			w := c.open(seed)
			a := w.settle(5, 40, 60)
			st, en, ko := a.StepByID("product"), a.Text[LangEnglish], a.Text[LangKorean]
			if a.Outcome != OutcomeBroke || a.Step != "product" || !strings.HasPrefix(en.Headline, "GET /product breaks first, at about ") {
				continue
			}
			right++
			if st.Cause == CauseLasting {
				lasting++
			}
			if c.named && st.Cause != CauseLoad {
				t.Errorf("%s, seed %d: the others only fail in a crowd, and the cause is %s: %s", name, seed, st.Cause, en.Why)
			}
			if !c.named || !st.AlwaysFails("/product/3") {
				continue
			}
			told++
			if n := sum(st.Levels); n != st.Crowd.Bad() {
				t.Fatalf("%s, seed %d: %d errors at all levels of load, and %d of the others failed", name, seed, n, st.Crowd.Bad())
			}
			all, theirs := 0, 0 // the requests to the step, and those that the product itself failed
			for _, r := range w.reqs {
				if r.Step == "product" && r.Phase != Replay {
					all++
					if r.Status == 500 && r.URL == "/product/3" {
						theirs++
					}
				}
			}
			found := Findings("run", &a, obs.Stats{}, nil)
			i := slices.IndexFunc(found, func(f domain.Finding) bool { return f.Category == domain.FindingFails })
			if len(found) != 2 || i < 0 || found[i].Where != "product" || found[i].Calls != all || found[i].Count != theirs {
				t.Fatalf("%s, seed %d: a break and a product, which failed %d of %d times: %+v", name, seed, theirs, all, found)
			}
			why, whyKo, step, stepKo, cause := " Separately, GET /product has a bug that has nothing to do with load: it fails for /product/3, even alone.",
				" 이와 별개로 GET /product 단계에는 부하와 상관없는 버그가 있어요. /product/3 요청에서는 혼자여도 늘 실패해요.",
				"GET /product fails for /product/3, even alone", "GET /product 단계가 /product/3 요청에서는 혼자여도 늘 실패해요", CauseBug
			if c.sold > 0 {
				step, stepKo, cause = "GET /product by now fails for /product/3, even alone (500)", "GET /product 단계가 이제 /product/3 요청에서 혼자여도 실패해요(500)", CauseLasting
				why = " Separately, " + step + ". So the run has used something up there, like its stock, or left something half done."
				whyKo = " 이와 별개로 " + stepKo + ". 재고처럼 쓰면 없어지는 것이 바닥났거나, 처리하다 만 것이 남은 거예요."
			}
			if !strings.HasSuffix(en.Why, why) || !strings.HasSuffix(ko.Why, whyKo) || found[i].Cause != string(cause) || found[i].Text[LangEnglish] != step || found[i].Text[LangKorean] != stepKo {
				t.Fatalf("%s, seed %d: %s\n%s\n%+v", name, seed, en.Why, ko.Why, found[i])
			}
			if f := st.Failures; !slices.ContainsFunc(f, func(f Failure) bool { return f.Status == 500 && f.URL == "/product/3" }) {
				t.Fatalf("%s, seed %d: what the server says about the product is not on the list: %+v", name, seed, f)
			}
		}
		t.Logf("%s: right in %d of %d, the product named in %d, called used up in %d", name, right, runs, told, lasting)
		if c.sold == 0 && lasting > runs/5 {
			t.Errorf("%s: the product has failed from the start, and %d runs say that something was used up", name, lasting)
		}
		if right < runs-c.most || c.named && c.sold == 0 && told < runs*3/4 {
			t.Errorf("%s: the page breaks in %d of %d runs, and the product was named in %d", name, right, runs, told)
		}
	}
}

// tallies counts the requests to the product page that everybody but those who came again made, how
// many went wrong for product 3 since from on, and how many of the others did.
func (w *world) tallies(st *Step, from time.Time) (all, three, others int) {
	for _, r := range w.reqs {
		if r.Step != "product" || r.Phase == Replay {
			continue
		}
		all++
		switch bad := r.Failed || st.SlowAfterMs > 0 && r.LatencyMs > st.SlowAfterMs; {
		case bad && r.URL == "/product/3" && !r.start().Before(from):
			three++
		case bad:
			others++
		}
	}
	return all, three, others
}

// TestABrokenProductNextToAFewErrors: one product never works. A few of the other requests fail,
// too, but the page copes with the load. "A few requests failed, too rarely to say why" was the
// whole answer, and nobody learned about the product.
func TestABrokenProductNextToAFewErrors(t *testing.T) {
	const runs = 20
	rarely, rarelyKo := "It happened too rarely to say whether load or a bug causes it.", "너무 드물게 일어나서 부하 때문인지 버그인지 말할 수 없어요."
	for name, c := range map[string]struct {
		shelf
		about  int    // how many runs have to say something about the others
		en, ko string // and one of them says this
	}{
		"nothing else":     {shelf{named: true}, 0, "", ""},
		"a few under load": {shelf{gives: 0.03, named: true}, 15, " other requests failed, mostly with 503. " + rarely, "건이 실패했어요(주로 503). " + rarelyKo},
		"more under load":  {shelf{gives: 0.06, named: true}, 15, " other requests failed, mostly with 503. " + rarely, "건이 실패했어요(주로 503). " + rarelyKo},
		"hardly ever":      {shelf{fails: 0.005, named: true}, 0, "", ""},
		"at any time":      {shelf{fails: 0.03, named: true}, 15, " Apart from that, it fails about 1 in ", " 그것 말고도 혼자든 몰리든 "},
	} {
		about, heard := 0, false
		for seed := range int64(runs) {
			w := c.open(seed)
			a := w.settle(5, 40, 60)
			st, en, ko := a.StepByID("product"), a.Text[LangEnglish], a.Text[LangKorean]
			if a.Outcome == OutcomeBroke && c.gives > 0.05 {
				continue // six in a hundred may well be a break
			}
			if a.Outcome != OutcomeBug || st.Cause != CauseBug || !slices.Equal(st.OnlyURLs, []string{"/product/3"}) || !strings.HasSuffix(en.Headline, "but GET /product has a bug.") {
				t.Errorf("%s, seed %d: %s for %v: %s %s", name, seed, a.Outcome, st.OnlyURLs, en.Headline, en.Why)
				continue
			}
			all, theirs, others := w.tallies(st, time.Time{})
			if n := 0; st.Crowd.Calls+st.Before.Calls != all || st.Crowd.Bad()+st.Before.Bad() != theirs+others {
				t.Errorf("%s, seed %d: the numbers next to it are %+v, %+v", name, seed, st.Before, st.Crowd)
			} else if n = sum(st.Levels); n != st.Crowd.Bad() {
				t.Errorf("%s, seed %d: %d errors at all levels of load, and there were %d", name, seed, n, st.Crowd.Bad())
			}
			found := Findings("run", &a, obs.Stats{}, nil)
			if len(found) == 0 || found[0].Cause != string(CauseBug) || found[0].Calls != all || !strings.Contains(found[0].Text[LangEnglish], "/product/3") {
				t.Fatalf("%s, seed %d: %+v", name, seed, found)
			}
			if st.others == nil {
				if !strings.Contains(en.Why, "It fails only for /product/3") && !strings.Contains(en.Why, "It always fails for /product/3") || strings.Contains(en.Why, "other requests failed") {
					t.Errorf("%s, seed %d: %s", name, seed, en.Why)
				}
				continue
			}
			about++
			heard = heard || strings.Contains(en.Why, c.en) && strings.Contains(ko.Why, c.ko)
			if found[0].Count != theirs || (len(found) == 2) != (st.others.stumble == nil) || len(found) > 1 && (found[1].Count != others || strings.Contains(found[1].Text[LangEnglish], "/product/3")) {
				t.Errorf("%s, seed %d: %d errors of the product and %d others: %+v", name, seed, theirs, others, found)
			}
			if !strings.HasPrefix(en.Why, "It always fails for /product/3, alone or in a crowd. ") || !strings.HasPrefix(ko.Why, "/product/3 요청에서 늘 실패해요. 혼자든 여럿이든 똑같아요. ") {
				t.Errorf("%s, seed %d: %s\n%s", name, seed, en.Why, ko.Why)
			}
		}
		if about < c.about || c.en != "" && !heard {
			t.Errorf("%s: something about the others in %d of %d runs, and one says so: %v", name, about, runs, heard)
		}
		t.Logf("%s: something about the others in %d of %d runs", name, about, runs)
	}
}

// TestWhatElseWentWrong: the answer is about a few addresses, and then about the rest of the step.
func TestWhatElseWentWrong(t *testing.T) {
	bug := Step{Label: "GET /x", Cause: CauseBug, usual: 0.1, evidence: Counts{BeforeBad: 1, BeforeCalls: 10, CrowdBad: 20, CrowdCalls: 200}}
	slow := bug
	slow.Symptom, slow.SlowAfterMs = SymptomSlow, 500
	for name, c := range map[string]struct {
		rest   *Step
		en, ko string
	}{
		"nothing":     {nil, "", ""},
		"a bug":       {&bug, " Apart from that, it fails about 1 in 10 times, for a single visitor (", " 그것 말고도 혼자든 몰리든 10번에 1번꼴로 실패해요("},
		"a slow bug":  {&slow, " Apart from that, even for a single visitor it is now and then very slow (", " 그것 말고도 혼자여도 가끔 아주 느려요("},
		"a pause":     {&Step{Label: "GET /x", stumble: &stumble{bad: 4, n: 20, lasted: 3}}, " Apart from that, GET /x went wrong for about 3 seconds (4 of the 20 requests in that time)", " 그것 말고도 GET /x 단계에서 3초쯤 문제가 생겼다가("},
		"it was cut":  {&Step{Label: "GET /x", stumble: &stumble{bad: 4, n: 20, cut: true}}, " Apart from that, when you stopped, GET /x had just begun to go wrong", " 그것 말고도 멈추기 직전에 GET /x 단계에서 문제가"},
		"who knows":   {&Step{Label: "GET /x", Cause: CauseUnclear, Crowd: Sample{Calls: 400, Failed: 3, Statuses: map[int]int{503: 3}}}, " 3 of 400 other requests failed, mostly with 503.", " 나머지 요청 400건 중 3건이 실패했어요(주로 503)."},
		"only alone":  {&Step{Label: "GET /x", Cause: CauseUnclear, Crowd: Sample{Calls: 400}}, " All 400 other requests went through while the load lasted.", " 부하를 보내는 동안에는 나머지 요청 400건이 모두 괜찮았어요."},
		"some slowly": {&Step{Label: "GET /x", Cause: CauseUnclear, Symptom: SymptomSlow, SlowAfterMs: 500, Crowd: Sample{Calls: 400, Slow: 3}}, " 3 of 400 other requests took over 500 ms.", " 나머지 요청 400건 중 3건이 500 ms 넘게 걸렸어요."},
	} {
		if en, ko := restWhy(LangEnglish, Analysis{}, c.rest), restWhy(LangKorean, Analysis{}, c.rest); !strings.HasPrefix(en, c.en) || !strings.HasPrefix(ko, c.ko) || (en == "") != (c.rest == nil) || (ko == "") != (c.rest == nil) || !utf8.ValidString(ko) {
			t.Errorf("%s: %q\n%q", name, en, ko)
		}
	}
	// If our own computer may be why the rest looked bad, there is nothing to say about it.
	if s := maybeOurs(Step{State: StateFailing, Cause: CauseBug, others: &bug}, Step{State: StateOK}); s.others != nil || !s.Stalled {
		t.Errorf("%+v", s)
	}
}

// TestTheRestOfTheStep: what is wrong with a few addresses is one thing, and what is wrong with all
// the others another. Both are told, and first what more visitors meet.
func TestTheRestOfTheStep(t *testing.T) {
	type met = map[string]string
	good, busy := strings.Repeat(".", 100), strings.Repeat(".", 300)
	some := func(n, of int, answer string) string { // one in so many gets this answer
		return strings.Repeat(strings.Repeat(".", of-1)+answer, n/of)
	}
	const usedUp = " So the run has used something up there, like its stock, or left something half done."
	for name, c := range map[string]struct {
		before, early, late, after met
		same                       bool // everybody sends the same
		headline, why              string
		next                       string
		found                      int
	}{
		"a pause": {met{"/*": "....."}, met{"/*": good, "/a": "5"}, met{"/*": strings.Repeat(".", 120) + "3333333333" + strings.Repeat(".", 170), "/a": "55555"}, met{"/*": "....", "/a": "55"}, false,
			"but GET /things has a bug.", "It always fails for /a, alone or in a crowd. Apart from that, GET /things went wrong for a moment (10 of the 10 requests in that time) and then coped with the same load.", "", 1},
		"hardly any errors": {met{"/*": "....."}, met{"/*": good, "/a": "5"}, met{"/*": some(300, 100, "5"), "/a": "55555"}, met{"/*": "....", "/a": "55"}, false,
			"but GET /things has a bug.", "It fails only for /a, alone or in a crowd. Nearly every other request to this step is fine.", "", 1},
		"another one is used up": {met{"/*": "....."}, met{"/*": good, "/a": "55", "/b": "....."}, met{"/*": busy, "/a": "5555", "/b": "..." + strings.Repeat("5", 30)}, met{"/*": "....", "/a": "55", "/b": "55"}, false,
			"but GET /things has a bug.", "It fails only for /a, alone or in a crowd. Every other request to this step is fine. Separately, GET /things by now fails for /b, even alone (500)." + usedUp, "", 2},
		"it only breaks because of that one": {met{"/*": "....."}, met{"/*": good, "/a": "55", "/b": "....."}, met{"/*": some(300, 50, "3"), "/a": "5555", "/b": "..." + strings.Repeat("4", 30)}, met{"/*": "....", "/a": "55", "/b": "44"}, false,
			"GET /things breaks first, at about ", "At first everything worked. By now it always fails for /b, alone as well. So the run has used something up, like the stock of a product or one-time codes, or left something half done. Separately, GET /things has a bug that has nothing to do with load: it fails for /a, even alone.",
			"See what these visits need that is gone: ", 3},
		"nobody knows why, and most of it is used up": {met{"/*": "..."}, met{"/*": good, "/b": "..."}, met{"/*": some(300, 12, "3"), "/b": ".." + strings.Repeat("4", 50)}, met{"/*": "..", "/b": "444"}, false,
			"GET /things breaks first, at about ", "At first everything worked. By now it always fails for /b, alone as well. So the run has used something up,", "See what these visits need that is gone: ", 2},
		"which looks like a login": {met{"/*": "....."}, met{"/*": good, "/b": "....."}, met{"/*": some(300, 50, "3"), "/b": "..." + strings.Repeat("1", 30)}, met{"/*": "....", "/b": "11"}, false,
			"GET /things breaks first, at about ", "mostly with 401. At first everything worked. By now it always fails for /b, alone as well. So the run has used something up,", "See what these visits need that is gone: ", 2},
		"they fail at any time": {met{"/*": "....."}, met{"/*": some(44, 11, "5"), "/a": "444"}, met{"/*": some(300, 11, "5"), "/a": strings.Repeat("4", 9)}, met{"/*": ".....", "/a": "44"}, false,
			"but GET /things is refused (409) for /a, even alone.", "31 of 341 other requests failed, mostly with 500. The share hardly changed as the load grew, which looks more like a bug than like too much load.", "", 2},
		"at any time, and one is used up": {met{"/*": "....."}, met{"/*": some(112, 14, "5"), "/b": "..."}, met{"/*": some(392, 14, "5"), "/b": ".." + strings.Repeat("5", 20)}, met{"/*": ".....", "/b": "55"}, false,
			"but GET /things fails about 1 in 14 times.", "Load or bug? Not settled: alone it worked 10 of 10 times, and it takes about 258 more clean tries to rule a bug out. Separately, GET /things by now fails for /b, even alone (500)." + usedUp, "", 2},
		"a bug, and one is used up": {met{"/*": "..5..5"}, met{"/*": some(100, 25, "5"), "/b": "..."}, met{"/*": some(300, 25, "5"), "/b": ".." + strings.Repeat("4", 30)}, met{"/*": "..5..", "/b": "44"}, false,
			"but GET /things has a bug.", "It fails about 1 in 23 times, for a single visitor (3 of 11) as much as in a crowd (4%). Separately, GET /things by now fails for /b, even alone (409)." + usedUp, "", 2},
		"a bug, and one is refused": {met{"/*": "..5..5..5"}, met{"/*": some(100, 3, "5"), "/a": "444"}, met{"/*": some(300, 3, "5"), "/a": strings.Repeat("4", 14)}, met{"/*": "..5..5..5..5", "/a": "44"}, false,
			"but GET /things has a bug.", "It fails about 1 in 3 times, for a single visitor (7 of 20) as much as in a crowd (33%). Separately, GET /things is refused (409) for /a, even alone.", "", 2},
		"they collide": {met{"/*": "....."}, met{"/*": strings.Repeat(".", 200), "/a": "5"}, met{"/*": busy + some(900, 25, "4"), "/a": "55555"}, met{"/*": strings.Repeat(".", 40), "/a": "55"}, true,
			"but GET /things has a bug.", "36 of 1,400 other requests failed, mostly with 409. With one visitor at a time it worked 45 of 45 times. So it takes several at once, but that need not be the load.", "", 2},
	} {
		w := inTurn(c.before, c.early, c.late, c.after)
		w.info.Same = c.same
		a := Analyze(w.run())
		en, found := a.Text[LangEnglish], Findings("run", &a, obs.Stats{}, nil)
		if !strings.Contains(en.Headline, c.headline) || !strings.Contains(en.Why, c.why) || !strings.HasPrefix(en.Next[0], c.next) || len(found) != c.found {
			t.Errorf("%s: %s %s\n%s\n%+v", name, en.Headline, en.Why, en.Next[0], found)
		}
	}
}

// TestNoQuestionAboutThem: two lone visitors have met the product that never works. Whoever comes
// next is asked about the other errors, and nobody is if there are none.
func TestNoQuestionAboutThem(t *testing.T) {
	w := shelf{gives: 0.06, named: true}.open(2)
	in := w.input(37, 40, 0)
	a := Analyze(in)
	if st := a.StepByID("product"); st.State != StateFailing || !slices.Equal(st.OnlyURLs, []string{"/product/3"}) || st.others == nil {
		t.Fatalf("%s for %v", st.State, st.OnlyURLs)
	}
	asked := Questions(in)
	if len(asked) != 1 || asked[0].Step != "product" || len(asked[0].sessions) < 5 {
		t.Fatalf("%d questions", len(asked))
	}
	for _, session := range asked[0].sessions {
		if product(visitorOf(t, session)) == 3 {
			t.Errorf("%s asked for product 3, and nobody has to find out about that", session)
		}
	}
	_, _, others := w.tallies(&Step{}, time.Time{})
	if known := asked[0].known(); known.CrowdBad != others || known.BeforeBad != 0 || asked[0].Settled() {
		t.Errorf("%d others failed: %+v", others, known)
	}
}

// TestTheOthersWereTurnedAway: the server itself says that it was too much for the others, so there is
// nothing to find out about them. But somebody has to come for product 3 until two have met it alone.
func TestTheOthersWereTurnedAway(t *testing.T) {
	for solo, want := range map[int]int{17: 1, 37: 0} {
		w := shelf{gives: 0.06, named: true}.open(2)
		answer := w.answer
		w.answer = func(rng *rand.Rand, step domain.ID, v float64, after bool) (float64, int) {
			ms, status := answer(rng, step, v, after)
			if status == 503 {
				status = 429
			}
			return ms, status
		}
		in := w.input(solo, 40, 0)
		a := Analyze(in)
		if st := a.StepByID("product"); st.others == nil || !rateLimited(st.others.Worst) || !slices.Equal(st.OnlyURLs, []string{"/product/3"}) {
			t.Fatalf("%d came alone: %s for %v, others %+v", solo, st.Cause, st.OnlyURLs, st.others)
		}
		if asked := Questions(in); len(asked) != want {
			t.Errorf("%d came alone, and there are %d questions, want %d", solo, len(asked), want)
		}
	}
}

// TestSoldOutAtTheEnd: the last visitor of the crowd who asked for a product was the first to get
// none. Two lone visitors get none, either. Nobody else had any trouble, so there is nothing more to
// find out. That it hardly ever happened doesn't make it a matter of luck.
func TestSoldOutAtTheEnd(t *testing.T) {
	told := 0
	for seed := range int64(20) {
		w := newWorld(seed, healthy)
		w.url = func(step domain.ID, visitor int64) string { return fmt.Sprintf("/%s/%d", step, visitor%50) }
		w.broken = func(domain.ID, int64) bool { return false }
		in, theirs, last := w.input(5, 40, 0), 0, -1
		for i, r := range in.Requests {
			if r.URL == "/product/3" {
				theirs, last = theirs+1, i
			}
		}
		if theirs < 5 {
			continue
		}
		told++
		w.reqs[last].Failed, w.reqs[last].Status = true, 500
		w.broken = func(step domain.ID, visitor int64) bool { return step == "product" && visitor%50 == 3 }
		in.Requests = w.reqs
		a := w.settleOn(in, 60)
		st, why := a.StepByID("product"), a.Text[LangEnglish].Why
		if a.Outcome != OutcomeBug || st.Cause != CauseLasting || !slices.Equal(st.OnlyURLs, []string{"/product/3"}) || !strings.Contains(why, "By now it always fails for /product/3, alone as well, and for nothing else.") {
			t.Errorf("seed %d: %s, %s for %v: %s %s", seed, a.Outcome, st.Cause, st.OnlyURLs, a.Text[LangEnglish].Headline, why)
		}
		if st.After.Failed != 2 || st.After.Calls > 4 {
			t.Errorf("seed %d: %d of %d lone visitors met it", seed, st.After.Failed, st.After.Calls)
		}
		if found := Findings("run", &a, obs.Stats{}, nil); len(found) != 1 || found[0].Count != 1 || found[0].Cause != string(CauseLasting) {
			t.Errorf("seed %d: %+v", seed, found)
		}
	}
	if told < 10 {
		t.Errorf("only %d of 20 runs are about this", told)
	}
}

func sum(levels []Level) (bad int) {
	for _, l := range levels {
		bad += l.Failed + l.Slow
	}
	return bad
}

// TestSoldOutIsNotTheLoad: one product sells out, and a few of the other requests fail because of
// the load, but not enough for a break. What makes it one is the product, and not the load.
func TestSoldOutIsNotTheLoad(t *testing.T) {
	broke, copes := 0, 0
	for seed := range int64(20) {
		w := shelf{gives: 0.03, sold: 6, named: true}.open(seed)
		a := w.settle(5, 40, 60)
		st, en, ko := a.StepByID("product"), a.Text[LangEnglish], a.Text[LangKorean]
		if st.steady && strings.Contains(en.Why, " Separately, GET /product by now fails for /product/3, even alone (500).") {
			continue // the others failed right from the start, by chance, and that comes first then
		}
		if !st.AlwaysFails("/product/3") || st.Cause != CauseLasting || strings.Contains(en.Why, "not a bug") || !strings.Contains(en.Why, "By now it always fails for /product/3, alone as well") ||
			!strings.Contains(ko.Why, "지금은 /product/3 요청이 혼자여도 늘 실패해요.") || strings.Count(en.Why, "/product/3") != 1 || strings.Contains(en.Why, "and for nothing else") {
			t.Errorf("seed %d: %s, %s %s", seed, st.Cause, en.Headline, en.Why)
			continue
		}
		found := Findings("run", &a, obs.Stats{}, nil)
		if len(found) == 0 || found[0].Cause != string(CauseLasting) {
			t.Fatalf("seed %d: %+v", seed, found)
		}
		if a.Outcome == OutcomeBroke {
			broke++
			if len(found) != 2 || found[0].Category != domain.FindingBreaks || !strings.Contains(found[1].Text[LangEnglish], "by now fails for /product/3") || !strings.HasPrefix(en.Next[0], "See what these visits need that is gone: ") {
				t.Errorf("seed %d: %s %+v", seed, en.Next[0], found)
			}
		} else {
			copes++
		}
	}
	t.Logf("it broke in %d runs, and coped in %d", broke, copes)
	if broke < 5 || copes < 3 || broke+copes < 18 {
		t.Errorf("it broke in %d runs, and coped in %d", broke, copes)
	}
}

// TestTheOnlyAddress: there is only one, like that of a checkout. When all is used up, the answer
// is about the step, and not about that address.
func TestTheOnlyAddress(t *testing.T) {
	for seed := range int64(5) {
		w := shelf{}.open(seed)
		w.url = func(step domain.ID, _ int64) string { return "/" + string(step) }
		left := 200
		w.broken = func(step domain.ID, _ int64) bool {
			if step == "product" {
				left--
			}
			return step == "product" && left < 0
		}
		a := w.settle(5, 40, 60)
		st, why := a.StepByID("product"), a.Text[LangEnglish].Why
		if a.Outcome != OutcomeBroke || st.Cause != CauseLasting || st.AlwaysFails("/product") || !strings.Contains(why, "used something up") || strings.Contains(why, "always fails for") {
			t.Errorf("seed %d: %s, %s: %s", seed, a.Outcome, st.Cause, why)
		}
	}
}

// TestTwoBugsOfOneStep: a page fails now and then at any time, and always for one product. Both
// are bugs, and both are told. The one that more visitors meet comes first.
func TestTwoBugsOfOneStep(t *testing.T) {
	const runs = 20
	told := 0
	for seed := range int64(runs) {
		w := shelf{fails: 0.3, named: true}.open(seed)
		a := w.settle(5, 40, 60)
		st, en, ko := a.StepByID("product"), a.Text[LangEnglish], a.Text[LangKorean]
		if a.Outcome != OutcomeBug || !st.isBug() || len(st.OnlyURLs) > 0 {
			t.Errorf("seed %d: %s, %s: %s", seed, a.Outcome, st.Cause, en.Why)
			continue
		}
		found := Findings("run", &a, obs.Stats{}, nil)
		if !st.AlwaysFails("/product/3") {
			if len(found) != 1 {
				t.Errorf("seed %d: %+v", seed, found)
			}
			continue
		}
		told++
		all, theirs, others := w.tallies(st, time.Time{})
		if len(found) != 2 || found[0].Count != others || found[1].Count != theirs || found[1].Calls != all || strings.Contains(found[0].Text[LangEnglish], "/product/3") || !strings.Contains(found[1].Text[LangEnglish], "GET /product fails for /product/3, even alone") {
			t.Errorf("seed %d: %d errors of the product and %d others: %+v", seed, theirs, others, found)
		}
		if !strings.HasSuffix(en.Why, " And it always fails for /product/3.") || !strings.HasSuffix(ko.Why, " 그리고 /product/3 요청에서는 늘 실패해요.") || strings.Contains(en.Why, "Separately") {
			t.Errorf("seed %d: %s\n%s", seed, en.Why, ko.Why)
		}
	}
	if told < runs*3/4 {
		t.Errorf("both bugs are told in %d of %d runs", told, runs)
	}
}

// TestTheBugComesFirst: one product never works, and another one sells out while the page gives
// way. What is worth a sentence next to the break is the bug.
func TestTheBugComesFirst(t *testing.T) {
	w := shelf{slow: 0.6, named: true}.open(1)
	left := 5
	w.broken = func(step domain.ID, visitor int64) bool {
		if step != "product" || product(visitor) != 3 && product(visitor) != 7 {
			return false
		}
		if product(visitor) == 7 {
			left--
		}
		return product(visitor) == 3 || left < 0
	}
	in := w.input(5, 40, 0)
	for _, visitor := range []int64{17, 37, 13, 33, 1, 2, 4, 5, 6} { // product 3 twice, 7 twice, others
		w.visitBy(visitor, fmt.Sprint("again", visitor), Replay, w.reqs[len(w.reqs)-1].End.Add(time.Second), 0, 1)
	}
	in.Requests = w.reqs
	a := Analyze(in)
	st, why := a.StepByID("product"), a.Text[LangEnglish].Why
	if st.State != StateBroken || st.apart == nil || st.apart.Cause != CauseBug || fmt.Sprint(st.apart.OnlyURLs) != "[/product/3]" || !st.AlwaysFails("/product/3") {
		t.Fatalf("%s, %+v", st.State, st.apart)
	}
	if left := st.apart.apart; left == nil || left.Cause != CauseLasting || fmt.Sprint(left.OnlyURLs) != "[/product/7]" || !st.AlwaysFails("/product/7") {
		t.Errorf("%+v", left)
	}
	if !strings.Contains(why, "Separately, GET /product has a bug that has nothing to do with load: it fails for /product/3, even alone. Separately, GET /product by now fails for /product/7, even alone (500). So the run has used something up there, like its stock, or left something half done.") {
		t.Error(why)
	}
	var found []string
	for _, f := range Findings("run", &a, obs.Stats{}, nil) {
		if f.Where == "product" {
			found = append(found, fmt.Sprint(f.Category, " ", f.Cause, " ", f.Text[LangEnglish]))
		}
	}
	if len(found) != 3 || !strings.Contains(found[1], "/product/3") || !strings.Contains(found[2], "/product/7") {
		t.Errorf("what there is to fix: %q", found)
	}
}

// TestManyBrokenProducts: three of them are examples enough.
func TestManyBrokenProducts(t *testing.T) {
	a := shelf{slow: 0.6, named: true, dead: []int64{3, 7, 8, 11, 14}}.open(1).settle(20, 40, 60)
	en, ko := a.Text[LangEnglish].Why, a.Text[LangKorean].Why
	if st := a.StepByID("product"); a.Outcome != OutcomeBroke || st.apart == nil || st.apart.BrokenURLs != 5 || len(st.apart.OnlyURLs) != 3 {
		t.Fatalf("%s: %+v", a.Outcome, st.apart)
	}
	if !strings.Contains(en, "it fails for 5 addresses, such as /product/") || !strings.Contains(ko, " 외 주소 2개의 요청에서는 혼자여도 늘 실패해요.") {
		t.Errorf("%s\n%s", en, ko)
	}
}

// TestAskingAboutTheOthers: as soon as two lone visitors have met the product that never works,
// there is nothing more to find out about it. Those who come next tell how the others do.
func TestAskingAboutTheOthers(t *testing.T) {
	w := shelf{gives: 0.4, named: true, dead: []int64{3, 7}}.open(1)
	q := Questions(w.input(5, 40, 0))[0]
	at := w.reqs[len(w.reqs)-1].End
	come := func(visitor int64, status int) bool {
		at = at.Add(time.Second)
		return q.Add([]Request{{Step: "product", Phase: Replay, End: at, LatencyMs: 9, Status: status, Failed: status != 200, URL: w.url("product", visitor), Visitor: visitor, Session: fmt.Sprint("again", visitor)}})
	}
	theirs := func() map[int64][]int64 { // whose visits it would walk again, by what they are about
		about := make(map[int64][]int64)
		for _, session := range q.sessions {
			visitor := visitorOf(t, session)
			about[product(visitor)] = append(about[product(visitor)], visitor)
		}
		return about
	}
	before, first := q.known(), theirs()
	three, seven, others := first[3], first[7], first[5]
	if q.Step != "product" || len(three) < 3 || len(seven) < 2 || len(others) < 2 || len(first) < 10 {
		t.Fatalf("%s: %v", q.Step, first)
	}
	next := func(want Comer) int64 { // the visit that it would walk next
		session, who := q.Next()
		if who != want {
			t.Fatalf("%q by %d, want %d", session, who, want)
		}
		return visitorOf(t, session)
	}
	if !come(others[0], 200) || !come(three[0], 500) || len(theirs()[3]) == 0 || q.known().AgainCalls != 2 || q.known().AgainBad != 1 {
		t.Errorf("one lone visitor may have had bad luck: %v, %+v", theirs(), q.known())
	}
	// Somebody goes there once more to find out. Whether that visit gets there or not, the others
	// have their turn after it.
	if len(q.pending) != 1 || q.Settled() {
		t.Errorf("it doesn't wait for the answer: %v", q.pending)
	}
	if one, _, two := next(SameVisit), next(SomebodyElse), next(SameVisitor); product(one) != 3 || two != visitorOf(t, q.sessions[0]) || len(q.pending) > 0 {
		t.Errorf("the next ones are %d and %d", one, two)
	}
	if !come(three[1], 500) {
		t.Error("the second one says nothing")
	}
	same := func(a, b []int64) bool {
		return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
	}
	// Product 7 says the same whenever anybody asks for it, so nobody has to find that out.
	if next := theirs(); len(next[3]) > 0 || len(next[7]) > 0 || !same(next[5], others) {
		t.Errorf("two are enough, and the next are %v, first it was %v", next, first)
	}
	if now := q.known(); now.AfterCalls != 1 || now.AfterBad != 0 || now.CrowdCalls >= before.CrowdCalls || now.BeforeCalls != before.BeforeCalls {
		t.Errorf("before %+v\nnow %+v", before, now)
	}
	if come(three[2], 500) || q.known().AfterCalls != 1 {
		t.Errorf("the product counts for the others: %+v", q.known())
	}
	if come(seven[0], 500) || come(seven[1], 500) || q.known().AfterCalls != 1 || len(theirs()[7]) > 0 || len(theirs()[3]) > 0 {
		t.Errorf("one of the two counts for the others: %+v, %v", q.known(), theirs())
	}
	if !come(others[1], 200) || q.known().AfterCalls != 2 || q.known().AgainCalls != 2 || q.known().AfterBad != 0 {
		t.Errorf("another product does not: %+v", q.known())
	}

	// When a lone visitor has met it before the crowd, one more is enough, and comes first.
	w = shelf{gives: 0.4, named: true}.open(1)
	q = Questions(w.input(17, 40, 0))[0]
	at = w.reqs[len(w.reqs)-1].End
	if q.Step != "product" || len(theirs()[5]) == 0 || product(next(SameVisit)) != 3 || !come(three[0], 500) || len(theirs()[3]) > 0 {
		t.Errorf("%s: %v", q.Step, theirs())
	}
	// With two of them, nobody has to come for it at all.
	w = shelf{gives: 0.4, named: true}.open(1)
	q = Questions(w.input(37, 40, 0))[0]
	if q.Step != "product" || len(theirs()[5]) == 0 || len(theirs()[3]) > 0 || product(next(SameVisitor)) == 3 {
		t.Errorf("%s: %v", q.Step, theirs())
	}
}

func visitorOf(t *testing.T, session string) (visitor int64) {
	t.Helper()
	if _, err := fmt.Sscanf(session, "v%d", &visitor); err != nil {
		t.Fatal(err)
	}
	return visitor
}

// TestNothingIsLeftOutInSilence: only one lone visitor met the product that never works, and it
// is in none of the numbers that stand next to the answer. Then it has to say so.
func TestNothingIsLeftOutInSilence(t *testing.T) {
	left := 0
	for seed := range int64(10) {
		w := shelf{gives: 0.4, named: true}.open(seed)
		in := w.input(5, 40, 0)
		for _, visitor := range []int64{17, 1, 2, 4, 5, 6} { // the first one asks for product 3
			w.visitBy(visitor, fmt.Sprint("again", visitor), Replay, w.reqs[len(w.reqs)-1].End.Add(time.Second), 0, 1)
		}
		in.Requests = w.reqs
		a := Analyze(in)
		st, calls := a.StepByID("product"), 0
		for _, r := range w.reqs {
			if r.Step == "product" {
				calls++
			}
		}
		if st.State != StateBroken || st.Before.Calls+st.Crowd.Calls+st.After.Calls == calls {
			continue
		}
		left++
		if !st.AlwaysFails("/product/3") || !strings.Contains(a.Text[LangEnglish].Why, "it fails for /product/3, even alone") {
			t.Errorf("seed %d: %s", seed, a.Text[LangEnglish].Why)
		}
	}
	if left < 8 {
		t.Errorf("the product was left out in %d of 10 runs", left)
	}
}

// parted is a run of one step, given as what the requests for each address met in each part of it:
// alone, while hardly anybody was there, under load, and alone again. A dot is a good answer, an s
// a slow one, and an x is an error. Those for * go round forty addresses.
func parted(parts ...map[string]string) Input {
	at, visitor, round := newWorld(1, healthy).t0, int64(0), 0
	var reqs []Request
	for i, part := range parts {
		var some []Request
		for _, url := range slices.Sorted(maps.Keys(part)) {
			for _, met := range part[url] {
				visitor++
				r := Request{Step: "s", Phase: []Phase{Alone, Crowd, Crowd, Replay}[i], URL: url, Status: 200, LatencyMs: 5, Visitor: visitor, Session: fmt.Sprint("v", visitor)}
				if url == "/*" {
					r.URL = fmt.Sprint("/", round%40)
					round++
				}
				switch met {
				case 's':
					r.LatencyMs = 900
				case 'x':
					r.Status, r.Failed = 500, true
				}
				some = append(some, r)
			}
		}
		rand.New(rand.NewSource(1)).Shuffle(len(some), func(i, j int) { some[i], some[j] = some[j], some[i] })
		for _, r := range some {
			at = at.Add([]time.Duration{time.Second, 200 * time.Millisecond, 25 * time.Millisecond, time.Second}[i])
			r.End = at.Add(time.Duration(r.LatencyMs) * time.Millisecond)
			reqs = append(reqs, r)
		}
	}
	return Input{Steps: []StepInfo{{ID: "s", Label: "GET /things"}}, Requests: reqs, CrowdSent: true, CrowdSeconds: 40}
}

// TestSlowForEverybodyElse: hardly anybody asked for the one product that never works. But all errors
// are its own, and it was the answer: "Nothing broke, but it fails for /a", while every request for
// anything else took nearly a second.
func TestSlowForEverybodyElse(t *testing.T) {
	good, slow := strings.Repeat(".", 100), strings.Repeat("s", 400)
	for name, c := range map[string]struct {
		early, late, after string // what those met who asked for /a
		cause              Cause  // of what is told besides
		sure               bool
	}{
		"it never worked":       {"", "xx", "x", CauseBug, false},
		"two came alone":        {"", "x", "xx", CauseBug, true},
		"it worked for a while": {"..", "xx", "x", CauseLasting, false},
	} {
		in := parted(map[string]string{"/*": "............"}, map[string]string{"/*": good, "/a": c.early}, map[string]string{"/*": slow, "/a": c.late}, map[string]string{"/*": "....", "/a": c.after})
		all := judgeAll(in)
		w := newStepWork(in.Steps[0], in.Requests, all.curve, in.Rules.withDefaults())
		rest, _, sure := w.others(all.judge(w), in.Rules.withDefaults(), all.judge)
		st := all.steps[0]
		if rest == nil || sure != c.sure || st.State != StateBroken || st.Cause != CauseLoad || st.apart == nil || st.apart.Cause != c.cause || !st.AlwaysFails("/a") {
			t.Errorf("%s: sure %v, %s, %s, apart %+v", name, sure, st.State, st.Cause, st.apart)
		}
		if a := Analyze(in); a.Outcome != OutcomeBroke || !strings.Contains(a.Text[LangEnglish].Why, "/a") {
			t.Errorf("%s: %s: %s %s", name, a.Outcome, a.Text[LangEnglish].Headline, a.Text[LangEnglish].Why)
		}
	}
	// Without the load it is what it was: the answer.
	in := parted(map[string]string{"/*": "............"}, map[string]string{"/*": good}, map[string]string{"/*": strings.ReplaceAll(slow, "s", "."), "/a": "xx"}, map[string]string{"/*": "............", "/a": "x"})
	if a := Analyze(in); a.Outcome != OutcomeBug || !a.Steps[0].AlwaysFails("/a") || a.Steps[0].apart != nil {
		t.Errorf("%s: %s", a.Outcome, a.Text[LangEnglish].Headline)
	}
}

// TestTheLoadSaysTheSame: two in seven of the crowd get the very error that one product always gives.
// So what the crowd met there says little. But the errors of all lone visitors are its own.
func TestTheLoadSaysTheSame(t *testing.T) {
	good, load := strings.Repeat(".", 100), strings.Repeat("..x..x.", 57)
	for name, c := range map[string]struct {
		early, late, after string
		told               bool
	}{
		"nobody gets it":      {"", "x", "xx", true},
		"it never worked":     {"x", "xx", "xx", true},
		"one came alone":      {"", "xx", "x", false},
		"it works again":      {"", "xx", "x.x", false},
		"others fail as well": {"", "xxx", "xx", true},
	} {
		alone := map[string]string{"/*": "............", "/a": c.after}
		if name == "others fail as well" {
			alone["/b"] = "x"
		}
		in := parted(map[string]string{"/*": "............"}, map[string]string{"/*": good, "/a": c.early}, map[string]string{"/*": load, "/a": c.late}, alone)
		st := Analyze(in).Steps[0]
		if st.State != StateBroken || st.Cause != CauseLoad || (st.apart != nil) != c.told || st.AlwaysFails("/a") != c.told || st.AlwaysFails("/b") {
			t.Errorf("%s: %s, %s, apart %+v", name, st.State, st.Cause, st.apart)
		}
		if held := newStepWork(in.Steps[0], in.Requests, judgeAll(in).curve, in.Rules.withDefaults()).stuck(); len(held) > 0 {
			t.Errorf("%s: nobody can tell from what the crowd met: %v", name, held)
		}
	}
}

// TestBothAreToldBesides: two products never work, but only one of them was met alone, twice. The
// other one doesn't come back as part of what the load has done, and nobody knows what it does to
// somebody who is alone.
func TestBothAreToldBesides(t *testing.T) {
	good, slow := strings.Repeat(".", 100), strings.Repeat("s", 400)
	in := parted(map[string]string{"/*": "............"}, map[string]string{"/*": good}, map[string]string{"/*": slow, "/a": "x", "/b": "xx"}, map[string]string{"/*": "....", "/a": "xx"})
	st := Analyze(in).Steps[0]
	if st.State != StateBroken || st.Cause != CauseLoad || st.Symptom != SymptomSlow || !st.AlwaysFails("/a") || st.AlwaysFails("/b") || st.apart.BrokenURLs != 2 {
		t.Errorf("%s, %s, %s, apart %+v", st.State, st.Cause, st.Symptom, st.apart)
	}
}

// TestSuspect: "alone it worked 11 of 13 times, so it's the load" is right about the step. Whoever
// reads it should know that both errors were for the same thing.
func TestSuspect(t *testing.T) {
	const en = " The only errors of a lone visitor were for /a, so that one may have a fault of its own."
	const ko = " 혼자 보냈을 때 난 오류는 모두 /a 요청에서 나왔어요. 이 주소에는 따로 문제가 있을 수 있어요."
	good, busy := strings.Repeat(".", 100), strings.Repeat("..x", 134)
	fine := "...." // with more of them, nobody would doubt it, see TestOnlyOneFailsAlone
	for name, c := range map[string]struct {
		before, early, late, after map[string]string
		suspect                    string
	}{
		"both for one":             {map[string]string{"/*": fine, "/a": "xx"}, map[string]string{"/*": good}, map[string]string{"/*": busy, "/a": "x"}, map[string]string{"/*": fine}, "/a"},
		"one before, one after":    {map[string]string{"/*": fine, "/a": "x"}, map[string]string{"/*": good}, map[string]string{"/*": busy, "/a": "x"}, map[string]string{"/*": fine, "/a": "x"}, "/a"},
		"it worked, long ago":      {map[string]string{"/*": fine}, map[string]string{"/*": good, "/a": "."}, map[string]string{"/*": busy, "/a": "x"}, map[string]string{"/*": fine, "/a": "xx"}, "/a"},
		"only one of them":         {map[string]string{"/*": fine}, map[string]string{"/*": good}, map[string]string{"/*": busy, "/a": "x"}, map[string]string{"/*": fine, "/a": "x"}, ""},
		"for something else, too":  {map[string]string{"/*": fine, "/b": "x"}, map[string]string{"/*": good}, map[string]string{"/*": busy, "/a": "x"}, map[string]string{"/*": fine, "/a": "xx"}, ""},
		"it worked since":          {map[string]string{"/*": fine, "/a": "x"}, map[string]string{"/*": good, "/a": "."}, map[string]string{"/*": busy, "/a": "x"}, map[string]string{"/*": fine, "/a": "x"}, ""},
		"twice, and worked in all": {map[string]string{"/*": fine, "/a": "xx"}, map[string]string{"/*": good, "/a": "."}, map[string]string{"/*": busy, "/a": "x"}, map[string]string{"/*": fine}, ""},
		"it is the only one":       {map[string]string{"/a": fine}, map[string]string{"/a": good}, map[string]string{"/a": busy}, map[string]string{"/a": "xx"}, ""},
		"none at all":              {map[string]string{"/*": fine}, map[string]string{"/*": good}, map[string]string{"/*": busy, "/a": "x"}, map[string]string{"/*": fine}, ""},
	} {
		a := Analyze(parted(c.before, c.early, c.late, c.after))
		st := a.Steps[0]
		if a.Outcome != OutcomeBroke || st.apart != nil {
			t.Fatalf("%s: this is about a break and too few to be sure: %s, %s, %+v: %s", name, a.Outcome, st.Cause, st.apart, a.Text[LangEnglish].Why)
		}
		told, toldKo := strings.Contains(a.Text[LangEnglish].Why, en), strings.Contains(a.Text[LangKorean].Why, ko)
		if st.suspect != c.suspect || told != (c.suspect != "") || told != toldKo || !told && strings.Contains(a.Text[LangEnglish].Why, "fault of its own") {
			t.Errorf("%s: %q: %s\n%s", name, st.suspect, a.Text[LangEnglish].Why, a.Text[LangKorean].Why)
		}
	}
	for _, s := range []Step{{suspect: "/a", apart: &Step{}}, {suspect: "/a", OnlyURLs: []string{"/a"}}} {
		if text := suspectPhrase(LangEnglish, s); text != "" {
			t.Errorf("the answer names it already: %q", text)
		}
	}
}

// TestHowSureASuspectIs: lone visitors got errors for nothing but /a. That may be bad luck, or it
// is about who they were. What the crowd met there tells more, but not what those did who were
// picked for it.
func TestHowSureASuspectIs(t *testing.T) {
	type try struct {
		visitor int64
		url     string
		failed  bool
	}
	others := func(fails func(i int) bool) (crowd []try) { // of the crowd, who asked for something else
		for i := range 90 {
			crowd = append(crowd, try{int64(100 + i), fmt.Sprint("/", i%30), fails(i)})
		}
		return crowd
	}
	third, tenth := func(i int) bool { return i%3 == 0 }, func(i int) bool { return i%10 == 0 }
	fine := []try{{0, "/1", false}, {0, "/2", false}, {0, "/3", false}, {0, "/4", false}, {0, "/5", false}, {0, "/6", false}}
	twice := []try{{0, "/a", true}, {0, "/a", true}}
	three := []try{{1, "/a", true}, {2, "/a", true}, {3, "/a", true}}
	// The first of these fails for everybody who comes alone, and the second for one of them, and
	// for one of a crowd in which nearly everything fails.
	strongAndWeak := func(strong, weak string) (after []try) {
		for i := range 90 {
			after = append(after, try{0, fmt.Sprint("/", i), false})
		}
		return append(after, try{0, strong, true}, try{0, strong, true}, try{0, strong, true}, try{0, weak, true})
	}
	for name, c := range map[string]struct {
		crowd, after []try
		urls, sure   string
	}{
		// What they are called makes no difference.
		"a strong case and a weak one":       {slices.Concat(others(func(i int) bool { return !tenth(i) }), []try{{1, "/b", true}}), strongAndWeak("/a", "/b"), "[/a /b]", "[/a]"},
		"the other way round":                {slices.Concat(others(func(i int) bool { return !tenth(i) }), []try{{1, "/a", true}}), strongAndWeak("/b", "/a"), "[/b /a]", "[/b]"},
		"nobody of the crowd asked for it":   {others(third), slices.Concat(twice, fine), "[/a]", "[]"},
		"those who did failed as well":       {slices.Concat(others(third), three), slices.Concat(twice, fine), "[/a]", "[/a]"},
		"one of them didn't":                 {slices.Concat(others(third), three, []try{{4, "/a", false}}), slices.Concat(twice, fine), "[/a]", "[]"},
		"nearly everything failed":           {others(func(i int) bool { return !tenth(i) }), slices.Concat(twice, fine), "[/a]", "[]"},
		"they come again because they did":   {slices.Concat(others(tenth), three), slices.Concat(three, fine), "[/a]", "[]"},
		"four of them do":                    {slices.Concat(others(tenth), three, []try{{4, "/a", true}}), slices.Concat(three, []try{{4, "/a", true}}, fine), "[/a]", "[]"},
		"others did, and they are new there": {slices.Concat(others(tenth), three), slices.Concat(twice, fine), "[/a]", "[/a]"},
		// Every address has to be proven on its own.
		"one more had bad luck": {slices.Concat(others(tenth), three), slices.Concat(twice, fine, []try{{0, "/b", true}}), "[/a /b]", "[/a]"},
		"one more never works":  {slices.Concat(others(tenth), three, []try{{4, "/b", true}, {5, "/b", true}, {6, "/b", true}}), slices.Concat(twice, fine, []try{{0, "/b", true}}), "[/a /b]", "[/a /b]"},
		// The first error after it had worked may have been bad luck, and only what comes then isn't.
		"it worked, and one failed":   {slices.Concat(others(tenth), three, []try{{4, "/b", false}}), slices.Concat(twice, fine, []try{{0, "/b", true}}), "[/a /b]", "[/a]"},
		"it worked, and nobody since": {slices.Concat(others(tenth), []try{{4, "/a", false}}, three), slices.Concat(twice, fine), "[/a]", "[/a]"},
		"it worked in between":        {slices.Concat(others(tenth), three), slices.Concat(twice, fine, []try{{0, "/b", true}, {0, "/b", false}}), "[]", "[/a]"},
		"it worked, and two failed":   {slices.Concat(others(tenth), three, []try{{4, "/b", false}}), slices.Concat(twice, fine, []try{{0, "/b", true}, {0, "/b", true}}), "[/a /b]", "[/a]"},
		"or two of the crowd did":     {slices.Concat(others(tenth), []try{{4, "/a", false}, {1, "/a", true}, {2, "/a", true}}), slices.Concat([]try{{0, "/a", true}}, fine), "[/a]", "[]"},
	} {
		w := &stepWork{trouble: broken, limit: 1000, hit: make(map[int64]bool)}
		at := func(phase Phase, tries []try) (reqs []Request) {
			for _, try := range tries {
				reqs = append(reqs, Request{Phase: phase, Visitor: try.visitor, URL: try.url, Failed: try.failed, Status: map[bool]int{false: 200, true: 500}[try.failed]})
			}
			return reqs
		}
		w.crowd, w.after = at(Crowd, c.crowd), at(Replay, c.after)
		w.groups = []group{{from: 0, to: len(w.crowd)}}
		for _, r := range w.crowd {
			w.hit[r.Visitor] = w.hit[r.Visitor] || r.Failed
		}
		if urls, sure := w.suspects(0.05); fmt.Sprint(urls) != c.urls || fmt.Sprint(sure) != c.sure {
			t.Errorf("%s: %v, sure of %v, want %s and %s", name, urls, sure, c.urls, c.sure)
		}
	}
}

// TestOnlyOneFailsAlone: three of eleven lone visitors failed, all of them for /a. "There is a bug
// and the load makes it worse" was the answer. But the load has nothing to do with /a, and
// everything else works for a lone visitor.
func TestOnlyOneFailsAlone(t *testing.T) {
	good, busy := strings.Repeat(".", 100), strings.Repeat("xx.", 134)
	for name, c := range map[string]struct {
		before map[string]string
		early  string // what those met who asked for /a when hardly anybody was there
		after  map[string]string
		apart  Cause // of what is told besides, "" when there is nothing
	}{
		"it never worked":       {map[string]string{"/*": "...."}, "", map[string]string{"/*": "....", "/a": "xxx"}, CauseBug},
		"it worked for a while": {map[string]string{"/*": "...."}, ".", map[string]string{"/*": "....", "/a": "xxx"}, CauseLasting},
		"others fail as well":   {map[string]string{"/*": "...x", "/a": "x"}, "", map[string]string{"/*": "....", "/a": "x"}, ""},
		"it works again":        {map[string]string{"/*": "....", "/a": "xx"}, ".", map[string]string{"/*": "....", "/a": "x"}, ""},
		"nobody knows for what": {map[string]string{"/*": "...."}, "", map[string]string{"/*": "....", "": "xxx"}, ""},
	} {
		in := parted(c.before, map[string]string{"/*": good, "/a": c.early}, map[string]string{"/*": busy, "/a": "x"}, c.after)
		a := Analyze(in)
		st, en := a.Steps[0], a.Text[LangEnglish]
		if held := newStepWork(in.Steps[0], in.Requests, newLoadCurve(in), in.Rules.withDefaults()).stuck(); len(held) > 0 {
			t.Fatalf("%s: this is about too few to be sure otherwise: %v", name, held)
		}
		if a.Outcome != OutcomeBroke || (st.apart != nil) != (c.apart != "") || strings.Contains(en.Why, "fails for /a") != (c.apart != "") {
			t.Errorf("%s: %s, apart %+v: %s", name, a.Outcome, st.apart, en.Why)
		}
		if c.apart != "" && (st.Cause != CauseLoad || st.apart.Cause != c.apart || !st.AlwaysFails("/a") || !strings.Contains(en.Why, "So it's the load, not a bug. Separately, ")) {
			t.Errorf("%s: %s, apart %s: %s", name, st.Cause, st.apart.Cause, en.Why)
		}
	}
}

// TestWithoutAddresses: what is left is a run of its own.
func TestWithoutAddresses(t *testing.T) {
	in := shelf{gives: 0.4, named: true}.open(1).input(17, 40, 20)
	rules := in.Rules.withDefaults()
	var reqs []Request
	for _, r := range in.Requests {
		if r.Step == "product" {
			reqs = append(reqs, r)
		}
	}
	w := newStepWork(in.Steps[1], reqs, newLoadCurve(in), rules)
	rest := w.without(held{"/product/3": {}}, rules)
	gone := len(w.before) + len(w.crowd) + len(w.after)
	for _, part := range [][]Request{rest.before, rest.crowd, rest.after} {
		gone -= len(part)
		if slices.ContainsFunc(part, func(r Request) bool { return r.URL == "/product/3" }) {
			t.Error("a request to the address is still there")
		}
	}
	if gone < 10 || len(rest.before) != 16 {
		t.Errorf("%d are gone, and %d are left from before the crowd", gone, len(rest.before))
	}
	at := 0
	for _, g := range rest.groups {
		if g.from != at {
			t.Errorf("a group from %d follows one to %d", g.from, at)
		}
		at = g.to
	}
	if at != len(rest.crowd) || w.groups[len(w.groups)-1].to != len(w.crowd) {
		t.Errorf("the groups end at %d of %d", at, len(rest.crowd))
	}
}

// TestNearlyEveryOtherRequest: one product fails, and some of the others are slow. That is no
// break, but it isn't fine either.
func TestNearlyEveryOtherRequest(t *testing.T) {
	t.Parallel()
	const runs = 20
	for name, c := range map[string]struct {
		shelf
		nearly bool
		least  int
	}{
		"all others are fast":            {shelf{named: true}, false, runs},
		"a slow one now and then":        {shelf{slow: 0.004, named: true}, false, runs - 1},
		"some are slow":                  {shelf{slow: 0.08, named: true}, true, 5},
		"it sells out":                   {shelf{sold: 5, named: true}, false, 5},
		"it sells out, some are slow":    {shelf{sold: 5, slow: 0.08, named: true}, true, 2},
		"its own errors take their time": {shelf{named: true, refusing: 599}, false, runs},
	} {
		right := 0
		for seed := range int64(runs) {
			w := c.open(seed)
			if c.refusing == 599 {
				w.refusing = 0
				answer := w.answer
				w.answer = func(rng *rand.Rand, step domain.ID, v float64, after bool) (float64, int) {
					ms, status := answer(rng, step, v, after)
					if step == "product" && w.broken(step, int64(w.n)) {
						ms += 900
					}
					return ms, status
				}
			}
			a := w.settle(5, 40, 60)
			en, ko := a.Text[LangEnglish].Why, a.Text[LangKorean].Why
			st := a.StepByID("product")
			if a.Outcome != OutcomeBug || !st.AlwaysFails("/product/3") {
				continue
			}
			nearly, every := strings.Contains(en, "Nearly every other request to this step is fine."), strings.Contains(en, "Every other request to this step is fine.")
			nearlyKo, everyKo := strings.Contains(ko, "나머지 요청은 거의 다 괜찮아요."), strings.Contains(ko, "나머지 요청은 모두 괜찮아요.")
			if st.Cause == CauseLasting {
				every, everyKo = strings.Contains(en, "alone as well, and for nothing else."), strings.Contains(ko, "다른 요청은 괜찮아요.")
				nearly, nearlyKo = !every, !everyKo
			}
			if nearly == every || nearly != nearlyKo || every != everyKo || st.Cause == CauseLasting && c.sold == 0 {
				t.Fatalf("%s, seed %d: %s\n%s\n%s", name, seed, st.Cause, en, ko)
			}
			if nearly == c.nearly {
				right++
			}
		}
		if right < c.least {
			t.Errorf("%s: right in %d of %d runs", name, right, runs)
		}
		t.Logf("%s: right in %d", name, right)
	}
}

// TestARefusedProductNextToABreak: the server doesn't know one product. That is no bug of the
// page, and what to do about it is another thing than what to do about the load.
func TestARefusedProductNextToABreak(t *testing.T) {
	w := shelf{slow: 0.6, named: true, refusing: 404}.open(1)
	w.input(5, 40, 0)
	for _, visitor := range []int64{17, 37, 57, 1, 2, 4, 5, 6} { // the first three ask for product 3
		w.n++
		w.visitBy(visitor, fmt.Sprint("again", visitor), Replay, w.reqs[len(w.reqs)-1].End.Add(time.Second), 0, 1)
	}
	a := Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, CrowdSent: true, CrowdSeconds: 40})
	en, ko := a.Text[LangEnglish], a.Text[LangKorean]
	if st := a.StepByID("product"); a.Outcome != OutcomeBroke || st.apart == nil || st.apart.Fix != FixRequest || !st.AlwaysFails("/product/3") {
		t.Fatalf("%s: %+v, %+v\n%s\n%v", a.Outcome, st, st.apart, en.Why, en.Next)
	}
	if !strings.Contains(en.Why, " Separately, GET /product answers 404 for /product/3, even alone. This server doesn't have what these addresses ask for. ") || !strings.Contains(ko.Why, " 이와 별개로 GET /product 단계의 /product/3 요청에서는 혼자여도 늘 404로 답해요. 이 서버에는 그 주소가 가리키는 것이 없어요. ") ||
		!strings.Contains(en.Why, "fails for /product/3") && !strings.HasPrefix(en.Next[len(en.Next)-1], "GET /product: Use IDs that exist on this server") {
		t.Errorf("%s\n%v\n%s", en.Why, en.Next, ko.Why)
	}
}

// TestToBlameOrInDoubt: which ones are to blame themselves, by how the others did meanwhile, and
// for which somebody has to come once more.
func TestToBlameOrInDoubt(t *testing.T) {
	type tries struct {
		url       string
		good, bad int
	}
	lone, back := []tries{{"/b", 5, 0}}, []tries{{"/b", 5, 0}}
	for name, c := range map[string]struct {
		before, early, late, after []tries // each part in turns
		urls, ask                  string
	}{
		"it never works":              {lone, []tries{{"/b", 30, 0}, {"/a", 0, 4}}, nil, append(back, tries{"/a", 0, 2}), "/a", ""},
		"it was tried alone at first": {append(lone, tries{"/a", 0, 2}), []tries{{"/b", 30, 0}, {"/a", 0, 4}}, nil, back, "/a", ""},
		"the others fail now":         {lone, []tries{{"/b", 60, 0}, {"/a", 0, 6}}, []tries{{"/b", 20, 60}, {"/a", 0, 9}}, append(back, tries{"/a", 0, 1}), "/a", "/a"},
		"it worked for a while":       {lone, []tries{{"/b", 60, 0}, {"/a", 9, 0}}, []tries{{"/b", 60, 0}, {"/a", 0, 6}}, append(back, tries{"/a", 0, 1}), "/a", "/a"},
		"it works again":              {lone, []tries{{"/b", 60, 0}, {"/a", 0, 9}}, nil, append(back, tries{"/a", 1, 0}), "", ""},
		"nobody tried it alone":       {lone, []tries{{"/b", 60, 0}, {"/a", 0, 9}}, nil, back, "", ""},
		"twice in all":                {lone, []tries{{"/b", 60, 0}, {"/a", 0, 1}}, nil, append(back, tries{"/a", 0, 1}), "", "/a"},
		"everything fails by now":     {lone, []tries{{"/b", 60, 0}}, []tries{{"/b", 0, 60}, {"/a", 0, 9}}, []tries{{"/b", 0, 5}, {"/a", 0, 3}}, "", ""},
		"hardly any others":           {lone, []tries{{"/b", 200, 0}, {"/a", 2, 0}}, []tries{{"/b", 0, 400}, {"/a", 0, 1}}, []tries{{"/b", 0, 5}}, "", ""},
		"it is one of those that do":  {lone, []tries{{"/b", 60, 0}}, []tries{{"/b", 30, 60}, {"/a", 0, 6}}, append(back, tries{"/a", 0, 1}), "", "/a"},
		"nobody knows the addresses":  {lone, []tries{{"/b", 60, 0}, {"/a", 0, 9}, {"", 1, 0}}, nil, append(back, tries{"/a", 0, 2}), "", ""},
		"two of three":                {lone, []tries{{"/b", 60, 0}, {"/a", 0, 6}, {"/c", 0, 6}}, nil, append(back, tries{"/a", 0, 2}, tries{"/c", 0, 2}), "/a /c", ""},
		"a lone one before it worked": {append(lone, tries{"/a", 0, 1}), []tries{{"/b", 60, 0}, {"/a", 5, 0}}, []tries{{"/b", 60, 0}, {"/a", 0, 8}}, back, "/a", ""}, // but nobody has met it alone since, so it isn't told
		"it failed before it worked":  {lone, []tries{{"/b", 60, 0}, {"/a", 0, 6}}, []tries{{"/b", 60, 0}, {"/a", 3, 0}}, append(back, tries{"/a", 0, 1}), "", ""},
		"twice, and one of forty":     {lone, []tries{{"/p*", 400, 0}, {"/a", 0, 1}}, nil, []tries{{"/p*", 100, 0}, {"/a", 0, 1}}, "", "/a"},
		"four times, one of forty":    {lone, []tries{{"/p*", 400, 0}, {"/a", 0, 3}}, nil, []tries{{"/p*", 100, 0}, {"/a", 0, 1}}, "/a", "/a"},
		"once among thousands":        {lone, []tries{{"/b", 60, 0}, {"/a", 9, 0}}, nil, []tries{{"/b", 2000, 0}, {"/a", 0, 1}}, "", ""},
		"mostly lone visitors":        {lone, []tries{{"/b", 30, 0}, {"/a", 0, 1}}, nil, append(back, tries{"/a", 0, 3}), "/a", ""},
		"both kinds":                  {lone, []tries{{"/b", 60, 0}, {"/c", 6, 0}, {"/d", 6, 0}}, []tries{{"/b", 90, 0}, {"/a", 0, 7}, {"/c", 0, 7}}, append(back, tries{"/a", 0, 1}, tries{"/c", 0, 1}), "/a /c", "/a /c"},
		"there is only one":           {[]tries{{"/a", 5, 0}}, []tries{{"/a", 30, 60}}, nil, []tries{{"/a", 0, 1}}, "", ""},
	} {
		at := newWorld(1, healthy).t0
		var reqs []Request
		for i, part := range [][]tries{c.before, c.early, c.late, c.after} {
			var some []Request
			for _, s := range part {
				for n := range s.good + s.bad {
					url := strings.Replace(s.url, "*", fmt.Sprint(n%40), 1)
					some = append(some, Request{Step: "s", Phase: []Phase{Alone, Crowd, Crowd, Replay}[i], URL: url, LatencyMs: 5, Failed: n >= s.good})
				}
			}
			rand.New(rand.NewSource(1)).Shuffle(len(some), func(i, j int) { some[i], some[j] = some[j], some[i] })
			for _, r := range some {
				at = at.Add(100 * time.Millisecond)
				r.End = at
				reqs = append(reqs, r)
			}
		}
		in := Input{Steps: []StepInfo{{ID: "s"}}, Requests: reqs, CrowdSent: true}
		w := newStepWork(in.Steps[0], reqs, newLoadCurve(in), in.Rules.withDefaults())
		if urls, ask := slices.Sorted(maps.Keys(w.stuck())), w.inDoubt(); strings.Join(urls, " ") != c.urls || strings.Join(ask, " ") != c.ask {
			t.Errorf("%s: stuck %v, in doubt %v", name, urls, ask)
		}
	}
}

// TestABrokenProductMetLate: nobody asked for it in the first half of the crowd, so the page
// seems to have got worse. But the run can't have used up what has never worked.
func TestABrokenProductMetLate(t *testing.T) {
	const runs = 10
	for seed := range int64(runs) {
		w := newWorld(seed, healthy)
		late := func(step domain.ID, visitor int64) bool { return step == "product" && visitor > 300 && visitor%4 == 0 }
		w.broken = late
		w.url = func(step domain.ID, visitor int64) string {
			if late(step, visitor) {
				return "/product/9"
			}
			return fmt.Sprintf("/%s/%d", step, visitor%4)
		}
		a := w.settle(5, 40, 60)
		if st := a.StepByID("product"); a.Outcome != OutcomeBug || st.Cause != CauseBug || !st.AlwaysFails("/product/9") {
			t.Errorf("seed %d: %s, %s: %s", seed, a.Outcome, st.Cause, a.Text[LangEnglish].Why)
		}
	}
}

// TestSlowOnesBesides: those of the addresses themselves are none of the others, and a slow one
// among 200 is nothing to speak of.
func TestSlowOnesBesides(t *testing.T) {
	for slow, want := range map[int]int{20: 20, 1: 0} {
		w := &stepWork{limit: 100}
		for i := range 400 {
			r := Request{URL: fmt.Sprint("/product/", i%2), LatencyMs: 5}
			if r.URL == "/product/1" || i/2 < slow {
				r.LatencyMs = 500
			}
			w.crowd = append(w.crowd, r)
		}
		if n := w.slowBesides([]string{"/product/1"}, Rules{}.withDefaults()); n != want {
			t.Errorf("%d of the others were slow, and it says %d, want %d", slow, n, want)
		}
	}
}

// TestWhoFailedEarly: whoever failed before the step got worse meets something that was there
// from the start.
func TestWhoFailedEarly(t *testing.T) {
	w, at := &stepWork{}, newWorld(1, healthy).t0
	try := func(visitor int64, failed bool) Request {
		at = at.Add(100 * time.Millisecond)
		return Request{Visitor: visitor, End: at, LatencyMs: 5, Failed: failed, Status: map[bool]int{false: 200, true: 500}[failed]}
	}
	for visitor := range int64(40) {
		w.crowd = append(w.crowd, try(visitor+1, visitor == 2 || visitor == 3 || visitor >= 20))
	}
	w.after = []Request{try(3, true), try(4, false), try(25, true), try(26, true)}
	if c := w.weigh(20, 40, 20, true, Rules{}.withDefaults()); c.EarlyBad != 1 || c.AgainBad != 3 || c.AgainCalls != 4 {
		t.Errorf("of %d failures the second time %d had failed early, %+v", c.AgainBad, c.EarlyBad, c)
	}
}

// TestNoSampleOfTheOthers: two who failed in another way than most come again in any case. That they
// still do says nothing about how many others would.
func TestNoSampleOfTheOthers(t *testing.T) {
	w := &stepWork{limit: 1000}
	try := func(visitor int64, status int) Request {
		return Request{Visitor: visitor, Session: fmt.Sprint("v", visitor), LatencyMs: 5, Failed: status != 200, Status: status}
	}
	for visitor := range int64(200) {
		status := 200
		if visitor >= 100 {
			status = 503
		}
		if visitor%20 == 11 && visitor > 100 { // 111, 131, …
			status = 500
		}
		w.crowd = append(w.crowd, try(visitor+1, status))
	}
	for _, r := range w.crowd {
		if r.Failed {
			w.after = append(w.after, try(r.Visitor, 500))
		}
	}
	c := w.weigh(100, 200, 100, true, Rules{}.withDefaults())
	unlike := w.unlike()
	if len(unlike) != 2 || c.AgainCalls != 100 || c.LeadCalls != 3 || c.LeadBad != 3 { // and the very first
		t.Errorf("%v come in any case, %d of %d are no sample: %+v", unlike, c.LeadCalls, c.AgainCalls, c)
	}
	for _, session := range unlike {
		if at := slices.IndexFunc(w.crowd, func(r Request) bool { return r.Session == session }); w.crowd[at].Status != 500 || !w.called[w.crowd[at].Visitor] {
			t.Errorf("%s got a %d, and is a sample: %v", session, w.crowd[at].Status, !w.called[w.crowd[at].Visitor])
		}
	}
}

// TestTheVeryFirst: when nobody had failed before the step got worse, the first one who did comes
// again in any case. So that one is no sample of the others.
func TestTheVeryFirst(t *testing.T) {
	for name, c := range map[string]struct {
		failed         func(visitor int64) bool
		early, lead, n int
	}{
		"since it got worse": {func(visitor int64) bool { return visitor > 20 }, 0, 1, 2},
		"a bit later":        {func(visitor int64) bool { return visitor > 23 }, 0, 0, 0},
		"before that":        {func(visitor int64) bool { return visitor > 20 || visitor == 5 }, 0, 0, 0},
		"it is that one":     {func(visitor int64) bool { return visitor >= 20 }, 0, 0, 0},
	} {
		w := &stepWork{}
		try := func(visitor int64, failed bool) Request {
			return Request{Visitor: visitor, LatencyMs: 5, Failed: failed, Status: map[bool]int{false: 200, true: 500}[failed]}
		}
		for visitor := range int64(40) {
			w.crowd = append(w.crowd, try(visitor+1, c.failed(visitor+1)))
		}
		w.after = []Request{try(21, true), try(21, false), try(30, true), try(31, false)}
		got := w.weigh(20, 40, 20, true, Rules{}.withDefaults())
		if got.EarlyCalls != c.early || got.LeadBad != c.lead || got.LeadCalls != c.n {
			t.Errorf("%s: %d of %d of the first, %d early ones, %+v", name, got.LeadBad, got.LeadCalls, got.EarlyCalls, got)
		}
	}
}
