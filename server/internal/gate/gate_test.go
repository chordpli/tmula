package gate

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/verdict"
)

var christmas = time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)

func breaks(where string, rps float64) domain.Finding {
	return domain.Finding{Category: domain.FindingBreaks, Where: where, RPS: rps, Cause: "load", Count: 30, Calls: 60}
}

func fails(where string, count, calls int, cause verdict.Cause) domain.Finding {
	return domain.Finding{Category: domain.FindingFails, Where: where, Count: count, Calls: calls, Cause: string(cause)}
}

func limit(where string) domain.Finding {
	return domain.Finding{Category: domain.FindingLimit, Where: where}
}

// where lists findings in a short form.
func where(fs []domain.Finding) string {
	var out []string
	for _, f := range fs {
		out = append(out, string(f.Category)+"/"+f.Where)
	}
	return strings.Join(out, " ")
}

func unknown(c Comparison) []domain.Finding {
	var out []domain.Finding
	for _, u := range append(c.Beyond, c.Untested...) {
		out = append(out, u.Finding)
	}
	return out
}

func TestCompare(t *testing.T) {
	bug := fails("cart", 8, 100, verdict.CauseBug)
	for _, tc := range []struct {
		name                     string
		before, now              []domain.Finding
		fresh, worse, same, gone string
	}{
		{name: "nothing at all"},
		{name: "a new problem", now: []domain.Finding{bug}, fresh: "fails/cart"},
		{name: "a fixed one", before: []domain.Finding{bug}, gone: "fails/cart"},
		{name: "the same bug", before: []domain.Finding{bug}, now: []domain.Finding{fails("cart", 11, 100, verdict.CauseBug)}, same: "fails/cart"},
		{name: "a bug that hits far more people", before: []domain.Finding{bug}, now: []domain.Finding{fails("cart", 40, 100, verdict.CauseBug)}, worse: "fails/cart"},
		{name: "twice as often, but of very few", before: []domain.Finding{fails("cart", 3, 30, verdict.CauseBug)}, now: []domain.Finding{fails("cart", 6, 30, verdict.CauseBug)}, same: "fails/cart"},
		{name: "the same break", before: []domain.Finding{breaks("pay", 36)}, now: []domain.Finding{breaks("pay", 29)}, same: "breaks/pay"},
		{name: "a break at a third of the load", before: []domain.Finding{breaks("pay", 36)}, now: []domain.Finding{breaks("pay", 12)}, worse: "breaks/pay"},
		{name: "a break at more load", before: []domain.Finding{breaks("pay", 12)}, now: []domain.Finding{breaks("pay", 36)}, same: "breaks/pay"},
		{name: "the two that go together, the other way around", before: []domain.Finding{breaks("pay", 36), breaks("cart", 37)}, now: []domain.Finding{breaks("cart", 34), breaks("pay", 35)}, same: "breaks/cart breaks/pay"},
		{name: "another step breaks now", before: []domain.Finding{breaks("pay", 36)}, now: []domain.Finding{breaks("cart", 34)}, fresh: "breaks/cart", gone: "breaks/pay"},
		{name: "a break that was only a stumble this time", before: []domain.Finding{breaks("pay", 36)}, now: []domain.Finding{fails("pay", 9, 200, verdict.CauseLoad)}, same: "fails/pay"},
		{name: "a step that breaks and has a bug as well", before: []domain.Finding{breaks("pay", 36)}, now: []domain.Finding{breaks("pay", 35), fails("pay", 9, 90, verdict.CauseBoth)}, fresh: "fails/pay", same: "breaks/pay"},
		{name: "failures nobody could explain the first time", before: []domain.Finding{fails("cart", 9, 100, verdict.CauseUnclear)}, now: []domain.Finding{breaks("cart", 40)}, same: "breaks/cart"},
		{name: "limits are told apart by name", before: []domain.Finding{limit("errorRate")}, now: []domain.Finding{limit("p95LatencyMs")}, fresh: "limit/p95LatencyMs", gone: "limit/errorRate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := *Check(Run{Findings: tc.now}, &Run{Findings: tc.before}, nil, christmas).Compared
			var worse []domain.Finding
			for _, w := range c.Worse {
				worse = append(worse, w.Now)
			}
			for what, got := range map[string][2]string{
				"new": {where(c.New), tc.fresh}, "worse": {where(worse), tc.worse}, "still there": {where(c.Same), tc.same},
				"gone": {where(c.Gone), tc.gone}, "nobody can tell": {where(unknown(c)), ""},
			} {
				if got[0] != got[1] {
					t.Errorf("%s: got %q, want %q", what, got[0], got[1])
				}
			}
			if want := tc.fresh+tc.worse == ""; c.Clear() != want {
				t.Errorf("Clear() = %v, want %v", c.Clear(), want)
			}
		})
	}
}

