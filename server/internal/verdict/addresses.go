package verdict

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

// One product out of a thousand never works. That is a bug of its own. It must not hide that the
// whole step gives way under load, and it isn't the reason for that either. So a step with such
// addresses is judged once more without them, and if it gives way all the same, that is the
// answer. If it doesn't, they are, even when something else goes wrong now and then. This file
// tells the two apart.

// coincidence is how unlikely it has to be that an address failed every time although nothing is
// wrong with it.
const coincidence = 0.001

// inDoubt are the addresses at which everybody has failed lately, and one of them was alone. That
// may have been bad luck. Another lone visitor can tell, unless all of them fail by now.
func (w *stepWork) inDoubt() []string {
	type story struct{ bad, alone int } // the failures since it last worked, and how many of them lone visitors met
	lately, down := make(map[string]*story), 0
	for _, r := range slices.Concat(w.before, w.after) {
		if r.Failed {
			lately[r.URL] = &story{}
		}
	}
	for _, r := range w.after {
		if r.Failed {
			down++
		}
	}
	if len(lately) == 0 || w.addresses()[""] || lately[""] != nil || 2*down > len(w.after) {
		return nil
	}
	for _, r := range slices.Concat(w.before, w.crowd, w.after) {
		switch s := lately[r.URL]; {
		case s == nil:
		case !r.Failed:
			*s = story{}
		default:
			if s.bad++; r.Phase != Crowd {
				s.alone++
			}
		}
	}
	var out []string
	for url, s := range lately {
		if s.alone == 1 && s.bad > 1 {
			out = append(out, url)
		}
	}
	sortURLs(out, func(url string) int { return lately[url].bad })
	return out
}

// held are the addresses that nobody gets any more: since when, and what they say instead.
type held map[string]hold

type hold struct {
	from time.Time // the zero time for one that has never worked
	how  way
	sure bool // there is no doubt, even if no lone visitor has asked for it
}

func (h held) has(r Request) bool {
	s, ok := h[r.URL]
	return ok && !r.start().Before(s.from)
}

// stuck are the addresses that nobody gets any more once they have failed in one certain way,
// which a lone visitor has met, too: a product whose order was left half made says 409 ever
// since. The others tell how likely that answer was at the time. What the load does to an
// address passes.
func (w *stepWork) stuck() held {
	ways := make(map[way]bool)
	for _, r := range slices.Concat(w.before, w.after) {
		if r.Failed {
			ways[r.way()] = true
		}
	}
	parts := [][]Request{w.before}
	for _, g := range w.groups {
		parts = append(parts, w.crowd[g.from:g.to])
	}
	parts = append(parts, w.after)
	// Since when an address has failed in this way, and how much better "it always will" explains
	// what came next than "as often as the others do meanwhile".
	type story struct {
		from time.Time
		odds float64
	}
	all, out := make(map[string]bool), make(held)
	for how := range ways {
		lately, odds := make(map[string]story), []float64(nil)
		for _, part := range parts {
			same, others := 0, 0
			for _, r := range part {
				all[r.URL] = true
				if s, known := lately[r.URL]; !known || r.start().Before(s.from) {
					others++
					if r.Failed && r.way() == how {
						same++
					}
				}
			}
			usual := min(max(nuisanceRate, share(same, others)), 1-nuisanceRate)
			for _, r := range part {
				s, known := lately[r.URL]
				switch {
				case r.Failed && r.way() != how, r.fine() && !known:
				case r.fine():
					odds = append(odds, s.odds+math.Log(nuisanceRate)-math.Log(1-usual))
					delete(lately, r.URL)
				case !known:
					lately[r.URL] = story{from: r.start()}
				case others > 0:
					s.odds += math.Log(1-nuisanceRate) - math.Log(usual)
					lately[r.URL] = s
				}
			}
		}
		for _, s := range lately {
			odds = append(odds, s.odds)
		}
		// The load may give the same answer as a product that is broken. So some of the
		// addresses are stuck, and others were only the last to be hit by it.
		shares := stuckShares(odds)
		for url, s := range lately {
			likely := shares.of(s.odds)
			other, known := out[url]
			if likely < probablyStuck || known && !s.from.Before(other.from) {
				continue
			}
			other.from, other.how, other.sure = s.from, how, likely > surelyStuck
			out[url] = other
		}
	}
	if all[""] {
		return nil
	}
	return out
}

