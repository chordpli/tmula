package verdict

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

// failing is a question about a step at which n visitors in a row had trouble in the crowd. It
// got worse with the visitor number turn, counted from 0.
func failing(n, turn int) *Question {
	w := &stepWork{trouble: broken, limit: 1000, turn: turn, hit: make(map[int64]bool), early: make(map[int64]bool)}
	for i := range n {
		w.crowd = append(w.crowd, Request{Step: "cart", Session: fmt.Sprint("v", i), Visitor: int64(i + 1), Status: 500, Failed: true})
		w.hit[int64(i+1)], w.early[int64(i+1)] = true, i < turn
	}
	q := &Question{Step: "cart", rules: Rules{}.withDefaults()}
	q.ask(w, Counts{CrowdBad: 90, CrowdCalls: 100, BeforeCalls: 10, FirstCalls: 10, GaveWay: true, FineCalls: 100, SinceBad: 90, SinceCalls: 100})
	return q
}

// TestWhoComesAgain: the first few of those who had trouble may well have met the same, so the
// next ones come from all over the crowd. Two from before it got worse come as well.
func TestWhoComesAgain(t *testing.T) {
	for _, c := range []struct {
		n, turn, least int
		early          []string // in the second and the fourth place
	}{
		{110, 10, 4, []string{"v0", "v1"}},
		{110, 1, 2, []string{"v0"}},
		{100, 0, 2, []string{"v0"}}, // the first of all may have met something else than the load
		{12, 10, 4, []string{"v0", "v1"}},
		{3, 3, 2, nil}, // it never got worse
		{1, 0, 1, nil},
	} {
		q, name := failing(c.n, c.turn), fmt.Sprintf("%d with trouble, %d of them early", c.n, c.turn)
		if q.least != c.least || len(q.sessions) != c.n {
			t.Errorf("%s: at least %d of %d", name, q.least, len(q.sessions))
		}
		for i, want := range c.early {
			if got := q.sessions[2*i+1]; got != want {
				t.Errorf("%s: %s is number %d, want %s", name, got, 2*i+2, want)
			}
		}
		if sorted := slices.Sorted(slices.Values(q.sessions)); len(slices.Compact(sorted)) != c.n {
			t.Errorf("%s: somebody comes twice before all have come: %v", name, q.sessions)
		}
	}
	for n := 1; n <= 300; n++ {
		list, place := make([]string, n), make(map[string]int)
		for i := range list {
			list[i] = fmt.Sprint(i)
			place[list[i]] = i
		}
		got := spread(list)
		if first := slices.Compact(slices.Sorted(slices.Values(got))); len(got) != n || len(first) != n {
			t.Fatalf("%d of them: %v", n, got)
		}
		if n < 10 {
			continue
		}
		// The first five leave no gap of more than a third.
		at := []int{-1, n}
		for _, s := range got[:5] {
			at = append(at, place[s])
		}
		slices.Sort(at)
		for i := range at[1:] {
			if gap := at[i+1] - at[i]; 3*gap > n+1 {
				t.Fatalf("%d of them: a gap of %d between the first five of %v", n, gap, got)
			}
		}
	}
}

// TestTheEarlyOnesComeInAnyCase: the load is the answer after five clean visits, but whoever had
// trouble before it rose may have met something else.
func TestTheEarlyOnesComeInAnyCase(t *testing.T) {
	for turn, want := range map[int]int{0: 5, 1: 5, 10: 7} {
		q, visits, came := failing(110, turn), 0, []string{}
		for ; !q.Settled() && visits < 50; visits++ {
			session, who := q.Next()
			r := Request{Step: "cart", Phase: Replay, Status: 200, LatencyMs: 5}
			if who == SameVisitor {
				came = append(came, session)
				if _, err := fmt.Sscanf(session, "v%d", &r.Visitor); err != nil {
					t.Fatal(err)
				}
				r.Visitor++
			}
			q.Add([]Request{r})
		}
		if visits != want || !slices.Contains(came, "v0") || turn > 1 && !slices.Contains(came, "v1") {
			t.Errorf("%d had trouble early: settled after %d visits, by %v, want %d", turn, visits, came, want)
		}
	}
}

