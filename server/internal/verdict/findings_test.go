package verdict

import (
	"slices"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// problems are the findings of a run in a short form.
func problems(fs []domain.Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, string(f.Category)+"/"+f.Where)
	}
	return out
}

func TestEveryProblemIsListedOnce(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		srv  Server
		want []string
	}{
		{"healthy", Server{}, nil},
		{"it gives way", Server{Takes: 15, Overload: 0.9}, []string{"breaks/checkout"}},
		{"a bug", Server{Bug: 0.3}, []string{"fails/cart"}},
		{"both", Server{Takes: 15, Overload: 0.9, Bug: 0.3}, []string{"breaks/checkout", "fails/cart"}},
	} {
		right := 0
		const runs = 20
		var last []domain.Finding
		for seed := int64(0); seed < runs; seed++ {
			a := c.srv.Run(seed)
			fs := Findings("r", &a, obs.Stats{}, nil)
			if slices.Equal(problems(fs), c.want) {
				right++
			}
			last = fs
		}
		if right < runs-1 {
			t.Errorf("%s: %d of %d runs list %v; the last one %v", c.name, right, runs, c.want, problems(last))
		}
		for _, f := range last {
			en, ko := f.Text[LangEnglish], f.Text[LangKorean]
			if f.RunID != "r" || f.Cause == "" || f.Count == 0 || f.Calls < f.Count {
				t.Errorf("%s: %+v is incomplete", c.name, f)
			}
			// They stand in lists and in the middle of a line, so they are no sentences.
			if strings.HasSuffix(en, ".") || strings.HasSuffix(ko, ".") || !strings.HasSuffix(ko, "요") || !strings.Contains(ko, " 단계가 ") {
				t.Errorf("%s: %q, %q", c.name, en, ko)
			}
		}
	}
}

func TestFindingsAreWorded(t *testing.T) {
	steps := []Step{
		{ID: "pay", Label: "POST /pay", State: StateBroken, Cause: CauseBoth, Symptom: SymptomErrors, BrokeAt: &Load{RPS: 36.4},
			Before: Sample{Calls: 5}, Worst: Sample{Calls: 60, Failed: 30}, Crowd: Sample{Calls: 100, Failed: 32}, Alone: Tries{Calls: 40, Bad: 5}},
		{ID: "cart", Label: "POST /cart", State: StateFailing, Cause: CauseBug, Symptom: SymptomSlow, usual: 0.1,
			Before: Sample{Calls: 5, Slow: 1}, Crowd: Sample{Calls: 95, Slow: 9}, Alone: Tries{Calls: 40, Bad: 4}},
		{ID: "stock", Label: "GET /stock", State: StateBroken, Cause: CauseLoad, BrokeAt: &Load{RPS: 12, Second: 3}, Passed: 11.2,
			Crowd: Sample{Calls: 80, Failed: 30}, Worst: Sample{Calls: 80, Failed: 30}},
		{ID: "list", Label: "GET /list", State: StateBroken, Cause: CauseLoad, BrokeAt: &Load{RPS: 33, Second: 14.6},
			Crowd: Sample{Calls: 80, Failed: 30}, Worst: Sample{Calls: 80, Failed: 30}},
		{ID: "find", Label: "GET /find", State: StateBroken, Cause: CauseLoad, BrokeAt: &Load{RPS: 36, Second: 20}, Passed: 9,
			Crowd: Sample{Calls: 80, Failed: 30}, Worst: Sample{Calls: 80, Failed: 30}},
		{ID: "map", Label: "GET /map", State: StateBroken, Cause: CauseLoad, BrokeAt: &Load{RPS: 41, Second: 22},
			Crowd: Sample{Calls: 80, Failed: 30}, Worst: Sample{Calls: 80, Failed: 30}},
	}
	a := &Analysis{Outcome: OutcomeBroke, Step: "pay", With: []domain.ID{"stock"}, Steps: steps}
	got := Findings("r", a, obs.Stats{}, nil)
	want := []domain.Finding{
		{RunID: "r", Category: domain.FindingBreaks, Where: "pay", Cause: "both", RPS: 36.4, Count: 30, Calls: 60,
			Text: domain.Text{"en": "POST /pay breaks at about 36 requests/s", "ko": "POST /pay 단계가 초당 36건쯤부터 무너져요"}},
		{RunID: "r", Category: domain.FindingBreaks, Where: "stock", Cause: "load", RPS: 12, Count: 30, Calls: 80,
			Text: domain.Text{"en": "GET /stock breaks at about 36 requests/s for 11 seconds", "ko": "GET /stock 단계가 초당 36건쯤에서 11초 동안 무너져요"}},
		{RunID: "r", Category: domain.FindingBreaks, Where: "list", Cause: "load", RPS: 33, Count: 30, Calls: 80,
			Text: domain.Text{"en": "GET /list breaks 15 seconds after POST /pay", "ko": "GET /list 단계가 POST /pay 단계보다 15초 늦게 무너져요"}},
		{RunID: "r", Category: domain.FindingBreaks, Where: "find", Cause: "load", RPS: 36, Count: 30, Calls: 80,
			Text: domain.Text{"en": "GET /find breaks 20 seconds after POST /pay, for 9 seconds", "ko": "GET /find 단계가 POST /pay 단계보다 20초 늦게 9초 동안 무너져요"}},
		{RunID: "r", Category: domain.FindingBreaks, Where: "map", Cause: "load", RPS: 41, Count: 30, Calls: 80,
			Text: domain.Text{"en": "GET /map breaks at about 41 requests/s", "ko": "GET /map 단계가 초당 41건쯤부터 무너져요"}},
		{RunID: "r", Category: domain.FindingFails, Where: "pay", Cause: "both", Count: 32, Calls: 105,
			Text: domain.Text{"en": "POST /pay fails about 1 in 8 times, even alone", "ko": "POST /pay 단계가 혼자여도 8번에 1번꼴로 실패해요"}},
		{RunID: "r", Category: domain.FindingFails, Where: "cart", Cause: "bug", Count: 10, Calls: 100,
			Text: domain.Text{"en": "POST /cart is slow about 1 in 10 times, even alone", "ko": "POST /cart 단계가 혼자여도 10번에 1번꼴로 느려요"}},
	}
	if len(got) != len(want) {
		t.Fatalf("%v, want %v", problems(got), problems(want))
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Category != w.Category || g.Where != w.Where || g.Cause != w.Cause ||
			g.RPS != w.RPS || g.Count != w.Count || g.Calls != w.Calls || g.Text["en"] != w.Text["en"] || g.Text["ko"] != w.Text["ko"] {
			t.Errorf("got  %+v\nwant %+v", g, w)
		}
	}
	// Whoever reads the table must not take another step for the first one.
	for id, want := range map[domain.ID][2]string{
		"pay":   {"broke at 36 requests/s", "초당 36건에서 무너졌어요"},
		"stock": {"broke at 36 requests/s for 11 seconds", "초당 36건에서 11초 동안 무너졌어요"},
		"list":  {"broke 15 seconds later", "15초 뒤에 무너졌어요"},
		"find":  {"broke 20 seconds later for 9 seconds", "20초 뒤에 9초 동안 무너졌어요"},
		"map":   {"broke at 41 requests/s", "초당 41건에서 무너졌어요"},
	} {
		if en, ko := a.stepPhrase(LangEnglish, *a.StepByID(id)), a.stepPhrase(LangKorean, *a.StepByID(id)); en != want[0] || ko != want[1] {
			t.Errorf("%s: %q, %q", id, en, ko)
		}
	}
}