const (
	// probablyStuck is how likely it has to be that an address is stuck, to judge without it.
	probablyStuck = 0.9
	// surelyStuck is how likely it has to be to name one that no lone visitor has asked for.
	surelyStuck = 0.999
)

// shares tells how likely it is that a twentieth, three twentieths, … of the addresses that failed
// in some way are stuck, and is nil when there need not be any.
type shares []float64

// at is the share in the middle of the nth part.
func (p shares) at(n int) float64 { return (float64(n) + 0.5) / float64(len(p)) }

// stuckShares weighs them by what became of the addresses, given the odds that each is stuck.
func stuckShares(odds []float64) shares {
	slices.Sort(odds) // sums in another order differ in their last digits
	p, most := make(shares, 10), -math.Log(coincidence)
	for n := range p {
		for _, x := range odds {
			p[n] += logMix(p.at(n), x, 1-p.at(n), 0)
		}
		most = max(most, p[n])
	}
	if !slices.Contains(p, most) {
		return nil
	}
	all := 0.0
	for n := range p {
		p[n] = math.Exp(p[n] - most)
		all += p[n]
	}
	for n := range p {
		p[n] /= all
	}
	return p
}

// of is how likely an address is stuck that has these odds.
func (p shares) of(odds float64) (sure float64) {
	for n, likely := range p {
		sure += likely / (1 + math.Exp(-odds)*(1/p.at(n)-1))
	}
	return sure
}

// failing tells the same about addresses that are known to fail by now.
func (w *stepWork) failing(urls []string) held {
	out, worked := make(held), make(map[string]bool) // whether they did the last time that anybody asked
	for _, r := range slices.Concat(w.before, w.crowd, w.after) {
		if !slices.Contains(urls, r.URL) {
			continue
		}
		s, known := out[r.URL]
		if r.Failed {
			if worked[r.URL] {
				s.from = r.start()
			}
			// What a lone visitor got has nothing to do with the load.
			if worked[r.URL] || !known || r.Phase != Crowd {
				s.how = r.way()
			}
			out[r.URL] = s
		}
		worked[r.URL] = r.fine()
	}
	return out
}

// origins tells the addresses that have never worked, which is a bug, from those that the run has
// left like this. These worked at first, or others that fail in the same way did. Or they
// failed in another way before: an order that the load cut short is in the way ever since.
// What had failed until the given time, when there was too little load for that, was broken before.
func (w *stepWork) origins(left held, quiet time.Time) (never, gone []string) {
	first, worked := make(map[string]Request), make(map[string]bool)
	for _, r := range slices.Concat(w.before, w.crowd, w.after) {
		if _, known := first[r.URL]; r.fine() {
			worked[r.URL] = true
		} else if !known {
			first[r.URL] = r
		}
	}
	broken, spoiled := make(map[way]bool), make(map[way]bool)
	for url, s := range left {
		broken[s.how] = broken[s.how] || !worked[url] && first[url].way() == s.how
		spoiled[s.how] = spoiled[s.how] || worked[url]
	}
	for url, s := range left {
		if !worked[url] && (first[url].start().Before(quiet) || broken[s.how] && !spoiled[s.how]) {
			never = append(never, url)
		} else {
			gone = append(gone, url)
		}
	}
	return never, gone
}