// A run knows more about its steps than its findings say.
func TestCompareLooksAtTheStepsToo(t *testing.T) {
	step := func(id string, calls, failed int) verdict.Step {
		return verdict.Step{ID: domain.ID(id), Crowd: verdict.Sample{Calls: calls, Failed: failed}}
	}
	run := func(fs []domain.Finding, steps ...verdict.Step) *Run {
		return &Run{Findings: fs, Verdict: &verdict.Analysis{Steps: steps}}
	}

	// Two failures were too few for a finding. Three are enough, and hardly news.
	before := run(nil, step("cart", 100, 2))
	now := run([]domain.Finding{fails("cart", 3, 100, verdict.CauseUnclear)}, step("cart", 100, 3))
	if c := Check(*now, before, nil, christmas).Compared; !c.Clear() || where(c.Same) != "fails/cart" {
		t.Errorf("a step that failed before is not new, got %+v", c)
	}
	now = run([]domain.Finding{fails("cart", 30, 100, verdict.CauseUnclear)}, step("cart", 100, 30))
	if c := Check(*now, before, nil, christmas).Compared; len(c.Worse) != 1 || c.Worse[0].Before.Count != 2 {
		t.Errorf("30 of 100 are far worse than 2, got %+v", c)
	}

	// Five tries without a failure say nothing about one in thirty.
	before = run(nil, step("cart", 5, 0))
	now = run([]domain.Finding{fails("cart", 10, 300, verdict.CauseBug)}, step("cart", 300, 10))
	if c := Check(*now, before, nil, christmas).Compared; !c.Clear() || len(c.Beyond) != 1 || c.Beyond[0].Other.Calls != 5 {
		t.Errorf("nobody could have seen it before, got %+v", c)
	}
	before = run(nil, step("cart", 900, 0))
	if c := Check(*now, before, nil, christmas).Compared; where(c.New) != "fails/cart" {
		t.Errorf("900 tries would have shown it, got %+v", c)
	}

	// Nobody gets to the checkout when the cart fails for everybody.
	before = run([]domain.Finding{breaks("pay", 36)}, step("pay", 200, 60))
	for name, now := range map[string]*Run{
		"hardly anybody reached it": run(nil, step("pay", 4, 0)),
		"nobody reached it":         run(nil, step("pay", 0, 0)),
		"it was left out":           run(nil, step("cart", 200, 0)),
	} {
		if c := Check(*now, before, nil, christmas).Compared; len(c.Gone) > 0 || len(c.Untested) != 1 || c.Untested[0].UpTo != 0 {
			t.Errorf("%s: the problem is not known to be gone, got %+v", name, c)
		}
	}
}

