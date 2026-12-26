package verdict

import (
	"slices"

	"github.com/chordpli/tmula/server/internal/obs"
)

// trouble sorts bad requests by what they say about the target. The comparison between
// a lone visitor and the crowd is only fair between equals. That a repeated order is
// refused with a 409 says nothing about a crowd of 503s, and neither does somebody who
// once had to wait.
type trouble string

const (
	noTrouble trouble = ""
	broken    trouble = "broken"  // no answer, or one that admits an error (5xx)
	refused   trouble = "refused" // it did not like the request (4xx, or the login page)
	tooSlow   trouble = "slow"
)

func (w *stepWork) troubleOf(r Request) trouble {
	switch {
	case w.slow(r):
		return tooSlow
	case !r.Failed:
		return noTrouble
	case r.way().refused():
		return refused
	}
	return broken
}

// way is how a request failed, as far as one can tell from outside: with a status, or with the
// reason why there was none.
type way struct {
	status int
	class  string
}

func (r Request) way() way {
	if r.Class != "" {
		return way{class: r.Class}
	}
	return way{status: r.Status}
}

func (h way) refused() bool {
	return h.status >= 400 && h.status < 500 || h.class == obs.LoginClass
}

// mainTrouble is what mostly went wrong in the first part in which anything did.
func (w *stepWork) mainTrouble(parts ...[]Request) trouble {
	for _, part := range parts {
		n := make(map[trouble]int)
		for _, r := range part {
			n[w.troubleOf(r)]++
		}
		switch errors := n[broken] + n[refused]; {
		case errors+n[tooSlow] == 0:
			continue
		case errors < n[tooSlow]:
			return tooSlow
		case n[broken] < n[refused]:
			return refused
		}
		return broken
	}
	return noTrouble
}

// says tells what a request has to say about the trouble of the crowd: whether it
// counts at all, and whether it met the same.
func (w *stepWork) says(r Request) (counts, met bool) {
	switch t := w.troubleOf(r); {
	case w.left.has(r):
		return false, false
	case t == noTrouble, t == tooSlow && w.trouble != tooSlow:
		return true, false // it worked, be it slowly
	case t == w.trouble, t == broken && w.trouble == tooSlow:
		return true, true // whoever waits long enough gets an error in the end
	}
	return false, false // it failed for a reason of its own
}

// unlike are two of the visits of the crowd that failed in another way than most, unless hardly
// any did. The load made orders fail, and those that were left half made say something else ever
// since. That must not go by unasked, so these two come again in any case.
func (w *stepWork) unlike() []string {
	ways, most := make(map[way]int), way{}
	for _, r := range w.crowd {
		if counts, _ := w.says(r); counts && r.Failed {
			if ways[r.way()]++; ways[r.way()] > ways[most] {
				most = r.way()
			}
		}
	}
	others := visits(w.crowd, func(r Request) bool { return r.Failed && r.way() != most })
	if !tooOften(len(others), len(w.crowd)) {
		return nil
	}
	return spread(others)[:2]
}

// visits are the sessions of the requests that went like this, each of them once.
func visits(reqs []Request, went func(Request) bool) (sessions []string) {
	seen := make(map[string]bool)
	for _, r := range reqs {
		if went(r) && r.Session != "" && !seen[r.Session] {
			seen[r.Session] = true
			sessions = append(sessions, r.Session)
		}
	}
	return sessions
}

// besides counts the lone tries that failed for a reason of their own, with the status
// most of them got.
type besides struct{ tries, status int }

func (w *stepWork) besides() besides {
	var b besides
	n := make(map[int]int)
	for _, r := range slices.Concat(w.before, w.after) {
		if counts, _ := w.says(r); counts {
			continue
		}
		b.tries++
		if n[r.Status]++; n[r.Status] > n[b.status] {
			b.status = r.Status
		}
	}
	return b
}

func (w *stepWork) tally(reqs []Request) Tries {
	var t Tries
	for _, r := range reqs {
		if counts, met := w.says(r); counts {
			t.Calls++
			if met {
				t.Bad++
			}
		}
	}
	return t
}