// leftLikeThis reports whether lone visitors have no more trouble than with any healthy server, but
// for the addresses that the run has left like this. Then there is no bug that was there before.
func (w *stepWork) leftLikeThis(alpha float64) bool {
	first := slices.IndexFunc(w.crowd, w.bad)
	if first < 0 {
		return false
	}
	_, gone := w.origins(w.stuck(), w.halfway(first))
	var there, elsewhere Tries
	for _, r := range slices.Concat(w.before, w.after) {
		at := &elsewhere
		if slices.Contains(gone, r.URL) {
			at = &there
		}
		if at.Calls++; w.bad(r) {
			at.Bad++
		}
	}
	return there.Bad > 0 && binomTail(elsewhere.Bad, elsewhere.Calls, nuisanceRate) > alpha
}

// halfway is when half the time until this request of the crowd was over.
func (w *stepWork) halfway(n int) time.Time {
	from := w.crowd[0].start()
	return from.Add(w.crowd[n].start().Sub(from) / 2)
}

// quiet is until when there was too little load for any trouble: half of what made the first, or
// all there was if nothing went wrong.
func (w *stepWork) quiet() (until time.Time) {
	if first := slices.IndexFunc(w.crowd, w.bad); first >= 0 {
		return w.halfway(first)
	}
	for _, r := range slices.Concat(w.before, w.crowd) {
		if r.End.After(until) {
			until = r.End
		}
	}
	return until
}

// others judges the step without the addresses that always fail, which are apart then. If it gives
// way to the load all the same, that is the answer. If it only does together with those that the run
// has left broken, it has given way, too, and they are why, unless it fails at any time. So they are
// when nobody knows why else and they are behind most of it. If it never does, the addresses are the
// answer, unless all, which is the step with everything that was asked of it, names some already or
// has never worked. rest is nil when there is nothing to tell apart. sure tells whether more than one
// lone visitor met one of those that are left out.
func (w *stepWork) others(all Step, rules Rules, judge func(*stepWork) Step) (rest *stepWork, s Step, sure bool) {
	left := make(held)
	rest = w
	leave := func(some held) {
		more := make(held)
		for url, s := range some {
			if _, known := left[url]; !known {
				left[url], more[url] = s, s
			}
		}
		if len(more) > 0 {
			rest = rest.without(more, rules)
		}
	}
	leave(w.stuck())
	// Hardly anybody asked for them, but either all errors of the lone visitors are theirs, or
	// all there are. Then they would be the answer while the step was slow for everybody else.
	if _, sure := rest.suspects(rules.Alpha); len(sure) > 0 {
		leave(w.failing(sure))
	}
	if len(left) == 0 || len(left) == len(w.addresses()) {
		return nil, Step{}, false
	}
	s = judge(rest)
	breaks := s.gives()
	if !breaks && (len(all.OnlyURLs) > 0 || all.State == StateBlocked) {
		return nil, Step{}, false
	}
	never, gone := w.origins(left, rest.quiet())
	spoiled := w.only(gone, left, CauseLasting)
	most := spoiled.Met().Bad > s.Met().Bad
	open := breaks && w.asking // those who still come may tell why the others give way
	if len(spoiled.OnlyURLs) > 0 && (!breaks && !s.anyTime() || s.Cause == CauseUnclear && most && !open) {
		bugs := maps.Clone(left)
		maps.DeleteFunc(bugs, func(url string, _ hold) bool { return slices.Contains(gone, url) })
		with := w.without(bugs, rules)
		if both := judge(with); both.gives() && (!breaks || both.Cause == CauseLasting) {
			both.Cause, both.TriesLeft, both.spoiled = CauseLasting, 0, true
			rest, s, breaks = with, both, true
		}
	}
	alone := 0
	for _, r := range slices.Concat(w.before, w.after) {
		if rest.left.has(r) {
			alone++
		}
	}
	if len(spoiled.OnlyURLs) > 0 {
		s.apart = &spoiled
	}
	if own := w.only(never, left, CauseBug); len(own.OnlyURLs) > 0 {
		own.apart, s.apart = s.apart, &own
	}
	if s.apart == nil {
		return nil, Step{}, false
	}
	s.Failures = w.failures()
	if !breaks {
		s = rest.inFront(all, s, rules)
	}
	return rest, s, alone > 1
}

