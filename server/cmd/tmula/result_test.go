package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// answered is a report with the answer of a shop whose checkout gives way.
func answered() cliReport {
	var rep cliReport
	rep.Run.ID, rep.Run.Status = "run-9", "completed"
	rep.Stats.Total, rep.Stats.Errors, rep.Stats.ErrorRate = 480, 72, 0.15
	text := func(headline, why, next, browse, checkout, thanks string) verdict.Text {
		return verdict.Text{Headline: headline, Why: why, Next: []string{next},
			Steps: map[string]string{"browse": browse, "checkout": checkout, "thanks": thanks}}
	}
	rep.Verdict = &verdict.Analysis{
		Outcome: verdict.OutcomeBroke, Step: "checkout",
		Steps: []verdict.Step{
			{ID: "browse", Label: "GET /browse", State: verdict.StateOK,
				Before: verdict.Sample{Calls: 5, P50: 7}, Crowd: verdict.Sample{Calls: 1265, P50: 8}, Worst: verdict.Sample{Calls: 1265, P50: 8}, Alone: verdict.Tries{Calls: 8}},
			{ID: "checkout", Label: "POST /checkout", State: verdict.StateBroken, Cause: verdict.CauseLoad,
				Before: verdict.Sample{Calls: 5, P50: 703}, Crowd: verdict.Sample{Calls: 140, Failed: 53, P50: 950},
				Worst: verdict.Sample{Calls: 90, Failed: 50, P50: 1104}, Alone: verdict.Tries{Calls: 10, Bad: 1},
				Failures: []verdict.Failure{
					{Count: 50, Status: 503, Answer: `{"error":"no free connection"}`, At: time.Date(2026, 12, 24, 15, 4, 5, 0, time.Local), URL: "/checkout?coupon=1"},
					{Count: 3, Class: obs.TimeoutClass},
				}},
			{ID: "thanks", Label: "GET /thanks", State: verdict.StateUnseen},
		},
		Text: map[string]verdict.Text{
			"en": text("POST /checkout breaks first, at 5.7× your busiest minute.",
				"From about 42 requests/s on, 5 in 10 requests failed, mostly with 503. So it's the load, not a bug.",
				"Look in the server log for the 503 errors of POST /checkout.",
				"fine all the way", "broke at 42 requests/s", "no visitor got this far"),
			"ko": text("POST /checkout 단계가 가장 먼저 무너졌어요.",
				"초당 42건쯤부터 10번에 5번꼴로 실패했어요(주로 503). 그래서 버그가 아니라 부하 때문이에요.",
				"서버 로그에서 503 오류를 찾아보세요.",
				"끝까지 괜찮아요", "초당 42건에서 무너졌어요", "여기까지 온 방문자가 없어요"),
		},
	}
	return rep
}

// TestPrintResult: the answer comes first, in the words of the verdict and not in ours,
// then the reason, then one row per step, then what to do.
func TestPrintResult(t *testing.T) {
	rep := answered()
	for l, order := range map[lang][]string{
		english: {"What to do now", "Run it again", "GET /browse 0 of 1,265 7 ms -> 8 ms 8 of 8 fine all the way",
			"POST /checkout 53 of 140 703 ms -> 1.1 s 9 of 10 broke at 42 requests/s " +
				`e.g. 15:04:05 POST /checkout?coupon=1 -> 503 "{"error":"no free connection"}"`, "GET /thanks - - - no visitor got this far"},
		korean: {"이제 할 일", "다시 실행하기", "GET /browse 0/1,265 7 ms -> 8 ms 8/8 끝까지 괜찮아요",
			"POST /checkout 53/140 703 ms -> 1.1초 9/10 초당 42건에서 무너졌어요 " +
				`예: 15:04:05 POST /checkout?coupon=1 -> 503 "{"error":"no free connection"}"`, "GET /thanks - - - 여기까지 온 방문자가 없어요"},
	} {
		var out bytes.Buffer
		again := followUp{order[1], "tmula run access.log"}
		printResult(screen{w: &out, width: 100}, l, rep, []followUp{again})
		got := strings.Join(strings.Fields(out.String()), " ")
		text := rep.Verdict.Text[string(l)]
		at := -1
		for _, want := range []string{text.Headline, text.Why, order[2], order[3], order[4], order[0] + " 1. " + text.Next[0], order[1] + " tmula run access.log"} {
			i := strings.Index(got, want)
			if i < 0 {
				t.Fatalf("%s: %q is missing:\n%s", l, want, out.String())
			}
			if i < at {
				t.Errorf("%s: %q comes too early:\n%s", l, want, out.String())
			}
			at = i
		}
		if strings.Contains(out.String(), "\x1b") {
			t.Errorf("%s: escape codes without a terminal", l)
		}
	}

	var out bytes.Buffer
	printResult(screen{w: &out, width: 100, color: true}, english, rep, nil)
	if !strings.Contains(out.String(), "\x1b[1;31mPOST /checkout breaks first") {
		t.Errorf("on a terminal the headline of a break is not bold and red:\n%q", out.String()[:120])
	}
}

