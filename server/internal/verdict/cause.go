package verdict

import "math"

// Counts is the A/B/A evidence for one step: how many requests went bad in the
// crowd, and how many when the visitor was alone before and after it.
type Counts struct {
	CrowdBad, CrowdCalls   int
	BeforeBad, BeforeCalls int
	AfterBad, AfterCalls   int
	// AgainBad and AgainCalls are the part of After that comes from walking those
	// very visits again that went wrong in the crowd. They tell much more than the
	// visits of others: a bug that only one product has shows up in every one.
	AgainBad, AgainCalls int
	// EarlyBad and EarlyCalls are the part of Again of those who had gone wrong before the step
	// got worse. What makes them fail again was there from the start, so the run hasn't used
	// anything up for them, and they say nothing about why it got worse.
	EarlyBad, EarlyCalls int
	// LeadBad and LeadCalls are the part of Again of those who come in any case, so that they are no
	// sample of the others: the very first who had trouble, if that was when the step got worse,
	// and two who failed in another way than most.
	LeadBad, LeadCalls int
	// SameBad and SameCalls are tries after the crowd that aren't in After: those at an address
	// that had just failed for another lone visitor. They tell about that address, and nothing
	// more about the step.
	SameBad, SameCalls int
	// FirstBad and FirstCalls are the part of Before and After that comes from visitors
	// who had not been at the step in any visit before. What goes wrong while an account
	// or a cache entry is made goes wrong for them only.
	FirstBad, FirstCalls int
	// GaveWay is set when the step clearly did better up to some point of the crowd than
	// from there on, rather than failing now and then all along.
	GaveWay bool
	// Late is set when the first failure of all came so late that whatever causes it can
	// hardly have been there from the start.
	Late bool
	// FineBad and FineCalls are the tries from before it got worse, if it did: those of the
	// lone visitors and those of the crowd up to that point. SinceBad and SinceCalls are those
	// of the crowd from there on.
	FineBad, FineCalls   int
	SinceBad, SinceCalls int
	// Refused is set when the server turned the requests down that went wrong. Whether that
	// is a bug depends on whether it does so whenever they come.
	Refused bool
	// Trend is what the climbing crowd itself says: the log of how much better "it
	// got worse with the load" explains its failures than "it failed at the same
	// rate from the first visitors on". 0 when it says nothing.
	Trend float64
}

const (
	// minTries is the fewest solo tries after which a bug is called settled. The
	// failures alone may be proven earlier; the extra tries are there to see
	// whether the crowd makes it worse.
	minTries = 10
	// maxTries caps how many replays are ever asked for. A failure so rare that
	// it needs more is reported as unclear.
	maxTries = 400
	// maxAgain is how many of those who come again are asked for, at the most, only to
	// tell whether a bug is one that newcomers meet, or that always the same visits do.
	maxAgain = 20
	// worseFactor: load is said to make a bug worse only when the crowd at least
	// doubles its rate. Smaller differences may be real but change nothing about
	// what to fix first.
	worseFactor = 2
)

// aloneBad and alone pool the two solo samples.
func (c Counts) aloneBad() int { return c.BeforeBad + c.AfterBad }
func (c Counts) alone() int    { return c.BeforeCalls + c.AfterCalls }

// after is how often a lone visitor has come to the step after the crowd.
func (c Counts) after() int { return c.AfterCalls + c.SameCalls }

// plus is what the counts would be after n more tries alone that all went well, taken in
// turns by those who come again and those who come for the first time, see Question.Next.
func (c Counts) plus(n int) Counts {
	c.AfterCalls += n
	c.AgainCalls += n - n/2
	c.FirstCalls += n / 2
	return c
}

// sinceTurn is the evidence without those who had gone wrong before the step got worse.
func (c Counts) sinceTurn() Counts {
	c.AfterBad, c.AfterCalls = c.AfterBad-c.EarlyBad, c.AfterCalls-c.EarlyCalls
	c.AgainBad, c.AgainCalls = c.AgainBad-c.EarlyBad, c.AgainCalls-c.EarlyCalls
	c.EarlyBad, c.EarlyCalls = 0, 0
	return c
}

func share(bad, n int) float64 {
	if n == 0 {
		return 0
	}
	return float64(bad) / float64(n)
}