// inFront puts what is wrong with the addresses that are apart before the rest of the step, which
// copes with the load. They stay behind it if it has a bug, too, and more visitors meet that one. So
// do those that the run has left like this if the rest fails at any time. all is the step as a whole.
func (w *stepWork) inFront(all, rest Step, rules Rules) Step {
	s := *rest.apart
	if s.Cause == CauseLasting && rest.anyTime() || rest.isBug() && rest.Met().Bad > s.Met().Bad {
		return rest
	}
	rest.apart = nil
	s.Before, s.Crowd, s.After, s.Alone, s.evidence = all.Before, all.Crowd, all.After, all.Alone, rest.evidence
	s.SlowAfterMs, s.Skipped, s.Failures = all.SlowAfterMs, all.Skipped, all.Failures
	if s.amid = rest.stumble != nil || rest.failsByItself(); s.amid {
		s.others = &rest
	} else {
		s.once = w.failedOnce()
		s.otherURLs = max(0, rest.overall().Failed-s.once) + w.slowBesides(nil, rules)
	}
	return s
}

// suspects are the addresses at which lone visitors got all of their errors, when nobody has got
// one of them since, and lone visitors got most others. There are none when a single error may just
// have been bad luck. sure are those of which "they always fail" explains what was seen far better
// than that any of them fails now and then, and than that it depends on who comes. A single error
// is never enough for that.
func (w *stepWork) suspects(alpha float64) (urls, sure []string) {
	// What came since it last worked. If it ever did, the first error may be bad luck like any other,
	// so it proves nothing.
	type story struct {
		worked       bool // and it hasn't failed since
		lone         int  // the errors of lone visitors
		proof, crowd int  // those that prove something, and those of the crowd that do
		luck         float64
	}
	lone := slices.Concat(w.before, w.after)
	since, tried, errors := make(map[string]*story), make(map[string]bool), 0
	for _, r := range lone {
		if r.URL == "" {
			return nil, nil
		}
		tried[r.URL] = true
		if r.Failed {
			errors++
			since[r.URL] = &story{}
		}
	}
	if len(since) == 0 || 2*len(since) > len(tried) {
		return nil, nil
	}
	// How likely everybody else in the crowd would have failed there as well, too, if they had
	// fared like those who asked for something else. Who has come again was picked for it.
	parts, came := make([][]Request, 0, len(w.groups)), make(map[int64]bool)
	for _, g := range w.groups {
		parts = append(parts, w.crowd[g.from:g.to])
	}
	for _, r := range w.after {
		came[r.Visitor] = true
	}
	watch := func(r Request, rate float64) {
		s := since[r.URL]
		switch {
		case s == nil:
			return
		case r.fine():
			*s = story{worked: true}
			return
		case r.Phase != Crowd:
			if s.lone++; !s.worked {
				s.proof++
			}
		case !s.worked && !came[r.Visitor]:
			s.crowd++
			s.luck += math.Log(max(nuisanceRate, rate))
		}
		s.worked = false
	}
	for _, r := range w.before {
		watch(r, 0)
	}
	for _, part := range parts {
		bad, all := 0, 0
		for _, r := range part {
			if _, suspected := since[r.URL]; !suspected {
				all++
				if r.Failed {
					bad++
				}
			}
		}
		for _, r := range part {
			watch(r, share(bad, all))
		}
	}
	for _, r := range w.after {
		watch(r, 0)
	}
	all := w.tally(w.crowd)
	c := Counts{CrowdBad: all.Bad, CrowdCalls: all.Calls, AfterBad: errors, AfterCalls: len(lone)}
	for _, r := range lone {
		if w.hit[r.Visitor] {
			c.AgainCalls++
			if r.Failed {
				c.AgainBad++
			}
		}
	}
	random := func(bad, n int) float64 { return max(logAny(bad, n), logLikely(bad, n, nuisanceRate)) }
	once := func(url string) bool { return since[url].proof+since[url].crowd < 2 }
	urls = slices.SortedFunc(maps.Keys(since), func(a, b string) int { // the strongest case first
		s, t := since[a], since[b]
		return cmp.Or(btoi(once(a))-btoi(once(b)), t.proof+t.crowd-s.proof-s.crowd, cmp.Compare(s.luck, t.luck), strings.Compare(a, b))
	})
	explained, proven, luck, least := 0, 0, 0.0, math.Log(alpha)
	for i, url := range urls {
		explained, proven, luck = explained+since[url].lone, proven+since[url].proof, luck+since[url].luck
		if once(url) {
			continue
		}
		// They were picked at random, or by who came. Or these always fail, and any other at random.
		always := logAny(i+1, len(tried)) + random(errors-proven, len(lone)-proven)
		if odds := max(random(errors, len(lone)), c.logLikeWho()) + luck - always; odds <= least {
			least, sure = odds, urls[:i+1]
		}
	}
	if explained < errors { // it has worked in between
		return nil, sure
	}
	return urls, sure
}