// tried adds to the counts what the lone visitors after the crowd have to say. earlier are
// those who had come alone before them.
func (w *stepWork) tried(c *Counts, earlier, after []Request) {
	// The addresses that the last lone visitor had trouble with, and how much of that of the
	// crowd was with them.
	failing, theirs, all := make(map[string]bool), 0, 0
	for _, n := range w.badAt {
		all += n
	}
	mark := func(r Request, met bool) {
		if met != failing[r.URL] {
			failing[r.URL] = met
			if theirs += w.badAt[r.URL]; !met {
				theirs -= 2 * w.badAt[r.URL]
			}
		}
	}
	for _, r := range earlier {
		if counts, met := w.says(r); counts {
			mark(r, met)
		}
	}
	for _, r := range after {
		counts, met := w.says(r)
		if !counts {
			continue
		}
		add := func(bad, calls *int) {
			*calls++
			if met {
				*bad++
			}
		}
		// Another one for an address that is known to fail tells nothing about why the others do.
		known := failing[r.URL] && theirs*10 < all*9
		if mark(r, met); known {
			add(&c.SameBad, &c.SameCalls)
			continue
		}
		add(&c.AfterBad, &c.AfterCalls)
		switch {
		case w.early[r.Visitor]:
			add(&c.EarlyBad, &c.EarlyCalls)
			add(&c.AgainBad, &c.AgainCalls)
		case w.hit[r.Visitor]:
			add(&c.AgainBad, &c.AgainCalls)
			if w.called[r.Visitor] {
				add(&c.LeadBad, &c.LeadCalls)
			}
		}
		if !w.been[r.Visitor] {
			add(&c.FirstBad, &c.FirstCalls)
		}
	}
}

// weigh collects the evidence on the trouble the step had, between the given requests of
// the crowd. onset is -1 when it never gave way. For turn and sure see turned.
func (w *stepWork) weigh(onset, end, turn int, sure bool, rules Rules) Counts {
	worst := w.crowd
	if onset >= 0 {
		worst = w.crowd[onset:end]
	}
	w.trouble = w.mainTrouble(worst, w.before, w.after)
	w.hit, w.early, w.been = make(map[int64]bool), make(map[int64]bool), make(map[int64]bool)
	flags := make([]bool, len(w.crowd))
	for i, r := range w.crowd {
		_, flags[i] = w.says(r)
		if flags[i] && r.Visitor > 0 {
			w.hit[r.Visitor] = true
			w.early[r.Visitor] = w.early[r.Visitor] || sure && i < turn
		}
		w.been[r.Visitor] = r.Visitor > 0
	}
	for _, r := range w.before {
		w.been[r.Visitor] = r.Visitor > 0
	}
	crowd, before := w.tally(worst), w.tally(w.before)
	early := w.tally(w.crowd[:turn])
	since := Tries{}
	if w.turn = 0; sure {
		w.turn, since = turn, w.tally(w.crowd[turn:])
	}
	c := Counts{
		CrowdBad: crowd.Bad, CrowdCalls: crowd.Calls,
		BeforeBad: before.Bad, BeforeCalls: before.Calls, FirstBad: before.Bad, FirstCalls: before.Calls,
		GaveWay: sure, FineBad: before.Bad + early.Bad, FineCalls: before.Calls + early.Calls,
		SinceBad: since.Bad, SinceCalls: since.Calls,
		Refused: w.trouble == refused,
	}
	first := slices.Index(flags, true)
	w.called = make(map[int64]bool)
	if sure && first >= turn {
		w.called[w.crowd[first].Visitor] = true
	}
	if unlike := w.unlike(); len(unlike) > 0 {
		for _, r := range w.crowd {
			w.called[r.Visitor] = w.called[r.Visitor] || slices.Contains(unlike, r.Session)
		}
	}
	// What the load does from the turn on says nothing about when the rest began, see isNew.
	until := len(w.crowd)
	if sure {
		until = turn
	}
	if first >= 0 && first < until && before.Bad == 0 {
		fine, rest := w.tally(w.crowd[:first]), w.tally(w.crowd[first:until])
		c.Late = FisherLess(0, before.Calls+fine.Calls, rest.Bad, rest.Calls) < 0.01
	}
	w.badAt = nil
	if addresses := w.addresses(); len(addresses) > 1 && !addresses[""] {
		w.badAt = make(map[string]int)
		for i, r := range w.crowd {
			if flags[i] {
				w.badAt[r.URL]++
			}
		}
	}
	w.tried(&c, w.before, w.after)
	if w.climbs {
		c.Trend = trend(flags, w.groupSize(rules))
	}
	return c
}