// TestOnceMoreForTheSame: the load is the answer, but then a product fails for a lone visitor. The
// question waits until somebody new has been sent there. If that one gets stuck on the way, it
// goes on without knowing.
func TestOnceMoreForTheSame(t *testing.T) {
	w := shelf{gives: 0.4, named: true}.open(1)
	q := Questions(w.input(5, 40, 0))[0]
	come := func(id int64, failed bool) {
		var visitor int64
		for _, session := range q.sessions { // one of those who come again
			if visitor = visitorOf(t, session); product(visitor) == id {
				break
			}
		}
		r := Request{Step: q.Step, Phase: Replay, LatencyMs: 9, Status: 200, URL: w.url(q.Step, visitor), Failed: failed, Visitor: visitor}
		if failed {
			r.Status = 500
		}
		q.Add([]Request{r})
	}
	for id := range int64(20) {
		if id != 3 {
			_, _ = q.Next()
			come(id, false)
		}
	}
	if !q.Settled() || len(q.pending) > 0 {
		t.Fatalf("all are fine alone, but it isn't settled: %+v, waiting for %v", q.known(), q.pending)
	}
	come(3, true)
	if q.Settled() || len(q.pending) != 1 {
		t.Fatalf("one failure may be bad luck, and nobody is sent there again: %v", q.pending)
	}
	for who := SameVisitor; who != SameVisit; {
		_, who = q.Next()
	}
	come(5, false)
	if !q.Settled() || len(q.pending) > 0 {
		t.Errorf("somebody has been sent there, and another one is to go: %v", q.pending)
	}
}

// TestSomeBrokenProductsAreQuicklyTold: whoever comes again asks for one of them. The second time
// for the same one is no news about the page, but nobody has to come once more because of that.
func TestSomeBrokenProductsAreQuicklyTold(t *testing.T) {
	dead := []int64{3, 7, 11, 13, 17}
	for seed := range int64(10) {
		w := shelf{named: true, dead: dead}.open(seed)
		a := w.settle(5, 40, 60)
		tries := 0
		for _, r := range w.reqs {
			if r.Phase == Replay && r.Step == "product" {
				tries++
			}
		}
		st := a.StepByID("product")
		working := slices.ContainsFunc(st.OnlyURLs, func(url string) bool {
			return !slices.ContainsFunc(dead, func(id int64) bool { return url == fmt.Sprint("/product/", id) })
		})
		if st.Cause != CauseBug || working || tries > 12 {
			t.Errorf("seed %d: %s for %v after %d tries", seed, st.Cause, st.OnlyURLs, tries)
		}
	}
}

// TestAskOnWhileSomethingMayBeLeft: that nobody else has any trouble alone speaks for the load.
// But if those who had some still do, it has left something behind, and a few more can tell.
func TestAskOnWhileSomethingMayBeLeft(t *testing.T) {
	c := Counts{CrowdBad: 90, CrowdCalls: 100, SinceBad: 90, SinceCalls: 100, BeforeCalls: 20, AfterCalls: 14, AgainCalls: 3, FirstCalls: 31, GaveWay: true, FineCalls: 25, Trend: 3}
	if got := c.Cause(0.05); got != CauseLoad || !c.Settled(0.05) {
		t.Fatalf("all are fine alone, and it is %q, settled %v", got, c.Settled(0.05))
	}
	c.AfterBad, c.AgainBad, c.AfterCalls, c.AgainCalls = 1, 1, 12, 1
	if got := c.Cause(0.05); got != CauseLoad || c.Settled(0.05) {
		t.Fatalf("the only one who came again still has trouble, and it is %q, settled %v", got, c.Settled(0.05))
	}
	worse := c
	worse.AfterBad, worse.AgainBad, worse.AfterCalls, worse.AgainCalls = 3, 3, 14, 3
	if got := worse.Cause(0.05); got != CauseLasting || !worse.Settled(0.05) {
		t.Errorf("all three still have it, and it is %q, settled %v", got, worse.Settled(0.05))
	}
	c.AfterCalls, c.AgainCalls = 14, 3
	if got := c.Cause(0.05); got != CauseLoad || !c.Settled(0.05) {
		t.Errorf("the next two are fine, and it is %q, settled %v", got, c.Settled(0.05))
	}
	// Three of four still have it, and so it goes on. That is no reason to ask for ever.
	for n, want := range map[int]bool{12: true, maxAgain - 1: true, maxAgain: false, 60: false} {
		c.AgainBad, c.AgainCalls = n*3/4, n
		if got := c.maybeLasting(); got != want {
			t.Errorf("%d have come again: ask on %v, want %v", n, got, want)
		}
	}
}