// A step that breaks behind another one was put to the test only as long as the first one
// still stood.
func TestCompareAtTheSameLoad(t *testing.T) {
	run := func(calls, failed [3]int, fs ...domain.Finding) *Run {
		v := &verdict.Analysis{Peak: verdict.Load{RPS: 90}, Levels: []verdict.Load{{RPS: 30}, {RPS: 60}, {RPS: 90}}}
		s := verdict.Step{ID: "pay"}
		for i, n := range calls {
			s.Levels = append(s.Levels, verdict.Level{Calls: n, Failed: failed[i]})
			s.Crowd.Calls += n
			s.Crowd.Failed += failed[i]
		}
		v.Steps = []verdict.Step{s, {ID: "cart"}}
		return &Run{Findings: fs, Verdict: v}
	}
	now := run([3]int{100, 100, 100}, [3]int{0, 0, 50}, breaks("pay", 85))
	atThePeak := run([3]int{100, 100, 100}, [3]int{0, 0, 50}, breaks("pay", 110)) // for a second it was that much
	unclear := func(count int) domain.Finding { return fails("pay", count, 300, verdict.CauseUnclear) }
	for _, tc := range []struct {
		name   string
		before *Run
		now    *Run
		want   string
	}{
		{"it was fine at that load", run([3]int{100, 100, 100}, [3]int{}, breaks("cart", 90)), now, "new"},
		{"it was fine at the highest load", run([3]int{100, 100, 100}, [3]int{}), atThePeak, "new"},
		{"it failed now and then", run([3]int{100, 100, 100}, [3]int{1, 2, 2}, unclear(5)), now, "worse"},
		{"it failed now and then, but not then", run([3]int{100, 100, 100}, [3]int{3, 2, 0}, unclear(5)), now, "new"},
		{"it failed as often at that load", run([3]int{100, 100, 100}, [3]int{0, 0, 40}, unclear(40)), now, "still there"},
		{"it failed before, and nearly nobody got there", run([3]int{100, 100, 2}, [3]int{3, 2, 0}, unclear(5)), now, "unknown before"},
		{"nearly nobody got there at that load", run([3]int{100, 100, 3}, [3]int{}, breaks("cart", 30)), now, "unknown before"},
		{"it was in trouble then, too", run([3]int{100, 100, 20}, [3]int{0, 0, 6}, breaks("cart", 30)), now, "unknown before"},
	} {
		c, got := Check(*tc.now, tc.before, nil, christmas).Compared, "still there"
		switch {
		case len(c.New) > 0:
			got = "new"
		case len(c.Worse) > 0:
			got = "worse"
			if was := c.Worse[0].Before; was.Count != 2 || was.Calls != 100 {
				t.Errorf("%s: it is held against %d of %d, which was not under this load", tc.name, was.Count, was.Calls)
			}
		case len(c.Beyond) > 0:
			got = "unknown before"
		}
		if got != tc.want {
			t.Errorf("%s: %s, want %s (%+v)", tc.name, got, tc.want, c)
		}
	}
	// The same the other way around: it takes a proper test to say that a break is gone.
	for name, tc := range map[string]struct {
		after *Run
		gone  bool
	}{
		"it holds now":                          {run([3]int{100, 100, 100}, [3]int{}), true},
		"hardly anybody was there at that load": {run([3]int{100, 100, 4}, [3]int{}), false},
		"it still fails, only not as badly":     {run([3]int{100, 100, 100}, [3]int{0, 0, 35}), false},
	} {
		if c := Check(*tc.after, now, nil, christmas).Compared; (len(c.Gone) == 1) != tc.gone || (len(c.Untested) == 1) == tc.gone {
			t.Errorf("%s: %+v", name, c)
		}
	}
}