// Cause answers "load or bug?" with at most alpha chance of a wrong claim. Two
// things have to be proven, each against luck:
//
//   - The crowd makes it worse: "alone it works, but for a hiccup" explains the
//     lone tries far better than "alone it fails like in the crowd".
//   - It fails alone: the other way round.
//
// Far better means 1/alpha times as likely. The usual tests do not fit here. The
// replays go on until the question is settled, so the numbers are looked at after
// every single one, and a test that is right 95% of the time at one look is right
// much less often after fifty: simulated runs blamed a plain bug on the load in 11%
// of all cases. A likelihood ratio keeps its promise whenever one stops looking
// (Ville's inequality), so it is what decides here.
func (c Counts) Cause(alpha float64) Cause {
	if c.keepsFailing(alpha) {
		return CauseLasting
	}
	failsAlone := c.failsAlone(alpha)
	switch worse := c.crowdIsWorse(alpha); {
	case worse && failsAlone:
		return CauseBoth
	case worse:
		return CauseLoad
	case failsAlone:
		return CauseBug
	default:
		return CauseUnclear
	}
}

// keepsFailing reports whether the step worked at first, and no longer does although the
// crowd has gone.
func (c Counts) keepsFailing(alpha float64) bool {
	if !c.GaveWay && c.Trend < 0 {
		return false // it was no better at first
	}
	// Those who come again were picked for having failed, so the others tell how everybody
	// fares now. Where it got worse was picked as well, for the difference it makes, hence
	// the higher bar.
	if FisherLess(c.FineBad, c.FineCalls, c.AfterBad-c.AgainBad, c.AfterCalls-c.AgainCalls) <= alpha/5 {
		return true
	}
	// When only some visits go wrong again and again, it is a bug that comes with them: one
	// product, one account. Unless there was none at first. Then the run has used up what
	// they need, or left something half done.
	return c.Late && c.dependsOnWho(alpha) || c.isNew(alpha) && c.sinceTurn().dependsOnWho(alpha)
}

// isNew reports whether what goes wrong again and again can't have been there from the start.
// So many of the visits since the step got worse meet it that more would have before.
func (c Counts) isNew(alpha float64) bool {
	c = c.sinceTurn()
	bad, n, worse := c.AgainBad-c.LeadBad, c.AgainCalls-c.LeadCalls, share(c.SinceBad, c.SinceCalls)
	if !c.GaveWay || share(bad, n)*worse <= share(c.FineBad, c.FineCalls) {
		return false
	}
	// If it had met the same share of the visits all along, it would be in as many of those from
	// before, and that share of the bad ones since then would be its own. No share explains both.
	both := func(p float64) float64 { return logLikely(c.FineBad, c.FineCalls, p) + logLikely(bad, n, p/worse) }
	lo, hi := 0.0, worse
	for range 50 {
		if a, b := lo+(hi-lo)/3, hi-(hi-lo)/3; both(a) < both(b) {
			lo = a
		} else {
			hi = b
		}
	}
	return both((lo+hi)/2)-logBest(c.FineBad, c.FineCalls)-logBest(bad, n) <= math.Log(alpha/5)
}

// crowdIsWorse reports whether the crowd is proven to fail more often than a lone
// visitor. Every way in which a lone visitor might meet the same bug has to be ruled out:
// as often as everybody, always the same visitors, or each of them the first time only.
func (c Counts) crowdIsWorse(alpha float64) bool {
	c = c.sinceTurn()
	bad, n := c.aloneBad(), c.alone()
	// Those who come again were picked for having failed. How often a lone visitor fails is for
	// the others to say, if there are any.
	others, calls := bad-c.AgainBad, n-c.AgainCalls
	often := share(others, calls)
	if calls == 0 {
		often = share(bad, n)
	}
	if n == 0 || c.CrowdBad == 0 || share(c.CrowdBad, c.CrowdCalls) < worseFactor*math.Max(often, share(c.FirstBad, c.FirstCalls)) {
		return false
	}
	// Alone it may work but for a hiccup, or have a milder form of the problem.
	works := func(bad, n int) float64 {
		return logMix(0.8, logLikely(bad, n, nuisanceRate), 0.2, logLikely(bad, n, c.mild()))
	}
	// There may be a bug besides that a few visits meet at any time. Those who come again are
	// such visits or not, and nobody knows how many of them are.
	fine := logMix(0.8, works(bad, n), 0.2, works(others, calls)+logAny(c.AgainBad, c.AgainCalls))
	return c.Trend+fine-max(c.logLikeCrowd(bad, n), c.logLikeWho(), c.logLikeFirst()) >= -math.Log(alpha)
}

