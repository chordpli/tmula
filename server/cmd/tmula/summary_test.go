package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

func sampleReport() cliReport {
	var r cliReport
	r.Run.ID = "run-7"
	r.Run.Status = "completed"
	r.Run.Mode = "local"
	r.Stats.Total = 414
	r.Stats.Errors = 6
	r.Stats.ErrorRate = 0.0145
	r.Stats.P50, r.Stats.P95, r.Stats.P99, r.Stats.Max = 9, 25, 46, 81
	r.Stats.StatusCounts = map[string]int{"200": 408, "500": 6}
	r.Findings = []domain.Finding{problem(domain.FindingFails, "run", "Requests fail | 1 in 69 `times` <b>")}
	return r
}

// TestMarkdownWithoutVerdict: a run of which only totals are known has nothing but numbers
// to show, so they are not folded away.
func TestMarkdownWithoutVerdict(t *testing.T) {
	r := sampleReport()
	r.Workers = 3
	md := markdownReport(english, r, "")
	wantAll(t, "totals only", md, "## tmula `run-7`: completed with 3 workers",
		// Characters with a meaning in Markdown must not get out of the sentence.
		"Requests fail \\| 1 in 69 \\`times\\` \\<b>.",
		"| 414 | 6 (1.5%) | 9 ms | 25 ms | 46 ms | 81 ms |", "Answers: `200:408 500:6`")
	if strings.Contains(md, "<details>") {
		t.Errorf("the numbers are folded away:\n%s", md)
	}
}

func TestMarkdownOfAStoppedRun(t *testing.T) {
	r := sampleReport()
	r.Run.Status = "killed"
	r.Run.KillReason = "auto: rolling error rate 0.9 over last 50 exceeded threshold 0.5"
	md := markdownReport(english, r, "")
	if !strings.Contains(md, "killed") || !strings.Contains(md, "rolling error rate") {
		t.Errorf("killed run should surface its reason:\n%s", md)
	}
}

func TestMarkdownReportTabulatesServerMetrics(t *testing.T) {
	r := sampleReport()
	r.ServerMetrics = []cliMetricSeries{{Name: "db conns"}}
	r.ServerMetrics[0].Points = []struct {
		TS int64   `json:"ts"`
		V  float64 `json:"v"`
	}{{TS: 1, V: 12}, {TS: 2, V: 3}, {TS: 3, V: 7}}
	r.MetricsError = "broken: prometheus: unknown query"
	md := markdownReport(english, r, "")
	if !strings.Contains(md, "### Server metrics") {
		t.Fatalf("metrics section missing:\n%s", md)
	}
	if !strings.Contains(md, "| db conns | 3 | 3 | 7 | 12 |") {
		t.Errorf("metrics row min/last/max wrong:\n%s", md)
	}
	if !strings.Contains(md, "unknown query") {
		t.Errorf("fetch error note missing:\n%s", md)
	}

	// Without the opt-in, no section appears.
	if md := markdownReport(english, sampleReport(), ""); strings.Contains(md, "Server metrics") {
		t.Errorf("metrics section should be absent when not opted in:\n%s", md)
	}
}

func TestWriteSummaryAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "summary.md")
	if err := os.WriteFile(path, []byte("earlier step\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeSummary(path, "## tmula\n"); err != nil {
		t.Fatalf("writeSummary: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// GITHUB_STEP_SUMMARY is shared by every step in a job, so the writer must
	// append, never truncate.
	if got := string(data); !strings.HasPrefix(got, "earlier step\n") || !strings.Contains(got, "## tmula") {
		t.Errorf("summary should append after existing content, got:\n%s", got)
	}
}

func TestSummaryPathPrefersFlagOverEnv(t *testing.T) {
	t.Setenv("GITHUB_STEP_SUMMARY", "/env/summary.md")
	if got := summaryPath("/flag/summary.md"); got != "/flag/summary.md" {
		t.Errorf("summaryPath(flag) = %q, want the explicit flag", got)
	}
	if got := summaryPath(""); got != "/env/summary.md" {
		t.Errorf("summaryPath('') = %q, want the env fallback", got)
	}
	t.Setenv("GITHUB_STEP_SUMMARY", "")
	if got := summaryPath(""); got != "" {
		t.Errorf("summaryPath with no flag and no env = %q, want empty (disabled)", got)
	}
}

// TestMarkdownCallsNobody: outside of code, GitHub takes the "@me" of a path for a
// person and sends them a message.
func TestMarkdownCallsNobody(t *testing.T) {
	rep := answered()
	text := rep.Verdict.Text["en"]
	text.Headline = "GET /users/@me breaks first, at 5.7× your busiest minute."
	rep.Verdict.Text["en"] = text
	rep.Verdict.Steps[0].Label = "GET /users/@me"
	md := markdownReport(english, rep, "")
	if outside := strings.ReplaceAll(md, "`GET /users/@me`", ""); strings.Contains(outside, "/@me") {
		t.Errorf("a person is called:\n%s", md)
	}
	if !strings.Contains(md, "## GET /users/@<!-- -->me breaks first") {
		t.Errorf("the path is no longer readable:\n%s", md)
	}
}

// TestMarkdownAnswer: whoever opens the pull request reads the answer first, and the
// numbers it is made of only if they want to.
func TestMarkdownAnswer(t *testing.T) {
	rep := answered()
	rep.Verdict.Steps[0].Label = "GET /@admin/`x`|y"
	rep.Findings = []domain.Finding{problem(domain.FindingFails, "x", "already in the answer"), problem(domain.FindingLimit, "errorRate", "15% failed, the limit is 5%")}
	md := markdownReport(english, rep, "### What the gates say\n\n")
	if strings.Contains(md, "already in the answer") {
		t.Errorf("a problem the answer tells is told twice:\n%s", md)
	}
	at := -1
	for _, want := range []string{
		"## POST /checkout breaks first, at 5.7× your busiest minute.\n",
		"So it's the load, not a bug.",
		"| Step | Failed | Alone -> crowd | Alone OK | Result |\n|:--|---:|---:|---:|:--|\n",
		"| `GET /@admin/'x'\\|y` | 0 of 1,265 | 7 ms -> 8 ms | 8 of 8 | fine all the way |\n",
		"| `POST /checkout` | 53 of 140 | 703 ms -> 1.1 s | 9 of 10 | broke at 42 requests/s |\n",
		"1. Look in the server log for the 503 errors of POST /checkout.\n",
		"15% failed, the limit is 5%.\n",
		"### What the gates say\n",
		"<details><summary>The numbers of run-9</summary>\n\n| Requests |",
		"| 480 | 72 (15.0%) |",
	} {
		i := strings.Index(md, want)
		if i < 0 {
			t.Fatalf("%q is missing:\n%s", want, md)
		}
		if i < at {
			t.Errorf("%q comes too early:\n%s", want, md)
		}
		at = i
	}
	for _, r := range md {
		if r >= 0x2190 { // arrows, symbols and pictures begin here
			t.Errorf("%q in the summary, want plain text", r)
		}
	}
	if ko := markdownReport(korean, rep, ""); !strings.HasPrefix(ko, "## POST /checkout 단계가 가장 먼저 무너졌어요.") {
		t.Errorf("the Korean summary begins with %.60q", ko)
	}
}