// TestPrintResultWithoutLoad: columns and tables that have nothing to say are left out.
func TestPrintResultWithoutLoad(t *testing.T) {
	print := func(o verdict.Outcome) string {
		rep := answered()
		rep.Verdict.Outcome = o
		for i := range rep.Verdict.Steps {
			rep.Verdict.Steps[i].Crowd = verdict.Sample{}
		}
		var out bytes.Buffer
		printResult(screen{w: &out, width: 100}, english, rep, nil)
		return out.String()
	}
	if got := print(verdict.OutcomeBlocked); strings.Contains(got, "crowd") || !strings.Contains(got, "GET /browse") || !strings.Contains(got, "8 of 8") {
		t.Errorf("no load was sent, so only the lone visits count:\n%s", got)
	}
	if got := print(verdict.OutcomeUnreachable); strings.Contains(got, "GET /browse") {
		t.Errorf("a server that is down needs no table:\n%s", got)
	}

	// Everybody came at once, nobody alone.
	rep := answered()
	for i := range rep.Verdict.Steps {
		rep.Verdict.Steps[i].Before, rep.Verdict.Steps[i].Alone = verdict.Sample{}, verdict.Tries{}
	}
	var out bytes.Buffer
	printResult(screen{w: &out, width: 100}, english, rep, nil)
	if !strings.Contains(out.String(), "Usual time") || strings.Contains(strings.ToLower(out.String()), "alone ->") || strings.Contains(out.String(), "- ->") {
		t.Errorf("there are no lone visits to compare with:\n%s", out.String())
	}

	// Ctrl-C before the first visitor.
	rep = answered()
	rep.Verdict.Outcome = verdict.OutcomeStopped
	rep.Verdict.Text["en"] = verdict.Text{Headline: "Stopped before any load was sent.", Next: []string{"Let it run."}}
	for i := range rep.Verdict.Steps {
		rep.Verdict.Steps[i].Before, rep.Verdict.Steps[i].Crowd = verdict.Sample{}, verdict.Sample{}
	}
	out.Reset()
	printResult(screen{w: &out, width: 100}, english, rep, nil)
	if want := "Stopped before any load was sent.\n\nWhat to do now\n  1. Let it run.\n"; out.String() != want {
		t.Errorf("nobody was sent, so there is little to say:\n%s\nwant:\n%s", out.String(), want)
	}
	if md := markdownReport(english, rep, ""); !strings.HasPrefix(md, "## Stopped before any load was sent.\n\n**What to do now**") {
		t.Errorf("the same goes for the pull request:\n%s", md)
	}
}