// dependsOnWho reports whether the visits that went wrong are proven to go wrong
// again, so that the bug lies in who comes or what they send, and neither in chance nor in
// the crowd. When nearly everybody in the crowd failed, a single visit that works alone
// speaks against chance; it must not speak for this.
func (c Counts) dependsOnWho(alpha float64) bool {
	bad, n := c.aloneBad(), c.alone()
	others := math.Max(c.logLikeCrowd(bad, n), logLikely(bad, n, nuisanceRate))
	return math.Max(c.logLikeWho(), c.logLikeMess())-others >= -math.Log(alpha)
}

// onlyTheFirstTime reports whether visitors are proven to meet the problem when they come
// for the first time, and not when they come again.
func (c Counts) onlyTheFirstTime(alpha float64) bool {
	return c.FirstBad > 0 && c.logLikeFirst()-math.Max(c.logLikeCrowd(c.aloneBad(), c.alone()), c.logLikeWho()) >= -math.Log(alpha)
}

// maybeNewcomers reports whether a few more tries may tell that only newcomers meet the
// bug: nobody who came again has met it so far.
func (c Counts) maybeNewcomers(alpha float64) bool {
	left := maxAgain - c.AgainCalls
	return left > 0 && c.AgainBad == 0 && !c.onlyTheFirstTime(alpha) && c.plus(2*left).onlyTheFirstTime(alpha)
}

// maybeTheirs reports whether a few more tries may tell what the server has against the
// requests that it turns down: is it always the same visits, or whatever comes along?
func (c Counts) maybeTheirs(alpha float64) bool {
	return c.Refused && c.AgainCalls < maxAgain && !c.dependsOnWho(alpha) && !c.byChance(alpha)
}

// maybeLoad reports whether a few more tries may tell that the load makes the bug worse. It
// looks like that when the step had clearly done better at first.
func (c Counts) maybeLoad(alpha float64) bool { return c.GaveWay && c.TriesLeft(alpha) > 0 }

// maybeLasting reports whether a few more tries may tell that the run has left something behind:
// most of those who had trouble since the step got worse still have it.
func (c Counts) maybeLasting() bool {
	since := c.sinceTurn()
	return c.GaveWay && since.AgainCalls < maxAgain && since.AgainBad*2 > since.AgainCalls
}

// byChance reports whether those who had met the problem are proven to fare no worse than
// others when they come again.
func (c Counts) byChance(alpha float64) bool {
	return c.logLikeCrowd(c.aloneBad(), c.alone())-c.logLikeWho() >= -math.Log(alpha)
}

// mild is a failure rate halfway, in orders of magnitude, between a hiccup and the
// crowd's.
func (c Counts) mild() float64 {
	return math.Sqrt(nuisanceRate * math.Max(nuisanceRate, share(c.CrowdBad, c.CrowdCalls)))
}

// failsAlone reports whether a lone visitor is proven to meet the problem more
// often than the hiccup every healthy server has now and then.
func (c Counts) failsAlone(alpha float64) bool {
	bad, n := c.aloneBad(), c.alone()
	if bad == 0 || math.Max(share(bad, n), share(c.FirstBad, c.FirstCalls)) <= nuisanceRate {
		return false
	}
	// As often as everybody in the crowd, less often but still too often, or
	// depending on who comes or on whether it is for the first time.
	fails := logMix(
		0.5, logMix(0.8, c.logLikeCrowd(bad, n), 0.2, logLikely(bad, n, c.mild())),
		0.5, logMix(0.5, c.logLikeWho(), 0.5, c.logLikeFirst()))
	return math.Max(0, -c.Trend)+fails-logLikely(bad, n, nuisanceRate) >= -math.Log(alpha)
}

// trend weighs "at some point of the climb it got clearly worse" against "it was
// like this from the start". bad tells for every request of the climb, in order,
// whether it went wrong; the point is looked for every step requests. Neither the
// rates nor the point are known, so both sides are averaged over all of them.
func trend(bad []bool, step int) float64 {
	total := 0
	for _, b := range bad {
		if b {
			total++
		}
	}
	n := len(bad)
	if total == 0 || step <= 0 || n < 2*step {
		return 0
	}
	points, sum, top := 0, 0.0, math.Inf(-1)
	var terms []float64
	early := 0
	for i := 0; i < n; i++ {
		if i > 0 && i%step == 0 && n-i >= step {
			points++
			if late := total - early; share(late, n-i) >= worseFactor*share(early, i) {
				t := logAny(early, i) + logAny(late, n-i)
				terms = append(terms, t)
				top = math.Max(top, t)
			}
		}
		if bad[i] {
			early++
		}
	}
	flat := logAny(total, n)
	if len(terms) == 0 {
		return -maxTrend
	}
	for _, t := range terms {
		sum += math.Exp(t - top)
	}
	return math.Max(-maxTrend, math.Min(maxTrend, top+math.Log(sum/float64(points))-flat))
}