// gives reports whether the step gives way to the load.
func (s Step) gives() bool { return s.State == StateBroken && s.Cause != CauseBug }

// anyTime reports whether the step goes wrong however quiet it is.
func (s Step) anyTime() bool { return s.isBug() || s.steady }

// AlwaysFails reports whether the address is one that fails here whoever comes.
func (s Step) AlwaysFails(url string) bool {
	return slices.Contains(s.OnlyURLs, url) || slices.ContainsFunc(s.amidst(), func(own Step) bool { return slices.Contains(own.OnlyURLs, url) })
}

// amidst is what there is to say about addresses that fail while the step gives way to the load.
func (s Step) amidst() (own []Step) {
	for p := s.apart; p != nil; p = p.apart {
		if p.amid {
			own = append(own, *p)
		}
	}
	return own
}

// without is the same work less the requests to these addresses since they always fail.
func (w *stepWork) without(left held, rules Rules) *stepWork {
	out := *w
	out.known, out.left = nil, make(held)
	maps.Copy(out.left, w.left)
	maps.Copy(out.left, left)
	for _, part := range []*[]Request{&out.before, &out.crowd, &out.after} {
		*part = slices.DeleteFunc(slices.Clone(*part), out.left.has)
	}
	out.groups = out.grouped(rules)
	return &out
}

// only is the step for those who failed at one of these addresses since it always does. It names
// none that may work for a lone visitor.
func (w *stepWork) only(urls []string, left held, cause Cause) Step {
	theirs := func(reqs []Request) Sample {
		s := w.sample(slices.DeleteFunc(slices.Clone(reqs), func(r Request) bool { return !left.has(r) || !slices.Contains(urls, r.URL) }))
		s.Calls = len(reqs)
		return s
	}
	known, bad := make(map[string]int), make(map[string]int)
	for _, r := range slices.Concat(w.before, w.crowd, w.after) {
		if left.has(r) && slices.Contains(urls, r.URL) {
			if bad[r.URL]++; r.Phase != Crowd {
				known[r.URL] = 2
			} else if left[r.URL].sure {
				known[r.URL] = max(known[r.URL], 1)
			}
		}
	}
	slices.SortFunc(urls, func(a, b string) int {
		return cmp.Or(known[b]-known[a], bad[b]-bad[a], strings.Compare(a, b))
	})
	s := w.unjudged()
	s.State, s.Symptom, s.Cause, s.amid = StateFailing, SymptomErrors, cause, true
	s.Before, s.Crowd, s.After = theirs(w.before), theirs(w.crowd), theirs(w.after)
	s.OnlyURLs, s.BrokenURLs = urls[:min(len(known), 3)], len(urls)
	met := s.Met()
	if s.Worst, s.usual = s.Crowd, share(met.Bad, met.Calls); s.Worst.Bad() == 0 {
		s.Worst = theirs(slices.Concat(w.before, w.after))
	}
	return s
}
