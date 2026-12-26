package verdict

import (
	"math"
	"sort"
)

// logChoose returns ln(n choose k), or -Inf when the choice is impossible.
func logChoose(n, k int) float64 {
	if k < 0 || k > n {
		return math.Inf(-1)
	}
	a, _ := math.Lgamma(float64(n) + 1)
	b, _ := math.Lgamma(float64(k) + 1)
	c, _ := math.Lgamma(float64(n-k) + 1)
	return a - b - c
}

// binomTail is P(X >= k) for X ~ Binomial(n, p): how surprising it is to see at
// least k bad requests out of n when each goes bad with probability p.
func binomTail(k, n int, p float64) float64 {
	switch {
	case k <= 0:
		return 1
	case k > n, p <= 0:
		return 0
	case p >= 1:
		return 1
	}
	lp, lq := math.Log(p), math.Log1p(-p)
	sum := 0.0
	for i := k; i <= n; i++ {
		sum += math.Exp(logChoose(n, i) + float64(i)*lp + float64(n-i)*lq)
	}
	return math.Min(1, sum)
}

// FisherLess is the one-sided Fisher exact test for two samples: the
// probability of seeing at most badA failures in the nA tries of sample A if A
// and B really failed at the same rate. A small value means A fails less often
// than B by more than chance explains. It needs no minimum sample size and no
// normal approximation, which is why it is used for the small samples a run
// against one visitor produces.
func FisherLess(badA, nA, badB, nB int) float64 {
	if nA == 0 || nB == 0 {
		return 1
	}
	total, bad := nA+nB, badA+badB
	if bad == 0 {
		return 1
	}
	den := logChoose(total, bad)
	lo := bad - nB
	if lo < 0 {
		lo = 0
	}
	sum := 0.0
	for x := lo; x <= badA; x++ {
		sum += math.Exp(logChoose(nA, x) + logChoose(nB, bad-x) - den)
	}
	return math.Min(1, sum)
}

// quantile returns the nearest-rank q-quantile of xs, which need not be sorted.
// An empty input yields 0.
func quantile(xs []float64, q float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	rank := int(math.Ceil(q * float64(len(s))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(s) {
		rank = len(s)
	}
	return s[rank-1]
}