// TestOneFailure: one request of a step that went wrong, in words to search one's own
// log with.
func TestOneFailure(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 0, 7, 0, time.Local)
	step := func(label string, f verdict.Failure) verdict.Step {
		f.At = at
		return verdict.Step{Label: label, Failures: []verdict.Failure{f}}
	}
	for _, c := range []struct {
		step   verdict.Step
		en, ko string
	}{
		{step("GET /items/{id}", verdict.Failure{Status: 500, URL: "/items/113", Answer: "boom"}),
			`e.g. 09:00:07 GET /items/113 -> 500 "boom"`, `예: 09:00:07 GET /items/113 -> 500 "boom"`},
		{step("Pay", verdict.Failure{Status: 409, URL: "/pay"}), "e.g. 09:00:07 /pay -> 409", "예: 09:00:07 /pay -> 409"},
		{step("GET /a", verdict.Failure{Status: 200, Slow: true, LatencyMs: 3200, URL: "/a"}),
			"e.g. 09:00:07 GET /a -> 200 after 3.2 s", "예: 09:00:07 GET /a -> 3.2초 만에 200"},
		{step("GET /a", verdict.Failure{Class: obs.TimeoutClass}), "e.g. 09:00:07 GET /a -> no answer in time", "예: 09:00:07 GET /a -> 제때 답이 없었어요"},
		{step("GET /a", verdict.Failure{Class: obs.TransportClass}), "e.g. 09:00:07 GET /a -> the connection broke", "예: 09:00:07 GET /a -> 연결이 끊겼어요"},
		{step("GET /a", verdict.Failure{Status: 200, Class: obs.LoginClass}), "e.g. 09:00:07 GET /a -> the login page", "예: 09:00:07 GET /a -> 로그인 화면"},
		{step("GET /a", verdict.Failure{Status: 200, Class: obs.IncompleteClass}),
			"e.g. 09:00:07 GET /a -> 200, but without a value the next step needs", "예: 09:00:07 GET /a -> 200, 하지만 다음 단계에 필요한 값이 없어요"},
		{verdict.Step{Label: "GET /a"}, "", ""},
	} {
		if en, ko := oneFailure(english, c.step), oneFailure(korean, c.step); en != c.en || ko != c.ko {
			t.Errorf("got  %q\nand  %q\nwant %q\nand  %q", en, ko, c.en, c.ko)
		}
	}
	// It may have been this computer that was slow: no example, and no alarming colour.
	stalled := step("GET /a", verdict.Failure{Status: 200, Slow: true})
	stalled.State, stalled.Stalled = verdict.StateBroken, true
	if got := oneFailure(english, stalled); got != "" || stepStyle(stalled) != faint {
		t.Errorf("a stalled step shows %q in %q, want nothing, faint", got, stepStyle(stalled))
	}
}

// TestBareReport: a run without a verdict shows its numbers, and what they say.
func TestBareReport(t *testing.T) {
	rep := sampleReport()
	rep.Run.KillReason = "auto: error rate"
	for l, wants := range map[lang][]string{
		english: {"run-7: completed 414 requests, 6 failed (1.5%) p50 9 ms, p95 25 ms, p99 46 ms, longest 81 ms answers: 200:408 500:6 Requests fail"},
		korean:  {"run-7: completed 요청 414건 가운데 6건 실패(1.5%) p50 9 ms, p95 25 ms, p99 46 ms, 가장 긴 응답 81 ms 응답: 200:408 500:6 Requests fail"},
	} {
		var out bytes.Buffer
		printReport(&out, l, rep)
		wantAll(t, string(l), out.String(), wants...)
	}
}

// TestLimitsAreTold: the verdict doesn't know them, so the result has to.
func TestLimitsAreTold(t *testing.T) {
	rep := answered()
	rep.Findings = []domain.Finding{problem(domain.FindingBreaks, "checkout", "already in the answer"), problem(domain.FindingLimit, "errorRate", "15% failed, the limit is 5%")}
	var out bytes.Buffer
	printResult(screen{w: &out, width: 100}, english, rep, nil)
	wantAll(t, "a limit", out.String(), "15% failed, the limit is 5%. What to do now")
	if strings.Contains(out.String(), "already in the answer") {
		t.Errorf("a problem the answer tells is told twice:\n%s", out.String())
	}
}

func TestNumbers(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -4321: "-4,321"} {
		if got := comma(n); got != want {
			t.Errorf("comma(%d) = %q, want %q", n, got, want)
		}
	}
	for v, want := range map[float64]string{0.4: "0.4", 7.33: "7.3", 5: "5", 41.6: "42", 1234.5: "1,235"} {
		if got := rate(v); got != want {
			t.Errorf("rate(%v) = %q, want %q", v, got, want)
		}
	}
	for ms, want := range map[float64]string{0.2: "<1 ms", 14.4: "14 ms", 999.6: "1000 ms", 1104: "1.1 s", 2000: "2 s"} {
		if got := millis(english, ms); got != want {
			t.Errorf("millis(%v) = %q, want %q", ms, got, want)
		}
	}
}