// TestRareFailuresAreNoFinding: a pipeline that stops for a hiccup is soon switched off.
func TestRareFailuresAreNoFinding(t *testing.T) {
	step := func(failed, calls int, stalled bool) *Analysis {
		return &Analysis{Outcome: OutcomeHeld, Steps: []Step{{ID: "a", Label: "GET /a", State: StateFailing, Cause: CauseUnclear,
			Crowd: Sample{Calls: calls, Failed: failed}, Worst: Sample{Calls: calls, Failed: failed}, Stalled: stalled}}}
	}
	for _, c := range []struct {
		name string
		a    *Analysis
		want int
	}{
		{"two of forty", step(2, 40, false), 0},
		{"three of a thousand", step(3, 1000, false), 0},
		{"three of a hundred", step(3, 100, false), 1},
		{"maybe this computer's own doing", step(30, 100, true), 0},
		{"nobody there", &Analysis{Outcome: OutcomeUnreachable, Steps: step(30, 100, false).Steps}, 0},
	} {
		if got := Findings("r", c.a, obs.Stats{Total: 100, Errors: 30, ErrorRate: 0.3}, nil); len(got) != c.want {
			t.Errorf("%s: %v, want %d", c.name, problems(got), c.want)
		}
	}
}

func TestTotalsAndLimits(t *testing.T) {
	limits := func(rate, p95 float64) *domain.Limits { return &domain.Limits{ErrorRate: rate, P95LatencyMs: p95} }
	stats := func(errors, total int, p95 float64) obs.Stats {
		return obs.Stats{Total: total, Errors: errors, ErrorRate: float64(errors) / float64(max(total, 1)), P95: p95}
	}
	for _, c := range []struct {
		name   string
		stats  obs.Stats
		limits *domain.Limits
		where  []string
		en, ko string // of the last one
	}{
		{"all fine", stats(0, 500, 20), nil, nil, "", ""},
		{"a hiccup", stats(2, 500, 20), nil, nil, "", ""},
		{"many failures", stats(100, 500, 20), nil, []string{"fails/run"},
			"Requests fail about 1 in 5 times. This run only has totals, so it can't say in which step",
			"요청이 5번에 1번꼴로 실패해요. 합계만 모은 실행이라 어느 단계인지는 알 수 없어요"},
		{"within the limits", stats(2, 500, 20), limits(0.01, 300), nil, "", ""},
		{"too many errors", stats(6, 500, 20), limits(0.01, 300), []string{"fails/run", "limit/errorRate"},
			"1.2% of the requests failed, the limit is 1%", "요청의 1.2%가 실패해서 한도 1%를 넘었어요"},
		{"by a hair", stats(5, 498, 20), limits(0.01, 0), []string{"fails/run", "limit/errorRate"},
			"1.004% of the requests failed, the limit is 1%", "요청의 1.004%가 실패해서 한도 1%를 넘었어요"},
		{"too slow", stats(0, 500, 412.4), limits(0.01, 300), []string{"limit/p95LatencyMs"},
			"the slowest 5% of the requests took 412 ms or more, the limit is 300 ms", "가장 느린 5%의 요청이 412ms 넘게 걸려서 한도 300ms를 넘었어요"},
		{"nothing was sent", stats(0, 0, 0), limits(0.01, 300), nil, "", ""},
	} {
		got := Findings("r", nil, c.stats, c.limits)
		if !slices.Equal(problems(got), c.where) {
			t.Errorf("%s: %v, want %v", c.name, problems(got), c.where)
			continue
		}
		if len(got) == 0 {
			continue
		}
		if last := got[len(got)-1].Text; last["en"] != c.en || last["ko"] != c.ko {
			t.Errorf("%s: %q, %q", c.name, last["en"], last["ko"])
		}
	}
}