// TestAMessIsNoBrokenProduct: under load some orders are left half done, and those visitors can't
// get on any more. Everybody else can, also with the same products. Now and then it happens before
// there is much load, and that doesn't make it a bug that was there all along.
func TestAMessIsNoBrokenProduct(t *testing.T) {
	const runs = 20
	for _, shop := range []shelf{{gives: 0.25}, {gives: 0.6}, {gives: 0.4, fails: 0.03}} {
		shop.named, shop.dead = true, []int64{}
		right := 0
		for seed := range int64(runs) {
			w, stuck := shop.open(seed), make(map[int64]bool)
			w.deal = func(step domain.ID, visitor int64, status int) int {
				switch {
				case step != "product":
				case stuck[visitor]:
					return 500
				case status >= 400:
					stuck[visitor] = true
				}
				return status
			}
			a := w.settle(5, 40, 40)
			st, en, ko := a.StepByID("product"), a.Text[LangEnglish].Why, a.Text[LangKorean].Why
			if len(st.OnlyURLs) > 0 || st.apart != nil {
				t.Errorf("%+v, seed %d blames a product: %s", shop, seed, en)
			}
			if st.Cause != CauseLasting {
				continue
			}
			right++
			who, whoKo := "At first it worked for everybody. ", "처음에는 모두 괜찮았어요. "
			if st.evidence.FineBad > 0 {
				who, whoKo = "At first it worked for nearly everybody. ", "처음에는 거의 모두 괜찮았어요. "
			}
			if st.usedUp() && (!strings.Contains(en, who) || !strings.Contains(ko, whoKo)) {
				t.Errorf("%+v, seed %d, %d of %d had trouble at first: %s %s", shop, seed, st.evidence.FineBad, st.evidence.FineCalls, en, ko)
			}
		}
		if right < runs*9/10 {
			t.Errorf("%+v: told in %d of %d runs", shop, right, runs)
		}
	}
}

// TestSomeProductsNextToABreak: a few products of a hundred never work, and the page gives way to
// the load. Neither has the run used anything up, nor did nothing break.
func TestSomeProductsNextToABreak(t *testing.T) {
	const runs, products = 12, 100
	for _, dead := range []int{2, 3, 10} {
		got := make(map[string]int)
		for seed := range int64(runs) {
			w := newWorld(seed, func(rng *rand.Rand, step domain.ID, v float64, after bool) (float64, int) {
				ms, status := healthy(rng, step, v, after)
				if step == "product" && v > 15 && rng.Float64() < 0.25 {
					status = 503
				}
				return ms, status
			})
			bad := rand.New(rand.NewSource(seed + 7)).Perm(products)[:dead]
			which := func(visitor int64) int { return int(visitor * 7919 % products) }
			w.url = func(step domain.ID, visitor int64) string { return fmt.Sprintf("/%s/%d", step, which(visitor)) }
			w.broken = func(step domain.ID, visitor int64) bool {
				return step == "product" && slices.Contains(bad, which(visitor))
			}
			a := w.settle(5, 40, 40)
			st := a.StepByID("product")
			got[fmt.Sprintf("%s, %s", a.Outcome, st.Cause)]++
			for p := range products {
				if url := fmt.Sprintf("/product/%d", p); st.AlwaysFails(url) && !slices.Contains(bad, p) {
					t.Errorf("%d broken, seed %d: blames %s", dead, seed, url)
				}
			}
		}
		if got["broke, load"] < runs-1 {
			t.Errorf("%d of %d products are broken: %v", dead, products, got)
		}
	}
}
