package verdict

import (
	"math"
	"testing"
)

func TestBinomTail(t *testing.T) {
	cases := []struct {
		k, n int
		p    float64
		want float64
	}{
		{0, 10, 0.5, 1},
		{11, 10, 0.5, 0},
		{10, 10, 0.5, math.Pow(0.5, 10)},
		{1, 20, 0.02, 1 - math.Pow(0.98, 20)},
		{2, 3, 0.5, 0.5},
	}
	for _, c := range cases {
		if got := binomTail(c.k, c.n, c.p); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("binomTail(%d,%d,%v) = %v, want %v", c.k, c.n, c.p, got, c.want)
		}
	}
}

func TestFisherLess(t *testing.T) {
	// Hand-checked: P(X=0) with 0/3 against 3/3 is 1/C(6,3) = 1/20.
	if got := FisherLess(0, 3, 3, 3); math.Abs(got-0.05) > 1e-9 {
		t.Errorf("0/3 vs 3/3 = %v, want 0.05", got)
	}
	// Fisher's own tea-tasting table, 1/4 against 3/4: 17/70.
	if got := FisherLess(1, 4, 3, 4); math.Abs(got-17.0/70) > 1e-9 {
		t.Errorf("1/4 vs 3/4 = %v, want %v", got, 17.0/70)
	}
	if got := FisherLess(0, 0, 3, 3); got != 1 {
		t.Errorf("no tries must prove nothing, got %v", got)
	}
	if got := FisherLess(0, 5, 0, 5); got != 1 {
		t.Errorf("no failures must prove nothing, got %v", got)
	}
}

func TestQuantile(t *testing.T) {
	xs := []float64{5, 1, 4, 2, 3}
	if got := quantile(xs, 0.5); got != 3 {
		t.Errorf("median = %v, want 3", got)
	}
	if xs[0] != 5 {
		t.Error("quantile must not reorder its input")
	}
	if got := quantile(nil, 0.5); got != 0 {
		t.Errorf("empty = %v, want 0", got)
	}
}

