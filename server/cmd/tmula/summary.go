package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/chordpli/tmula/server/internal/verdict"
)

// summaryPath resolves where the markdown run summary goes: an explicit
// --summary flag wins; otherwise GITHUB_STEP_SUMMARY (set by GitHub Actions for
// every step) makes the summary land on the workflow run page with zero
// configuration. Empty means no summary is written.
func summaryPath(flag string) string {
	if flag != "" {
		return flag
	}
	return os.Getenv("GITHUB_STEP_SUMMARY")
}

// writeSummary appends the markdown to the file, creating it if needed. It
// appends rather than truncates because GITHUB_STEP_SUMMARY is one shared file
// per job: every step's contribution must survive.
func writeSummary(path, md string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("write summary %q: %w", path, err)
	}
	defer f.Close()
	if _, err := f.WriteString(md); err != nil {
		return fmt.Errorf("write summary %q: %w", path, err)
	}
	return nil
}

// markdownReport renders a run for the summary of a job or a comment on a pull request:
// the answer first, in the words of the verdict, then what the gates say (gates, if there
// are any), and the numbers at the end for whoever wants to check them.
func markdownReport(l lang, r cliReport, gates string) string {
	var b strings.Builder
	if r.Verdict == nil {
		fmt.Fprintf(&b, "## tmula %s: %s%s\n\n", mdCode(r.Run.ID), r.Run.Status, workers(l, r))
	} else {
		writeAnswer(&b, l, r.Verdict)
	}
	if r.Run.KillReason != "" {
		fmt.Fprintf(&b, "> **%s** %s\n\n", l.say("Stopped early:", "도중에 멈췄어요:"), mdEscape(r.reason(l)))
	}
	if r.Verdict == nil {
		for _, f := range r.Findings {
			fmt.Fprintf(&b, "%s.\n\n", mdEscape(f.Text[string(l)]))
		}
	} else {
		for _, line := range limitsExceeded(l, r) {
			fmt.Fprintf(&b, "%s\n\n", mdEscape(line))
		}
	}
	// Notes are advice (e.g. that a token may have expired), so they look different.
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "> %s%s\n\n", l.say("Note: ", "참고: "), mdEscape(n[string(l)]))
	}
	b.WriteString(gates)
	if r.Run.ID == "" || r.Stats.Total == 0 {
		return b.String() // nobody answered, so there was no run, or no load was sent
	}
	if r.Verdict != nil {
		fmt.Fprintf(&b, "<details><summary>%s</summary>\n\n", l.say("The numbers of "+r.Run.ID, r.Run.ID+" 실행의 숫자"))
	}
	fmt.Fprintf(&b, "| %s |\n|---:|---:|---:|---:|---:|---:|\n", strings.Join([]string{
		l.say("Requests", "요청"), l.say("Failed", "실패"), "p50", "p95", "p99", l.say("Longest", "가장 긴 응답"),
	}, " | "))
	fmt.Fprintf(&b, "| %s | %s (%.1f%%) | %s | %s | %s | %s |\n\n",
		comma(r.Stats.Total), comma(r.Stats.Errors), r.Stats.ErrorRate*100,
		millis(l, r.Stats.P50), millis(l, r.Stats.P95), millis(l, r.Stats.P99), millis(l, r.Stats.Max))
	if len(r.Stats.StatusCounts) > 0 {
		fmt.Fprintf(&b, "%s `%s`\n\n", l.say("Answers:", "응답:"), formatStatusCounts(r.Stats.StatusCounts))
	}
	writeMetricsSection(&b, l, r)
	if r.Verdict != nil {
		b.WriteString("</details>\n")
	}
	return b.String()
}

// writeAnswer writes what printResult shows on a terminal.
func writeAnswer(b *strings.Builder, l lang, v *verdict.Analysis) {
	t := v.Text[string(l)]
	fmt.Fprintf(b, "## %s\n\n", mdEscape(t.Headline))
	if t.Why != "" {
		fmt.Fprintf(b, "%s\n\n", mdEscape(t.Why))
	}
	if stepsDiffer(v) {
		head, rows := stepTable(l, v)
		fmt.Fprintf(b, "| %s |\n|:--|---:|---:|---:|:--|\n", strings.Join(head, " | "))
		for _, row := range rows {
			row[0] = mdCode(row[0])
			row[len(row)-1] = mdEscape(row[len(row)-1])
			fmt.Fprintf(b, "| %s |\n", strings.Join(row, " | "))
		}
		b.WriteString("\n")
		examples := 0
		for _, st := range v.Steps {
			if one := oneFailure(l, st); one != "" {
				fmt.Fprintf(b, "- %s\n", mdEscape(one))
				examples++
			}
		}
		if examples > 0 {
			b.WriteString("\n")
		}
	}
	if len(t.Next) > 0 {
		fmt.Fprintf(b, "**%s**\n\n", whatNow(l))
		for i, item := range t.Next {
			fmt.Fprintf(b, "%d. %s\n", i+1, mdEscape(item))
		}
		b.WriteString("\n")
	}
}

// mdCode writes a name as code, which also keeps a "@" in it from calling somebody.
// Nothing can be escaped in there, so a backtick is replaced.
func mdCode(s string) string {
	return "`" + strings.NewReplacer("`", "'", "|", `\|`, "\n", " ").Replace(s) + "`"
}

// writeMetricsSection tabulates the run's server-side Prometheus correlation
// (when the run opted in) as min/last/max per series, plus the fetch problem
// when one occurred.
func writeMetricsSection(b *strings.Builder, l lang, r cliReport) {
	if len(r.ServerMetrics) == 0 && r.MetricsError == "" {
		return
	}
	fmt.Fprintf(b, "### %s\n\n", l.say("Server metrics", "서버 지표"))
	if r.MetricsError != "" {
		fmt.Fprintf(b, "> %s %s\n\n", l.say("Some of them could not be fetched:", "가져오지 못한 것이 있어요:"), mdEscape(r.MetricsError))
	}
	if len(r.ServerMetrics) == 0 {
		return
	}
	fmt.Fprintf(b, "| %s |\n|:--|---:|---:|---:|---:|\n", strings.Join([]string{
		l.say("Name", "이름"), l.say("Samples", "표본"), l.say("Lowest", "가장 낮음"), l.say("Last", "마지막"), l.say("Highest", "가장 높음"),
	}, " | "))
	for _, s := range r.ServerMetrics {
		if len(s.Points) == 0 {
			fmt.Fprintf(b, "| %s | 0 | - | - | - |\n", mdEscape(s.Name))
			continue
		}
		minV, maxV := s.Points[0].V, s.Points[0].V
		for _, p := range s.Points[1:] {
			if p.V < minV {
				minV = p.V
			}
			if p.V > maxV {
				maxV = p.V
			}
		}
		fmt.Fprintf(b, "| %s | %d | %.4g | %.4g | %.4g |\n",
			mdEscape(s.Name), len(s.Points), minV, s.Points[len(s.Points)-1].V, maxV)
	}
	b.WriteString("\n")
}

// mdEscape keeps free text from breaking out of a markdown table cell: pipes
// would split the row, a backtick could open a code span, "<" could start raw
// HTML, and newlines would end the row. An "@" would call somebody to the pull
// request: "GET /users/@me" is a common path, and there is a user of that name.
func mdEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "|", `\|`)
	s = strings.ReplaceAll(s, "`", "\\`")
	s = strings.ReplaceAll(s, "<", `\<`)
	s = strings.ReplaceAll(s, "@", "@<!-- -->")
	return strings.ReplaceAll(s, "\n", " ")
}
