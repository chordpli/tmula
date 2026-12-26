package gate

import (
	"cmp"
	"math"
	"slices"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// Run is one of the two runs that are compared.
type Run struct {
	Findings []domain.Finding
	// Verdict has the numbers of every step, also of those that went wrong too rarely
	// for a finding. It is nil for a run of which only totals are known.
	Verdict *verdict.Analysis
}

func (r Run) step(where string) *verdict.Step {
	if r.Verdict == nil {
		return nil
	}
	return r.Verdict.StepByID(domain.ID(where))
}

// Comparison is what changed between two runs.
type Comparison struct {
	New   []domain.Finding
	Worse []Change
	Same  []domain.Finding
	Gone  []domain.Finding
	// Beyond are findings the earlier run could not have, and Untested are findings of
	// the earlier run this one could not have. Neither says that anything changed.
	Beyond, Untested []Unknown
}

// Change is a finding both runs have.
type Change struct{ Now, Before domain.Finding }

// Unknown is a finding of one run about which the other one can't tell.
type Unknown struct {
	domain.Finding
	// UpTo is how far the other run went, in requests per second, if that was too little
	// to meet the problem.
	UpTo float64
	// Other is how often the step was tried in the other run when it should have shown the
	// problem, and how often it did. That is too rarely to say anything, or too much like
	// this run to call it a change.
	Other verdict.Tries
}

// Clear reports whether nothing got worse.
func (c Comparison) Clear() bool { return len(c.New)+len(c.Worse) == 0 }

// compare sorts what a run found by what an earlier run knew of it.
//
// No two runs of the same server come out alike, and a gate that closes without a reason
// is soon switched off. So something only counts as new, worse or gone when the step did
// clearly differently in the other run, under the same load. A step that only a few
// visitors reached there, because the one before it broke, shows nothing of the kind: it
// is not a new problem when the first one is fixed and the next one comes to light.
func compare(before, now Run) Comparison {
	var c Comparison
	for _, f := range now.Findings {
		met, known := before.met(f)
		i := slices.IndexFunc(before.Findings, func(b domain.Finding) bool { return sameTrouble(f, b) })
		// A step that failed now and then and gives way now is in the same trouble only if it
		// did as badly under the same load.
		if i >= 0 && !(known && f.RPS > 0 && before.Findings[i].RPS == 0) {
			if was := before.Findings[i]; worse(f, was) && !before.alreadyBad(f, was, now) {
				c.Worse = append(c.Worse, Change{f, was})
			} else {
				c.Same = append(c.Same, f)
			}
			continue
		}
		upTo, short := before.stoppedShortOf(f)
		was := domain.Finding{Category: f.Category, Where: f.Where, Count: met.Bad, Calls: met.Calls}
		switch {
		case short:
			c.Beyond = append(c.Beyond, Unknown{Finding: f, UpTo: upTo})
		case !known:
			c.New = append(c.New, f)
		case met.Bad > 0 && (f.Category == domain.FindingFails || i >= 0): // too rarely for a finding of the kind
			if moreOften(f, was) {
				c.Worse = append(c.Worse, Change{f, was})
			} else {
				c.Same = append(c.Same, f)
			}
		case moreOften(f, was):
			c.New = append(c.New, f)
		default:
			c.Beyond = append(c.Beyond, Unknown{Finding: f, Other: met})
		}
	}
	for _, b := range before.Findings {
		if slices.ContainsFunc(now.Findings, func(f domain.Finding) bool { return sameTrouble(f, b) }) {
			continue
		}
		upTo, short := now.stoppedShortOf(b)
		met, known := now.met(b)
		switch {
		case short:
			c.Untested = append(c.Untested, Unknown{Finding: b, UpTo: upTo})
		case !known && before.step(b.Where) != nil, // left out with --skip, or renamed
			known && !moreOften(b, domain.Finding{Count: met.Bad, Calls: met.Calls}):
			c.Untested = append(c.Untested, Unknown{Finding: b, Other: met})
		default:
			c.Gone = append(c.Gone, b)
		}
	}
	return c
}

// alike is how close to the load of a break another load has to come to put a step to the
// same test. Where exactly a break begins can't be told any better.
const alike = 0.9

// met tells how the step of a finding did in this run when it was put to the same test:
// for a break, at the load at which it shows and above; for anything else, at any load.
// known is false for a run that has no such step.
func (r Run) met(f domain.Finding) (t verdict.Tries, known bool) {
	s := r.step(f.Where)
	switch {
	case s == nil || f.Category == domain.FindingLimit:
		return verdict.Tries{}, false
	case f.Category != domain.FindingBreaks || len(s.Levels) == 0 || len(s.Levels) != len(r.Verdict.Levels):
		return s.Met(), true
	}
	// A break is placed to the second, a level has the average of its part of the climb. So
	// what gives way at the peak does so above every level there is: the highest one counts.
	from := f.RPS
	if most := slices.MaxFunc(r.Verdict.Levels, func(a, b verdict.Load) int { return cmp.Compare(a.RPS, b.RPS) }); most.RPS < from {
		from = most.RPS
	}
	return r.between(s, alike*from, math.Inf(1)), true
}

// between adds up how a step did while the load was between two others.
func (r Run) between(s *verdict.Step, from, to float64) (t verdict.Tries) {
	for i, l := range s.Levels {
		if i < len(r.Verdict.Levels) && r.Verdict.Levels[i].RPS >= from && r.Verdict.Levels[i].RPS < to {
			t.Calls += l.Calls
			t.Bad += l.Failed + l.Slow
		}
	}
	return t
}

// alreadyBad reports whether a step that seems to give way earlier now went wrong nearly as
// often in this run while the load was between the two breaks. Then the step has not
// changed, only one of the breaks was put in the wrong place.
func (r Run) alreadyBad(is, was domain.Finding, now Run) bool {
	before, after := r.step(is.Where), now.step(is.Where)
	if is.RPS == 0 || before == nil || after == nil {
		return false
	}
	b, n := r.between(before, is.RPS, was.RPS), now.between(after, is.RPS, was.RPS)
	return b.Calls > 0 && n.Calls > 0 && 2*b.Bad*n.Calls > n.Bad*b.Calls
}

// stoppedShortOf reports whether a run sent clearly less load than the one at which the
// problem shows, and how much it sent. A run that is meant to go as far as another ends up
// a few requests per second above or below it.
func (r Run) stoppedShortOf(f domain.Finding) (upTo float64, short bool) {
	if r.Verdict == nil || f.Category != domain.FindingBreaks {
		return 0, false
	}
	upTo = r.Verdict.Peak.RPS
	return upTo, upTo*1.25 < f.RPS
}

// sameTrouble reports whether two findings, maybe of different runs, are about the same
// thing. The step counts, not the category alone: what gives way for good in one run may
// only stumble in the next, and a bug that comes and goes can look like a break as long
// as its cause is not settled.
func sameTrouble(a, b domain.Finding) bool {
	if a.Category == domain.FindingLimit || b.Category == domain.FindingLimit {
		return a.Category == b.Category && a.Where == b.Where
	}
	return a.Where == b.Where && (a.Category == b.Category || couldBe(a, b.Category) || couldBe(b, a.Category))
}

func couldBe(f domain.Finding, c domain.FindingCategory) bool {
	switch verdict.Cause(f.Cause) {
	case verdict.CauseUnclear:
		return true
	case verdict.CauseLoad, verdict.CauseLasting:
		return c == domain.FindingBreaks
	}
	return false
}

// worse reports whether a problem that was there before is clearly bigger now: the step
// gives way at less than half the load, or goes wrong more often. The load has to differ
// that much because a single run can't place it any better. Among 300 simulated runs of
// the same server hardly any two were a factor of 2 apart (1 pair in 1,000), but 1 in 26
// were a factor of 1.5 apart.
func worse(is, was domain.Finding) bool {
	if is.RPS > 0 && was.RPS > 0 {
		return is.RPS*2 < was.RPS
	}
	return is.Category == domain.FindingFails && moreOften(is, was)
}

// moreOften reports whether a step goes wrong clearly more often than it did: at least
// twice as often, and hardly by chance.
func moreOften(is, was domain.Finding) bool {
	if is.Calls == 0 || was.Calls == 0 {
		return false
	}
	return is.Count*was.Calls >= 2*was.Count*is.Calls && verdict.FisherLess(was.Count, was.Calls, is.Count, is.Calls) < 0.01
}