// Two runs are not always made with the same load, and a run that breaks early ends early.
func TestCompareKnowsHowFarTheRunsWent(t *testing.T) {
	run := func(peak float64, fs ...domain.Finding) *Run {
		calls := verdict.Sample{Calls: 500}
		v := &verdict.Analysis{Peak: verdict.Load{RPS: peak}, Steps: []verdict.Step{{ID: "pay", Crowd: calls}, {ID: "cart", Crowd: calls}}}
		return &Run{Findings: fs, Verdict: v}
	}
	for _, tc := range []struct {
		name             string
		before, now      *Run
		beyond, untested string
		upTo             float64
		clear            bool
	}{
		{"it breaks where nobody has been before", run(50), run(200, breaks("pay", 120)), "breaks/pay", "", 50, true},
		{"the first bottleneck is gone, the next one shows", run(40, breaks("cart", 30)), run(80, breaks("pay", 60)), "breaks/pay", "", 40, true},
		{"it breaks at a load it held before", run(50), run(50, breaks("pay", 30)), "", "", 0, false},
		{"it breaks at the very end of the same climb", run(50), run(50, breaks("pay", 53)), "", "", 0, false},
		{"less load than last time", run(80, breaks("pay", 60)), run(20), "", "breaks/pay", 20, true},
		{"a bug needs no load", run(20), run(80, fails("cart", 9, 100, verdict.CauseBug)), "", "", 0, false},
	} {
		c := Check(*tc.now, tc.before, nil, christmas).Compared
		for what, got := range map[string]struct {
			got  []Unknown
			want string
		}{"beyond": {c.Beyond, tc.beyond}, "untested": {c.Untested, tc.untested}} {
			if (len(got.got) > 0) != (got.want != "") {
				t.Errorf("%s: %s = %+v, want %q", tc.name, what, got.got, got.want)
			}
			for _, u := range got.got {
				if where([]domain.Finding{u.Finding}) != got.want || u.UpTo != tc.upTo {
					t.Errorf("%s: %s = %+v up to %v, want %s up to %v", tc.name, what, u.Finding, u.UpTo, got.want, tc.upTo)
				}
			}
		}
		if c.Clear() != tc.clear {
			t.Errorf("%s: Clear() = %v, want %v (%+v)", tc.name, c.Clear(), tc.clear, c)
		}
	}
}

