package verdict

import (
	"math"
	"slices"
	"sort"

	"github.com/chordpli/tmula/server/internal/domain"
)

// Question is a step that went bad in the crowd and whose cause is still open.
// The replay phase exists to answer these: send one visitor after the other, alone, as
// Next says, and Add what they met until the question is Settled.
type Question struct {
	Step domain.ID

	sessions []string // the visits in which the step went bad, in the order in which they come again
	least    int      // how many of them have to, at least
	sent     int      // lone visitors so far, and how many of these sessions were among them
	again    int
	start    Counts // what the crowd and those before it have shown
	after    []Request
	behind   []Request // those who got there behind an error, see Input.judgeable
	work     *stepWork
	rules    Rules
	judge    func(*stepWork) Step
	blocked  map[domain.ID]bool
	// pending are visits to an address that has failed for a single lone visitor so far, and
	// asked are the addresses for which somebody has come once more already, see Next.
	pending []visitTo
	asked   []string
}

type visitTo struct{ url, session string }

// maxQuestionSessions bounds how many different visits are replayed for one
// question. Cycling through different visits matters: repeating a single one
// would only ever try one user's inputs.
const maxQuestionSessions = 200

// Questions lists what the replays should find out, the most important first:
// the step that gave way first, then the other broken ones in order, then the
// steps that merely failed now and then, worst first.
func Questions(in Input) []*Question {
	in.asking = true
	all := judgeAll(in)
	work, steps := all.work, all.steps
	blocked := in.blocked()
	order := make([]int, 0, len(steps))
	for i, st := range steps {
		if st.allowed.times > 0 {
			// There is nothing to find out about the logins, but maybe about the rest.
			st = *st.apart
			steps[i], work[i] = st, work[i].rest
		}
		if st.others != nil && work[i].whole == nil {
			st = *st.others // and nothing more about the addresses that always fail
		}
		if st.Crowd.Bad() > 0 && st.State != StateBlocked && !rateLimited(st.Worst) {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := steps[order[a]], steps[order[b]]
		if (x.BrokeAt != nil) != (y.BrokeAt != nil) {
			return x.BrokeAt != nil
		}
		if x.BrokeAt != nil {
			return x.BrokeAt.Second < y.BrokeAt.Second
		}
		return x.Worst.Share() > y.Worst.Share()
	})
	out := make([]*Question, 0, len(order))
	for _, i := range order {
		q := &Question{Step: steps[i].ID, rules: in.Rules.withDefaults(), judge: all.judge, blocked: blocked}
		if whole := work[i].whole; whole != nil {
			q.ask(whole, all.judge(whole).evidence)
		} else {
			q.ask(work[i], steps[i].evidence)
		}
		if len(q.sessions) > 0 && !q.Settled() {
			out = append(out, q)
		}
	}
	return out
}

// ask makes the question one about these requests of the step. evidence is what they have
// shown.
func (q *Question) ask(w *stepWork, evidence Counts) {
	q.work, q.start, q.after = w, evidence, nil
	wrong := func(r Request) bool { _, met := w.says(r); return met }
	// Why the step got worse is for those to say who had trouble since then. The first few of
	// them may well have met the same, so they are picked from all over. Whoever had trouble
	// before, or was the first of all, may have met something that was there from the start.
	// That is worth telling, too, so up to two of them come in any case.
	since, early := visits(w.crowd[w.turn:], wrong), visits(w.crowd[:w.turn], wrong)
	if len(early) == 0 && len(since) > 0 {
		since, early = since[1:], since[:1]
	}
	since, unlike := spread(since), w.unlike()
	q.sessions, q.again, q.least = nil, 0, 0
	for i := 0; i < max(len(since), len(early), len(unlike)) && len(q.sessions) < maxQuestionSessions; i++ {
		for _, some := range [][]string{since, early, unlike} {
			if i < len(some) && !slices.Contains(q.sessions, some[i]) {
				q.sessions = append(q.sessions, some[i])
			}
		}
		if i < 2 && i < max(len(early), len(unlike)) {
			q.least = len(q.sessions)
		}
	}
	q.lookAgain()
}

// lookAgain finds out for which addresses somebody should come once more.
func (q *Question) lookAgain() {
	w := q.soFar()
	q.pending = nil
	for _, url := range w.inDoubt() {
		at := slices.IndexFunc(w.crowd, func(r Request) bool { return r.URL == url && r.Failed && r.Session != "" })
		if at >= 0 && !slices.Contains(q.asked, url) {
			q.pending = append(q.pending, visitTo{url, w.crowd[at].Session})
		}
	}
}