func TestCause(t *testing.T) {
	const alpha = 0.05
	cases := []struct {
		name string
		c    Counts
		want Cause
	}{
		{"broke in the crowd, clean alone", Counts{CrowdBad: 30, CrowdCalls: 100, BeforeCalls: 10, AfterCalls: 20}, CauseLoad},
		{"three clean tries prove nothing about an 8% failure", Counts{CrowdBad: 10, CrowdCalls: 125, AfterCalls: 3}, CauseUnclear},
		{"enough clean tries for an 8% failure", Counts{CrowdBad: 10, CrowdCalls: 125, BeforeCalls: 10, AfterCalls: 70}, CauseLoad},
		{"an 8% failure that only came with the load", Counts{CrowdBad: 10, CrowdCalls: 125, BeforeCalls: 10, AfterCalls: 10, Trend: 3}, CauseLoad},
		{"an 8% failure that was there from the start", Counts{CrowdBad: 10, CrowdCalls: 125, BeforeCalls: 10, AfterCalls: 40, Trend: -3}, CauseUnclear},
		{"fails alone at the same rate", Counts{CrowdBad: 10, CrowdCalls: 125, BeforeCalls: 10, BeforeBad: 1, AfterCalls: 60, AfterBad: 6}, CauseBug},
		{"fails alone at the same rate, from the start", Counts{CrowdBad: 10, CrowdCalls: 125, BeforeCalls: 10, BeforeBad: 1, AfterCalls: 15, AfterBad: 1, Trend: -3}, CauseBug},
		{"fails alone, far more in the crowd", Counts{CrowdBad: 60, CrowdCalls: 125, BeforeCalls: 20, BeforeBad: 2, AfterCalls: 80, AfterBad: 10}, CauseBoth},
		{"two failures in ten prove less than two hundred in a thousand", Counts{CrowdBad: 2, CrowdCalls: 10, AfterCalls: 18}, CauseUnclear},
		{"two hundred in a thousand", Counts{CrowdBad: 200, CrowdCalls: 1000, AfterCalls: 18}, CauseLoad},
		{"worked before, dead after", Counts{CrowdBad: 60, CrowdCalls: 100, BeforeCalls: 10, AfterCalls: 10, AfterBad: 10, GaveWay: true}, CauseLasting},
		{"the visits that failed fail again, the step never gave way", Counts{CrowdBad: 3, CrowdCalls: 300, BeforeCalls: 10, AfterCalls: 10, AfterBad: 10, AgainCalls: 10, AgainBad: 10}, CauseBug},
		{"one product in 25 is broken, and most replays are about other steps", Counts{CrowdBad: 20, CrowdCalls: 511, BeforeCalls: 7, AfterCalls: 17, AfterBad: 3, AgainCalls: 3, AgainBad: 3, Trend: -2}, CauseBug},
		{"nearly all failed in the crowd, and those who come again are fine", Counts{CrowdBad: 223, CrowdCalls: 233, BeforeCalls: 5, AfterCalls: 5, AgainCalls: 3, FirstCalls: 3, GaveWay: true, FineCalls: 6}, CauseLoad},
		{"all failed in the crowd, and nobody does alone", Counts{CrowdBad: 233, CrowdCalls: 233, BeforeCalls: 5, AfterCalls: 15, AgainCalls: 10, GaveWay: true, Late: true, FineCalls: 5}, CauseLoad},
		{"the visits that failed are fine alone", Counts{CrowdBad: 60, CrowdCalls: 125, BeforeCalls: 5, AfterCalls: 8, AgainCalls: 6}, CauseLoad},
		{"only those who had been there before are fine alone", Counts{CrowdBad: 20, CrowdCalls: 125, BeforeCalls: 5, AfterCalls: 60, AgainCalls: 60}, CauseUnclear},
		{"those who had been there before, and newcomers as well", Counts{CrowdBad: 20, CrowdCalls: 125, BeforeCalls: 5, AfterCalls: 60, AgainCalls: 30}, CauseLoad},
		{"newcomers fail alone, too", Counts{CrowdBad: 20, CrowdCalls: 125, BeforeCalls: 5, AfterBad: 4, AfterCalls: 60, AgainCalls: 30, Trend: -2}, CauseBug},
		{"worked before, one in two fails after", Counts{CrowdBad: 60, CrowdCalls: 100, BeforeCalls: 10, AfterBad: 10, AfterCalls: 20, AgainBad: 5, AgainCalls: 10, GaveWay: true, FineCalls: 200}, CauseLasting},
		{"the visits that failed fail again, others don't, and it had worked at first", Counts{CrowdBad: 12, CrowdCalls: 100, BeforeCalls: 5, AfterBad: 5, AfterCalls: 10, AgainBad: 5, AgainCalls: 5, GaveWay: true, FineCalls: 100}, CauseLasting},
		{"some visits always fail, and all others only in the crowd", Counts{CrowdBad: 251, CrowdCalls: 420, BeforeCalls: 5, AfterBad: 3, AfterCalls: 5, AgainBad: 3, AgainCalls: 3, EarlyBad: 3, GaveWay: true, FineBad: 3, FineCalls: 49, Trend: 3}, CauseBoth},
		{"one in four fails in the crowd, and some did before it got worse", Counts{CrowdBad: 104, CrowdCalls: 410, BeforeCalls: 5, AfterBad: 4, AfterCalls: 7, AgainBad: 4, AgainCalls: 4, EarlyBad: 4, GaveWay: true, FineBad: 6, FineCalls: 93, Trend: 3}, CauseBoth},
		{"the same, but whoever fails had come later", Counts{CrowdBad: 104, CrowdCalls: 410, BeforeCalls: 5, AfterBad: 6, AfterCalls: 9, AgainBad: 6, AgainCalls: 6, GaveWay: true, FineBad: 6, FineCalls: 93, Trend: 3}, CauseLasting},
		{"four of them could be bad luck", Counts{CrowdBad: 104, CrowdCalls: 410, BeforeCalls: 5, AfterBad: 4, AfterCalls: 7, AgainBad: 4, AgainCalls: 4, GaveWay: true, FineBad: 6, FineCalls: 93, Trend: 3}, CauseBoth},
		{"whoever failed still does, and nobody else has any trouble alone", Counts{CrowdBad: 233, CrowdCalls: 393, BeforeCalls: 5, AfterBad: 2, AfterCalls: 4, AgainBad: 2, AgainCalls: 2, GaveWay: true, FineCalls: 71, Trend: 3}, CauseLasting},
		{"only the very first one still does", Counts{CrowdBad: 233, CrowdCalls: 393, BeforeCalls: 5, AfterBad: 1, AfterCalls: 5, AgainBad: 1, AgainCalls: 3, LeadBad: 1, LeadCalls: 1, GaveWay: true, FineCalls: 71, Trend: 3}, CauseLoad},
		{"one of three does, and it may have been there before", Counts{CrowdBad: 360, CrowdCalls: 400, BeforeCalls: 5, AfterBad: 1, AfterCalls: 5, AgainBad: 1, AgainCalls: 3, GaveWay: true, FineCalls: 20, Trend: 3}, CauseLoad},
		{"one slow answer in five, a clean crowd", Counts{CrowdCalls: 141, BeforeCalls: 5, BeforeBad: 1, AfterCalls: 2}, CauseUnclear},
		{"broke in the crowd, one hiccup alone", Counts{CrowdBad: 60, CrowdCalls: 125, BeforeCalls: 5, BeforeBad: 1, AfterCalls: 20}, CauseLoad},
		{"one hiccup alone, too few tries to tell", Counts{CrowdBad: 25, CrowdCalls: 125, BeforeCalls: 5, BeforeBad: 1, AfterCalls: 5}, CauseUnclear},
		{"never tried alone", Counts{CrowdBad: 60, CrowdCalls: 100}, CauseUnclear},
		{"always fails, with or without load", Counts{CrowdBad: 100, CrowdCalls: 100, BeforeCalls: 5, BeforeBad: 5}, CauseBug},
	}
	for _, c := range cases {
		// Unless the case says otherwise, everybody who comes alone comes for the first time.
		if c.c.FirstCalls == 0 {
			c.c.FirstBad, c.c.FirstCalls = c.c.aloneBad()-c.c.AgainBad, c.c.alone()-c.c.AgainCalls
		}
		if c.c.FineCalls == 0 {
			c.c.FineBad, c.c.FineCalls = c.c.BeforeBad, c.c.BeforeCalls
		}
		if c.c.GaveWay {
			c.c.SinceBad, c.c.SinceCalls = c.c.CrowdBad, c.c.CrowdCalls
		}
		if got := c.c.Cause(alpha); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestIsNew: is what goes wrong again and again since the step got worse in more visits than
// before? Nobody knows from a few tries alone how many have it.
func TestIsNew(t *testing.T) {
	for _, c := range []struct {
		name string
		c    Counts
		want bool
	}{
		{"nobody had it, and now all have", Counts{FineCalls: 100, SinceBad: 60, SinceCalls: 100, AgainBad: 3, AgainCalls: 3}, true},
		{"one of them had it before", Counts{FineBad: 2, FineCalls: 100, SinceBad: 60, SinceCalls: 100, AgainBad: 5, AgainCalls: 5}, true},
		{"it never got worse", Counts{Trend: -1, FineCalls: 100, SinceBad: 60, SinceCalls: 100, AgainBad: 3, AgainCalls: 3}, false},
		{"nobody has come again", Counts{FineCalls: 100, SinceBad: 60, SinceCalls: 100}, false},
		{"one in ten had it, and one in five of the bad ones has", Counts{FineBad: 10, FineCalls: 100, SinceBad: 50, SinceCalls: 100, AgainBad: 1, AgainCalls: 5}, false},
		{"the same, but nothing was wrong with the first few", Counts{FineCalls: 8, SinceBad: 50, SinceCalls: 100, AgainBad: 1, AgainCalls: 5}, false},
		{"as many had it before", Counts{FineBad: 40, FineCalls: 100, SinceBad: 60, SinceCalls: 100, AgainBad: 3, AgainCalls: 5}, false},
		{"hardly anybody has it any more", Counts{FineBad: 40, FineCalls: 100, SinceBad: 60, SinceCalls: 100, AgainBad: 1, AgainCalls: 20}, false},
		{"only those from before have it", Counts{FineBad: 2, FineCalls: 100, SinceBad: 60, SinceCalls: 100, AgainBad: 3, AgainCalls: 4, EarlyBad: 3, EarlyCalls: 3}, false},
		{"two in a row", Counts{FineCalls: 50, SinceBad: 60, SinceCalls: 100, AgainBad: 2, AgainCalls: 2}, true},
		{"the very first and one more", Counts{FineCalls: 50, SinceBad: 60, SinceCalls: 100, AgainBad: 2, AgainCalls: 2, LeadBad: 1, LeadCalls: 1}, false},
	} {
		c.c.GaveWay, c.c.Trend = c.c.Trend == 0, 0
		if got := c.c.isNew(0.05); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestDependsOnWho: the same visits go wrong again and again. The others may be fine alone, or run
// into it as often as in the crowd.
func TestDependsOnWho(t *testing.T) {
	for _, c := range []struct {
		name string
		c    Counts
		want bool
	}{
		{"they do, and nobody else", Counts{CrowdBad: 40, CrowdCalls: 100, AfterBad: 5, AfterCalls: 15, AgainBad: 5, AgainCalls: 5}, true},
		{"they do, and so do others, as in the crowd", Counts{CrowdBad: 40, CrowdCalls: 100, AfterBad: 15, AfterCalls: 30, AgainBad: 5, AgainCalls: 5}, true},
		{"nobody does", Counts{CrowdBad: 40, CrowdCalls: 100, AfterCalls: 15, AgainCalls: 5}, false},
		{"all do, but in the crowd nearly everybody did", Counts{CrowdBad: 98, CrowdCalls: 100, AfterBad: 5, AfterCalls: 6, AgainBad: 5, AgainCalls: 5}, false},
		{"once", Counts{CrowdBad: 40, CrowdCalls: 100, AfterBad: 1, AfterCalls: 2, AgainBad: 1, AgainCalls: 1}, false},
	} {
		if got := c.c.dependsOnWho(0.05); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTrend(t *testing.T) {
	flags := func(bad ...int) []bool { // share of bad requests per 20, in percent
		var out []bool
		for _, percent := range bad {
			for i := 0; i < 20; i++ {
				out = append(out, i*100 < percent*20)
			}
		}
		return out
	}
	for _, c := range []struct {
		name     string
		bad      []bool
		min, max float64
	}{
		{"works, then breaks", flags(0, 0, 0, 0, 0, 40, 40, 50), maxTrend, maxTrend},
		{"works, then fails a little", flags(0, 0, 0, 0, 0, 10, 10, 10), 0.5, maxTrend},
		{"fails evenly from the start", flags(10, 5, 10, 10, 5, 10, 10, 5), -maxTrend, -1},
		{"breaks and recovers", flags(80, 40, 0, 0, 0, 0, 0, 0), -maxTrend, -maxTrend},
		{"never fails", flags(0, 0, 0, 0), 0, 0},
		{"too short to say", flags(0), 0, 0},
	} {
		if got := trend(c.bad, 20); got < c.min || got > c.max {
			t.Errorf("%s: got %.2f, want %.2f to %.2f", c.name, got, c.min, c.max)
		}
	}
}

// TestAskOnWhileItMayBeTheLoadAsWell: a bug is proven, but the step had clearly done better at
// first. "Nothing broke" would be a guess as long as a few more lone visitors can tell.
func TestAskOnWhileItMayBeTheLoadAsWell(t *testing.T) {
	c := Counts{CrowdBad: 97, CrowdCalls: 421, BeforeCalls: 5, AfterBad: 3, AfterCalls: 5, AgainBad: 3, AgainCalls: 3, EarlyBad: 3, FirstCalls: 7, FineBad: 2, FineCalls: 55}
	if got := c.Cause(0.05); got != CauseBug || !c.Settled(0.05) {
		t.Fatalf("a bug that was there all along is settled, got %q, %v", got, c.Settled(0.05))
	}
	c.GaveWay = true
	left := c.TriesLeft(0.05)
	if got := c.Cause(0.05); got != CauseBug || left == 0 || c.Settled(0.05) {
		t.Fatalf("got %q with %d tries left, settled %v", got, left, c.Settled(0.05))
	}
	if more := c.plus(left); !more.crowdIsWorse(0.05) || !more.Settled(0.05) {
		t.Errorf("after %d more it is %q, settled %v", left, more.Cause(0.05), more.Settled(0.05))
	}
}

func TestTriesLeftSettlesTheQuestion(t *testing.T) {
	c := Counts{CrowdBad: 10, CrowdCalls: 125, BeforeCalls: 8, FirstCalls: 8}
	left := c.TriesLeft(0.05)
	if left <= 0 {
		t.Fatalf("an 8%% failure with 8 solo tries must need more, got %d", left)
	}
	if got := c.plus(left).Cause(0.05); got != CauseLoad {
		t.Errorf("after the promised %d clean tries the cause is %q, want load", left, got)
	}
	if !c.plus(left).Settled(0.05) {
		t.Error("the promised tries must settle it")
	}
	if got := c.plus(left - 1).Cause(0.05); got != CauseUnclear {
		t.Errorf("one try fewer must still be unclear, got %q", got)
	}
	// One stray failure in a thousand can't be settled by any sane number of tries.
	if got := (Counts{CrowdBad: 1, CrowdCalls: 1000}).TriesLeft(0.05); got != 0 {
		t.Errorf("a hopeless question must not promise an answer, got %d", got)
	}
}
