package verdict

import (
	"math"
)

const (
	// lull is how many seconds without trouble still belong to the same spell of it.
	lull = 3.0
	// luck is the chance below which a row of good answers is a recovery, and no luck.
	luck = 0.01
	// enduring is how many seconds trouble has to last before the load is blamed for it
	// although the step had stood the very same load before. Garbage collections, restarts
	// and what else a computer does on the side are over by then, as a rule.
	enduring = 8.0
	// fewest is how many requests have to go wrong together before it is worth a word.
	fewest = 3
)

// stumble is trouble that a step had once and for a short time, although it stood the
// same load before or after. It may be a pause of the server, or of anything else on the
// way. Whatever it was, it was not too much load.
type stumble struct {
	second float64 // when it began, since the crowd came
	lasted float64 // seconds
	bad, n int     // requests in the meantime
	// before is for how long the step had stood the same load. It is set when the run
	// ended before anybody could see the trouble pass.
	before float64
	// cut is set when the user stopped the run as soon as the trouble began. Nobody knows
	// what would have become of it.
	cut bool
}

// Stumbled reports whether all the trouble a step had is over and forgiven, because it
// didn't take the load to cause it.
func (s Step) Stumbled() bool { return s.stumble != nil && !s.stumble.cut }

// spell is a stretch of the crowd in which a step was in trouble. It goes from the first
// to the last of the requests that went wrong with hardly a good one in between.
type spell struct{ from, to, bad int }

// spells splits the trouble a step had into the times at which it came.
func (w *stepWork) spells() []spell {
	var bad []int
	for i, r := range w.crowd {
		if w.bad(r) {
			bad = append(bad, i)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	first, last := bad[0], bad[len(bad)-1]
	fine := 1 - share(len(bad), last-first+1)
	out := []spell{{first, first, 1}}
	for _, i := range bad[1:] {
		s := &out[len(out)-1]
		if w.crowd[i].start().Sub(w.crowd[s.to].start()).Seconds() <= lull || math.Pow(fine, float64(i-s.to-1)) > luck {
			s.to = i
			s.bad++
			continue
		}
		out = append(out, spell{i, i, 1})
	}
	return out
}

// passed reports whether the trouble was over before the load left: what came after it went
// too well for luck. after are those requests, and bad is how many of them went wrong, too.
func (w *stepWork) passed(s spell, curve *loadCurve) (over bool, bad, after int) {
	last := 0.0
	bad, after, last = w.under(s.to+1, len(w.crowd), curve)
	still := (float64(s.bad) + 0.5) / float64(s.to-s.from+2) // how often it goes wrong if nothing has changed
	over = last-w.second(s.to, curve) >= oneMoment && 1-binomTail(bad+1, after, still) < luck
	return over, bad, after
}

// under counts the requests from one to before another that came before the load left, and
// tells in which second the last of them did.
func (w *stepWork) under(from, to int, curve *loadCurve) (bad, n int, last float64) {
	for i := from; i < to; i++ {
		at := w.second(i, curve)
		if at > curve.arrived {
			break
		}
		if n++; w.bad(w.crowd[i]) {
			bad++
		}
		last = at
	}
	return bad, n, last
}

// second is when a request of the crowd was sent, in seconds since the crowd came.
func (w *stepWork) second(i int, curve *loadCurve) float64 {
	return w.crowd[i].start().Sub(curve.t0).Seconds()
}

// stumbled reports the one time a step was in trouble, or nil when there is more to it:
// trouble that comes back, that goes on, or that began with a load the step had not met
// before and did not get used to.
func (w *stepWork) stumbled(curve *loadCurve, rules Rules) *stumble {
	if curve.atOnce > 0 {
		return nil
	}
	var s spell
	for _, x := range w.spells() {
		if x.bad > s.bad {
			s = x
		}
	}
	n := s.to - s.from + 1
	if s.bad < fewest || binomTail(s.bad, n, nuisanceRate) >= luck {
		return nil
	}
	badBefore, before, _ := w.under(0, s.from, curve)
	over, badAfter, after := w.passed(s, curve)
	if binomTail(badBefore+badAfter, before+after, nuisanceRate) <= rules.Alpha {
		return nil // it goes wrong at other times, too
	}
	from := w.second(s.from, curve)
	out := &stumble{second: from, lasted: w.second(s.to, curve) - from, bad: s.bad, n: n}
	if out.lasted >= enduring {
		return nil
	}
	if over {
		return out
	}
	if out.cut = w.cut && curve.arrived-from < oneMoment && share(s.bad, n) >= 0.5; out.cut {
		return out
	}
	// Nobody saw it pass. It is a stumble all the same if the step had stood this load for
	// longer than the trouble lasted: the load alone can't be it. But not when the server
	// was down and out.
	if w.down() {
		return nil
	}
	since := from
	if w.climbs {
		since = from - curve.climb
	}
	if since > out.lasted {
		out.before = since
		return out
	}
	return nil
}