// spread puts a list in an order in which the first few come from all over it.
func spread(list []string) []string {
	n := len(list)
	if n < 3 {
		return list
	}
	// The golden ratio: every next one falls into one of the widest gaps.
	step := int(math.Round(float64(n) * (math.Sqrt(5) - 1) / 2))
	for gcd(step, n) > 1 {
		step++
	}
	out := make([]string, n)
	for i := range out {
		out[i] = list[(n/2+i*step)%n]
	}
	return out
}

func gcd(a, b int) int {
	for b > 0 {
		a, b = b, a%b
	}
	return a
}

// Comer is who a lone visitor should be.
type Comer int

const (
	// SameVisitor is the one who went wrong in the crowd. Only they show a bug that has to do
	// with who they are or what they send.
	SameVisitor Comer = iota
	// SameVisit is somebody who hasn't been there and asks for the same things. That tells a
	// product that never works from bad luck, and from an account that is in a mess.
	SameVisit
	// SomebodyElse hasn't been there and gets to the step in some other way. Only a newcomer
	// meets a bug that everybody has the first time.
	SomebodyElse
)

// Next says whom to send next, given a visit in which the step went wrong.
func (q *Question) Next() (session string, who Comer) {
	q.sent++
	session = q.sessions[q.again%len(q.sessions)]
	switch {
	case q.sent%2 == 0:
		return session, SomebodyElse
	case len(q.pending) > 0:
		to := q.pending[0]
		q.pending, q.asked = q.pending[1:], append(q.asked, to.url)
		return to.session, SameVisit
	default:
		q.again++
		return session, SameVisitor
	}
}

// soFar is the work with what the lone visitors have met by now.
func (q *Question) soFar() *stepWork {
	w := *q.work
	w.after = w.notAgain(slices.Concat(w.after, q.after))
	return &w
}

// Add counts a visit of a lone visitor, given as its requests in order. Steps the
// question is not about are ignored, so every visit can be offered to every
// question. What comes after an error is left out for the same reasons as in
// Input.judgeable. It reports whether the visit said anything about the step: it did not if
// it never got there, or was turned away for another reason than the crowd.
func (q *Question) Add(visit []Request) bool {
	before, met, failed := q.known().after(), &q.after, false
	for _, r := range visit {
		if r.NotSent {
			break
		}
		if r.Step == q.Step {
			*met = append(*met, q.work.seen(r))
			failed = failed || r.Failed
		}
		if r.Failed && !q.blocked[r.Step] {
			met = &q.behind
		}
	}
	said := q.known().after() != before // fewer, once somebody comes in order
	if failed {
		// As soon as it is clear that some addresses never work, the question is about the
		// others.
		w := q.soFar()
		if rest, st, sure := w.others(q.judge(w), q.rules, q.judge); sure && len(rest.left) > len(w.left) {
			q.ask(rest, st.evidence)
			return said
		}
	}
	if said {
		q.lookAgain()
	}
	return said
}

// known is what the lone visitors have shown so far.
func (q *Question) known() Counts {
	counts := q.with(q.after)
	if counts.AfterCalls == 0 && slices.ContainsFunc(q.behind, Request.fine) {
		return q.with(q.behind)
	}
	return counts
}

func (q *Question) with(after []Request) Counts {
	counts := q.start
	q.work.tried(&counts, slices.Concat(q.work.before, q.work.after), q.work.notAgain(after))
	return counts
}

// Bad reports whether r is a request to the step in question that failed or took too
// long.
func (q *Question) Bad(r Request) bool { return r.Step == q.Step && q.work.bad(q.work.seen(r)) }

// minAfter is how often a step is tried after the crowd at the very least. When
// nearly everything failed, the clean tries from before are proof enough that load
// was needed — but only a try afterwards tells whether the target came back.
const minAfter = 5

// minAgain is how many of those tries have to come from the visits that went wrong
// here. The ones replayed for other steps pass by as well, but they say little: a
// product that is broken for everybody is in one visit out of many, and "too rare
// to tell" would be the answer although walking that one visit again settles it.
const minAgain = 3

// Settled reports whether more replays could still change the answer, or tell of an address that
// never works.
func (q *Question) Settled() bool {
	if len(q.sessions) == 0 {
		return true // nobody else had any trouble
	}
	known := q.known()
	return len(q.pending) == 0 && q.again >= q.least && known.after() >= minAfter && known.AgainCalls+known.SameCalls >= minAgain && known.Settled(q.rules.Alpha)
}
