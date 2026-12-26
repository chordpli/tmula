package verdict_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/gate"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// play returns what the gate gets to know about runs of the same server.
func play(srv verdict.Server, n int) []gate.Run {
	out := make([]gate.Run, n)
	for i := range out {
		a := srv.Run(int64(i))
		out[i] = gate.Run{Findings: verdict.Findings("r", &a, obs.Stats{}, nil), Verdict: &a}
	}
	return out
}

// alarms compares every run of one server with every run of another and returns how
// often the gate would close.
func alarms(before, now []gate.Run) float64 {
	closed, all := 0, 0
	for i, b := range before {
		for j, n := range now {
			if i == j {
				continue
			}
			if all++; !gate.Check(n, &b, nil, time.Time{}).Compared.Clear() {
				closed++
			}
		}
	}
	return float64(closed) / float64(all)
}

// A gate that closes although nothing changed is soon switched off, and one that stays
// open whatever happens is no gate.
func TestTheGateClosesForAChangeAndNotForChance(t *testing.T) {
	const runs = 60
	usual := verdict.Server{Takes: 15, Overload: 0.4, Bug: 0.08}
	two := verdict.Server{Page: 20, Takes: 12, Overload: 0.4}
	for _, srv := range []verdict.Server{
		{}, {Takes: 15, Overload: 0.2}, {Takes: 15, Overload: 0.9}, {Bug: 0.03}, {Bug: 0.08}, {Bug: 0.2}, usual,
		two, {Page: 12, Takes: 20, Overload: 0.7}, {Page: 10, Takes: 14, Overload: 0.95, Bug: 0.08},
		// What fails too rarely to be explained, and what gives way at the very end.
		{Bug: 0.01}, {Bug: 0.02}, {Cart: 5, Overload: 0.05}, {Cart: 5, Overload: 0.1}, {Cart: 5, Overload: 0.1, Bug: 0.02}, {Cart: 8, Overload: 0.7, Bug: 0.02},
		{Takes: 27, Overload: 0.9}, {Takes: 24, Overload: 0.4},
	} {
		t.Run(fmt.Sprintf("unchanged %+v", srv), func(t *testing.T) {
			t.Parallel()
			same := play(srv, runs)
			got := alarms(same, same)
			t.Logf("closed in %.1f%%", 100*got)
			if got > 0.03 {
				t.Errorf("it closed in %.1f%% of the comparisons although nothing had changed", 100*got)
			}
		})
	}
	for what, change := range map[string]struct {
		before, now verdict.Server
		noticed     float64
	}{
		"a new bug":     {verdict.Server{Takes: 15, Overload: 0.4}, usual, 0.95},
		"a first break": {verdict.Server{Bug: 0.08}, usual, 0.95},
		// So early in the climb there are few requests to tell it from.
		"a fifth of the load": {usual, verdict.Server{Takes: 3, Overload: 0.4, Bug: 0.08}, 0.75},
		"four times the bug":  {usual, verdict.Server{Takes: 15, Overload: 0.4, Bug: 0.32}, 0.95},
		"a second break":      {verdict.Server{Takes: 12, Overload: 0.4}, two, 0.95},
		// One in a hundred failed, nobody knew why, and by now nearly all do.
		"a break where 1 % failed":    {verdict.Server{Bug: 0.01}, verdict.Server{Cart: 5, Overload: 0.7, Bug: 0.01}, 0.95},
		"a break where 3 % failed":    {verdict.Server{Bug: 0.03}, verdict.Server{Cart: 5, Overload: 0.7, Bug: 0.03}, 0.95},
		"a break where 5 % failed":    {verdict.Server{Bug: 0.05}, verdict.Server{Cart: 5, Overload: 0.7, Bug: 0.05}, 0.95},
		"a break close to the peak":   {verdict.Server{}, verdict.Server{Takes: 26, Overload: 0.9}, 0.9},
		"it can't take the full load": {usual, verdict.Server{Page: 26, Takes: 15, Overload: 0.9, Bug: 0.08}, 0.9},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			got := alarms(play(change.before, runs), play(change.now, runs))
			t.Logf("noticed in %.1f%%", 100*got)
			if got < change.noticed {
				t.Errorf("it was noticed in only %.1f%% of the comparisons", 100*got)
			}
		})
	}
}

// A gate that stops the very change that makes things better is worse than none. The
// checkout was too weak all along, only that hardly anybody got there.
func TestTheGateLetsAFixPass(t *testing.T) {
	const runs = 60
	for what, change := range map[string]struct{ before, now verdict.Server }{
		"the only break is gone":           {verdict.Server{Page: 12, Overload: 0.6}, verdict.Server{}},
		"the next one shows":               {verdict.Server{Page: 8, Takes: 15, Overload: 0.95}, verdict.Server{Takes: 15, Overload: 0.95}},
		"the next one shows, half of them": {verdict.Server{Page: 10, Takes: 18, Overload: 0.5}, verdict.Server{Takes: 18, Overload: 0.5}},
		"the bug is gone":                  {verdict.Server{Takes: 15, Overload: 0.4, Bug: 0.2}, verdict.Server{Takes: 15, Overload: 0.4}},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			before, now := play(change.before, runs), play(change.now, runs)
			got, gone, all := alarms(before, now), 0, 0
			for i := range before {
				c := gate.Check(now[i], &before[(i+1)%runs], nil, time.Time{}).Compared
				if all++; slices.ContainsFunc(c.Gone, func(f domain.Finding) bool { return f.Where == "product" || f.Where == "cart" }) {
					gone++
				}
			}
			t.Logf("closed in %.1f%%, said to be gone in %d of %d", 100*got, gone, all)
			if got > 0.03 || gone < all*9/10 {
				t.Errorf("it closed in %.1f%% of the comparisons, and told of the fix in %d of %d", 100*got, gone, all)
			}
		})
	}
}
