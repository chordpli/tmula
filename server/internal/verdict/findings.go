package verdict

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

const (
	// A step whose failures nobody can explain yet is reported when there were at least
	// repeated of them, in more than one of seldom requests. Below that it may have been
	// a hiccup, and a pipeline that stops for hiccups is soon switched off.
	repeated = 3
	seldom   = 100
)

// Findings lists what there is to fix after a run, one entry for each: the step that
// gives way first, every step that fails whoever comes, and every limit the run went
// over. The gates of a pipeline count them, so nothing is in it that may have been
// chance or this computer's own doing.
//
// a is nil for a run of which only the totals are known.
func Findings(run domain.ID, a *Analysis, totals obs.Stats, limits *domain.Limits) []domain.Finding {
	var out []domain.Finding
	switch {
	case a == nil:
		out = fromTotals(totals)
	case a.Outcome == OutcomeUnreachable:
		return nil // nothing was tested
	default:
		out = a.findings()
	}
	out = append(out, exceeded(totals, limits)...)
	for i := range out {
		out[i].RunID = run
	}
	return out
}

func (a *Analysis) findings() []domain.Finding {
	var out []domain.Finding
	for _, s := range a.broken() {
		out = append(out, domain.Finding{
			Category: domain.FindingBreaks, Where: string(s.ID),
			Cause: string(s.Cause), RPS: s.BrokeAt.RPS, Count: s.Worst.Bad(), Calls: s.Worst.Calls,
			Text: about(s, func(lang string) string { return a.breakPhrase(lang, s) }),
		})
	}
	steps := slices.Clone(a.Steps)
	for _, s := range a.Steps {
		if steps = append(steps, s.amidst()...); s.others != nil {
			steps = append(steps, *s.others)
		}
	}
	for _, s := range steps {
		// A handful of requests is all that some scenarios are made of. Then a step that
		// never worked is no hiccup.
		if s.failsByItself() || a.Outcome == OutcomeThin && s.neverWorked() {
			met := s.Met()
			if s.others != nil {
				met.Bad -= s.others.Met().Bad // this one is about the addresses only
			}
			out = append(out, domain.Finding{
				Category: domain.FindingFails, Where: string(s.ID),
				Cause: string(s.Cause), Count: met.Bad, Calls: met.Calls,
				Text: about(s, func(lang string) string { return a.failPhrase(lang, s) }),
			})
		}
	}
	return out
}