// maxTrend caps how much the climb may contribute, so that the lone tries always
// have a say: exp(3) is 20 to 1.
const maxTrend = 3

// logLikely is the log-likelihood of a row of n tries with the given number of bad
// ones when each goes bad with probability p.
func logLikely(bad, n int, p float64) float64 {
	return float64(bad)*math.Log(p) + float64(n-bad)*math.Log1p(-p)
}

// logLikeCrowd is the same for "at the rate of the crowd". That rate is itself only
// known from CrowdCalls requests, so it is averaged over every value they allow;
// two failures in ten prove much less than two hundred in a thousand.
func (c Counts) logLikeCrowd(bad, n int) float64 {
	a, b := float64(c.CrowdBad)+0.5, float64(c.CrowdCalls-c.CrowdBad)+0.5
	return logBeta(a+float64(bad), b+float64(n-bad)) - logBeta(a, b)
}

// againRate is how often a visit goes wrong once more if it has a reason of its own.
const againRate = 0.8

// logLikeWho is the same for "it depends on who comes": a visit that went wrong
// nearly always goes wrong again, anybody else runs into it as often as the crowd.
func (c Counts) logLikeWho() float64 {
	return logLikely(c.AgainBad, c.AgainCalls, againRate) + c.logLikeCrowd(c.aloneBad()-c.AgainBad, c.alone()-c.AgainCalls)
}

// logLikeMess is the same for "it takes the crowd to get into it, and then it stays": an order
// that was left half made. Nobody else runs into it alone.
func (c Counts) logLikeMess() float64 {
	return logLikely(c.AgainBad, c.AgainCalls, againRate) + logLikely(c.aloneBad()-c.AgainBad, c.alone()-c.AgainCalls, nuisanceRate)
}

// logLikeFirst is the same for "only the first time": who has never been there runs into
// it as often as the crowd, and nobody does again.
func (c Counts) logLikeFirst() float64 {
	return c.logLikeCrowd(c.FirstBad, c.FirstCalls) + logLikely(c.aloneBad()-c.FirstBad, c.alone()-c.FirstCalls, nuisanceRate)
}

// logBest is the same at the rate that explains them best.
func logBest(bad, n int) float64 {
	if bad == 0 || bad == n {
		return 0
	}
	return logLikely(bad, n, float64(bad)/float64(n))
}

// logAny is the same when nothing is known about the rate.
func logAny(bad, n int) float64 {
	return logBeta(float64(bad)+0.5, float64(n-bad)+0.5) - logBeta(0.5, 0.5)
}

func logBeta(a, b float64) float64 {
	x, _ := math.Lgamma(a)
	y, _ := math.Lgamma(b)
	z, _ := math.Lgamma(a + b)
	return x + y - z
}

// logMix is the logarithm of p*e^x + q*e^y.
func logMix(p, x, q, y float64) float64 {
	x, y = x+math.Log(p), y+math.Log(q)
	top := math.Max(x, y)
	return top + math.Log(math.Exp(x-top)+math.Exp(y-top))
}

// Settled reports whether more replays could still change the answer.
func (c Counts) Settled(alpha float64) bool {
	switch c.Cause(alpha) {
	case CauseLasting:
		return true
	case CauseLoad:
		return !c.maybeLasting()
	case CauseBug, CauseBoth:
		return c.alone() >= minTries && !c.maybeNewcomers(alpha) && !c.maybeTheirs(alpha) && !c.maybeLoad(alpha) && !c.maybeLasting()
	default:
		return c.alone() >= maxTries || c.TriesLeft(alpha) == 0
	}
}

// TriesLeft is how many more clean solo tries in a row would prove the failure
// needs the crowd. It is 0 when the question is already answered, or when the
// failure is so rare that no reasonable number of tries would answer it.
func (c Counts) TriesLeft(alpha float64) int {
	most := maxTries - c.alone()
	if most <= 0 || c.crowdIsWorse(alpha) || !c.plus(most).crowdIsWorse(alpha) {
		return 0
	}
	lo, hi := 0, most // invariant: lo is not enough, hi is
	for hi-lo > 1 {
		if mid := (lo + hi) / 2; c.plus(mid).crowdIsWorse(alpha) {
			hi = mid
		} else {
			lo = mid
		}
	}
	return hi
}