func parse(t *testing.T, text string) []KnownIssue {
	t.Helper()
	known, err := ParseKnownIssues([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return known
}

func TestKnownIssuesPassUntilTheirDay(t *testing.T) {
	known := parse(t, `
- category: breaks
  where: pay
  reason: the new database comes in January
  expires: 2026-12-25
- category: fails
  where: cart
  reason: nobody buys that item
  expires: 2026-12-24
`)
	now := Run{Findings: []domain.Finding{breaks("pay", 36), fails("cart", 8, 100, verdict.CauseBug), limit("errorRate")}}
	r := Check(now, nil, known, christmas)
	if got := where(r.Open); got != "fails/cart limit/errorRate" {
		t.Errorf("open are %q, want what nobody accepted and what expired yesterday", got)
	}
	if len(r.Accepted) != 1 || r.Accepted[0].Finding.Where != "pay" || r.Accepted[0].Issue.Reason != known[0].Reason {
		t.Errorf("accepted = %+v, want pay with its reason", r.Accepted)
	}
	if len(r.Expired) != 1 || r.Expired[0].Where != "cart" {
		t.Errorf("expired = %+v, want cart", r.Expired)
	}
	if r.Compared != nil {
		t.Error("there is nothing to compare with")
	}

	// Its own day still counts, in every time zone that has begun it.
	if r := Check(now, nil, known, time.Date(2026, 12, 25, 23, 59, 0, 0, time.UTC)); len(r.Accepted) != 1 {
		t.Error("it passes until the end of its day")
	}
	if r := Check(now, nil, known, time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)); len(r.Accepted) != 0 {
		t.Error("it passes no longer than its day")
	}
}

func TestKnownIssuesInAComparison(t *testing.T) {
	known := parse(t, `[{category: breaks, where: pay, reason: r, expires: 2027-01-31}]`)
	was := &Run{Findings: []domain.Finding{breaks("pay", 36)}}
	r := Check(Run{Findings: []domain.Finding{breaks("pay", 10)}}, was, known, christmas)
	if !r.Compared.Clear() || len(r.Compared.Gone)+len(r.Compared.Untested) > 0 || len(r.Accepted) != 1 {
		t.Errorf("an accepted problem is neither worse nor gone, got %+v", r)
	}
	// Knowing about one step is no reason to be silent about another, not even when both
	// give way in the same moment.
	if r := Check(Run{Findings: []domain.Finding{breaks("pay", 30), breaks("cart", 30)}}, nil, known, christmas); where(r.Open) != "breaks/cart" {
		t.Errorf("another step is another problem, got %+v", r.Open)
	}
	// A break and a bug of the same step are two things to fix.
	if r := Check(Run{Findings: []domain.Finding{fails("pay", 9, 100, verdict.CauseBoth)}}, nil, known, christmas); len(r.Open) != 1 {
		t.Error("accepting that it breaks under load must not hide that it fails without")
	}
}

// TestWhatIsKnownOfAStep: somebody accepted that one cart in a hundred fails, and the gate
// stayed open when 218 of 228 did.
func TestWhatIsKnownOfAStep(t *testing.T) {
	for _, cause := range []verdict.Cause{verdict.CauseUnclear, verdict.CauseLoad, verdict.CauseLasting, verdict.CauseBoth} {
		broke := breaks("cart", 9)
		broke.Cause, broke.Count, broke.Calls = string(cause), 218, 228
		known := parse(t, `[{category: fails, where: cart, reason: r, expires: 2027-01-31}]`)
		if r := Check(Run{Findings: []domain.Finding{broke}}, nil, known, christmas); where(r.Open) != "breaks/cart" {
			t.Errorf("cause %s: it lets a break pass that nobody knew of: %+v", cause, r)
		}
		// What is known to break may stumble in the next run, and nobody has to say so twice.
		known = parse(t, `[{category: breaks, where: cart, reason: r, expires: 2027-01-31}]`)
		stumbled := cause != verdict.CauseBoth // that one fails without any load
		if r := Check(Run{Findings: []domain.Finding{fails("cart", 9, 200, cause)}}, nil, known, christmas); (len(r.Accepted) == 1) != stumbled {
			t.Errorf("cause %s: %+v", cause, r)
		}
	}
	known := parse(t, `[{category: limit, where: cart, reason: r, expires: 2027-01-31}]`)
	if r := Check(Run{Findings: []domain.Finding{fails("cart", 9, 200, verdict.CauseUnclear)}}, nil, known, christmas); len(r.Accepted) != 0 {
		t.Errorf("a limit of the user's own says nothing about a step: %+v", r)
	}
}

func TestAKnownIssueHasToBeComplete(t *testing.T) {
	const good = "category: fails, where: cart, reason: r, expires: 2027-01-31"
	for text, says := range map[string]string{
		strings.Replace(good, "category: fails, ", "", 1):       "category",
		strings.Replace(good, "where: cart, ", "", 1):           "where",
		strings.Replace(good, "reason: r", "reason: ", 1):       "reason",
		strings.Replace(good, ", expires: 2027-01-31", "", 1):   "expires",
		strings.Replace(good, "2027-01-31", "31.1.2027", 1):     "31.1.2027",
		strings.Replace(good, "fails", "contract", 1):           "contract",
		strings.Replace(good, "where: cart", "wher: cart", 1):   "wher",
		strings.Replace(good, "reason: r", "severity: high", 1): "severity",
	} {
		if _, err := ParseKnownIssues([]byte("- {" + good + "}\n- {" + text + "}")); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("{%s}: got %v, want an error about %s", text, err, says)
		}
	}
	if known, err := ParseKnownIssues(nil); err != nil || len(known) != 0 {
		t.Errorf("an empty file has no known issues, got %v, %v", known, err)
	}
	if known := parse(t, "- {"+good+"}"); !slices.ContainsFunc(known, func(k KnownIssue) bool { return k.Where == "cart" }) {
		t.Errorf("got %+v", known)
	}
}