// broken lists the steps that gave way to the load, the first one first.
func (a *Analysis) broken() []Step {
	var out []Step
	for _, s := range a.Steps {
		if s.State == StateBroken && s.BrokeAt != nil && !s.FromStart && s.Cause != CauseBug {
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(x, y Step) int {
		if x.ID == a.Step || y.ID == a.Step {
			return cmp.Compare(btoi(y.ID == a.Step), btoi(x.ID == a.Step))
		}
		return cmp.Compare(x.BrokeAt.Second, y.BrokeAt.Second)
	})
	return out
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Met is how often visitors found the step slow or failing. The visits that were walked
// again are left out: they were chosen because they had gone wrong.
func (s Step) Met() Tries {
	return Tries{Calls: s.Before.Calls + s.Crowd.Calls, Bad: s.Before.Bad() + s.Crowd.Bad()}
}

// failsByItself reports whether the step has a fault that is there without a crowd, or
// keeps failing for a reason nobody knows yet. A step that broke has given way to the
// load, or to the step that broke before it.
func (s Step) failsByItself() bool {
	switch {
	case s.isBug(), s.FromStart:
		return true
	case s.State != StateFailing || s.Stalled || s.stumble != nil:
		return false
	case s.steady, s.Cause == CauseLasting && len(s.OnlyURLs) > 0:
		return true // the second kind has never worked again, however few have met it
	}
	// Slow answers don't count here. Every server has a few when it is busy.
	all := s.overall()
	return tooOften(all.Failed, all.Calls)
}

// isBug reports whether the step is proven to fail for a lone visitor, too.
func (s Step) isBug() bool { return s.Cause == CauseBug || s.Cause == CauseBoth }

func (s Step) neverWorked() bool {
	all := s.overall()
	return all.Calls > 0 && all.Failed == all.Calls
}

func tooOften(failed, calls int) bool { return failed >= repeated && failed*seldom > calls }

// about names the step and says something about it, in every language.
func about(s Step, what func(lang string) string) domain.Text {
	return domain.Text{
		LangEnglish: s.Label + " " + what(LangEnglish),
		LangKorean:  s.Label + " 단계가 " + what(LangKorean),
	}
}

// breakPhrase says when a step gives way that is on the list.
func (a *Analysis) breakPhrase(lang string, s Step) string {
	rps, later := a.brokeAt(s)
	if later > 0 {
		first := a.StepByID(a.Step).Label
		when := say(lang, "breaks "+plural(int(later), "second")+" after "+first, first+" 단계보다 "+rate(later)+"초 늦게 ")
		if n := rate(math.Round(s.Passed)); s.Passed > 0 {
			when += say(lang, ", for "+n+" seconds", n+"초 동안 ")
		}
		return when + say(lang, "", "무너져요")
	}
	at := rate(rps)
	if n := rate(math.Round(s.Passed)); s.Passed > 0 {
		return say(lang, fmt.Sprintf("breaks at about %s requests/s for %s seconds", at, n), fmt.Sprintf("초당 %s건쯤에서 %s초 동안 무너져요", at, n))
	}
	return say(lang, fmt.Sprintf("breaks at about %s requests/s", at), fmt.Sprintf("초당 %s건쯤부터 무너져요", at))
}

// failPhrase says how a step fails that is on the list. A step may be there twice, for
// giving way to the load and for a bug; this is about the bug then.
func (a *Analysis) failPhrase(lang string, s Step) string {
	if s.Cause != CauseBoth {
		return a.stepPhrase(lang, s)
	}
	fails := say(lang, "fails", "실패해요")
	if s.Symptom == SymptomSlow {
		fails = say(lang, "is slow", "느려요")
	}
	often := oneIn(lang, share(s.Alone.Bad, s.Alone.Calls))
	return say(lang, fmt.Sprintf("%s %s, even alone", fails, often), fmt.Sprintf("혼자여도 %s %s", often, fails))
}

// wholeRun is where something is wrong when only totals are known.
const wholeRun = "run"

func fromTotals(t obs.Stats) []domain.Finding {
	if !tooOften(t.Errors, t.Total) {
		return nil
	}
	often := func(lang string) string { return oneIn(lang, t.ErrorRate) }
	return []domain.Finding{{
		Category: domain.FindingFails, Where: wholeRun, Cause: string(CauseUnclear), Count: t.Errors, Calls: t.Total,
		Text: domain.Text{
			LangEnglish: fmt.Sprintf("Requests fail %s. This run only has totals, so it can't say in which step", often(LangEnglish)),
			LangKorean:  fmt.Sprintf("요청이 %s 실패해요. 합계만 모은 실행이라 어느 단계인지는 알 수 없어요", often(LangKorean)),
		},
	}}
}

// exceeded lists the limits a run went over. They go by the name they have in a
// scenario.
func exceeded(t obs.Stats, limits *domain.Limits) []domain.Finding {
	if limits == nil || t.Total == 0 {
		return nil
	}
	var out []domain.Finding
	if limits.ErrorRate > 0 && t.ErrorRate > limits.ErrorRate {
		got, limit := apart(100*t.ErrorRate, 100*limits.ErrorRate)
		out = append(out, domain.Finding{
			Category: domain.FindingLimit, Where: "errorRate", Count: t.Errors, Calls: t.Total,
			Text: domain.Text{
				LangEnglish: fmt.Sprintf("%s%% of the requests failed, the limit is %s%%", got, limit),
				LangKorean:  fmt.Sprintf("요청의 %s%%가 실패해서 한도 %s%%를 넘었어요", got, limit),
			},
		})
	}
	if limits.P95LatencyMs > 0 && t.P95 > limits.P95LatencyMs {
		got, limit := apart(t.P95, limits.P95LatencyMs)
		out = append(out, domain.Finding{
			Category: domain.FindingLimit, Where: "p95LatencyMs",
			Text: domain.Text{
				LangEnglish: fmt.Sprintf("the slowest 5%% of the requests took %s ms or more, the limit is %s ms", got, limit),
				LangKorean:  fmt.Sprintf("가장 느린 5%%의 요청이 %sms 넘게 걸려서 한도 %sms를 넘었어요", got, limit),
			},
		})
	}
	return out
}

// apart writes a number and the limit it went over with as many digits as it takes to
// tell them apart: "1% failed, the limit is 1%" helps nobody.
func apart(got, limit float64) (string, string) {
	text := func(v float64, digits int) string { return strconv.FormatFloat(v, 'f', digits, 64) }
	digits := 0
	if got < 10 {
		digits = 1
	}
	for digits < 4 && text(got, digits) == text(limit, digits) {
		digits++
	}
	trim := func(s string) string {
		if strings.Contains(s, ".") {
			s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
		}
		return s
	}
	return trim(text(got, digits)), trim(text(limit, 4))
}
