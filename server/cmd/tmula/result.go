package main

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// printResult tells the answer the way a colleague would: the one sentence, the
// evidence for it, the numbers per step, what to do now. The sentences are the
// verdict's own, word for word, so the terminal, the console and the pull request
// say the same thing.
func printResult(s screen, l lang, rep cliReport, next []followUp) {
	v := rep.Verdict
	t := v.Text[string(l)]
	paragraph := func(st style, text string) {
		for _, line := range wrap(text, s.width) {
			fmt.Fprintln(s.w, s.paint(st, line))
		}
	}
	paragraph(headlineStyle(v.Outcome), t.Headline)
	if t.Why != "" {
		fmt.Fprintln(s.w)
		paragraph(plain, t.Why)
	}
	if stepsDiffer(v) {
		fmt.Fprintln(s.w)
		printSteps(s, l, v)
	}
	for _, line := range limitsExceeded(l, rep) {
		fmt.Fprintln(s.w)
		paragraph(yellow, line)
	}
	printNotes(s, l, rep)
	if len(t.Next) > 0 {
		fmt.Fprintf(s.w, "\n%s\n", s.paint(bold, whatNow(l)))
		for i, item := range t.Next {
			mark := fmt.Sprintf("  %d. ", i+1)
			for _, line := range wrap(item, s.width-len(mark)) {
				fmt.Fprintln(s.w, mark+line)
				mark = strings.Repeat(" ", len(mark))
			}
		}
	}
	for _, f := range next {
		fmt.Fprintf(s.w, "\n%s\n  %s\n", s.paint(bold, f.what), f.command)
	}
}

func printNotes(s screen, l lang, rep cliReport) {
	for _, n := range rep.Notes {
		fmt.Fprintln(s.w)
		for _, line := range wrap(l.say("Note: ", "참고: ")+n[string(l)], s.width) {
			fmt.Fprintln(s.w, line)
		}
	}
}

// limitsExceeded tells which limits of the scenario the run went over. The verdict says
// nothing about them: it is about what the server can take, not about what somebody
// asks of it.
func limitsExceeded(l lang, rep cliReport) []string {
	var out []string
	for _, f := range rep.Findings {
		if f.Category == domain.FindingLimit {
			out = append(out, f.Text[string(l)]+".")
		}
	}
	return out
}

func whatNow(l lang) string { return l.say("What to do now", "이제 할 일") }

func headlineStyle(o verdict.Outcome) style {
	switch o {
	case verdict.OutcomeHeld:
		return bold + ";" + green
	case verdict.OutcomeBug, verdict.OutcomeThin, verdict.OutcomeStopped, verdict.OutcomeUnsure:
		return bold + ";" + yellow
	default:
		return bold + ";" + red
	}
}

func stepStyle(st verdict.Step) style {
	switch {
	case st.Stalled:
		return faint // it may have been this computer: no reason to be alarmed
	case st.State == verdict.StateOK:
		return green
	case st.State == verdict.StateFailing:
		return yellow
	case st.State == verdict.StateBroken, st.State == verdict.StateBlocked:
		return red
	default:
		return faint
	}
}

// stepsDiffer reports whether a table of the steps would tell anything. If the server is
// down or nobody was sent to it, every row says the same.
func stepsDiffer(v *verdict.Analysis) bool {
	return v.Outcome != verdict.OutcomeUnreachable && slices.ContainsFunc(v.Steps, func(s verdict.Step) bool {
		return s.Before.Calls+s.Crowd.Calls > 0
	})
}

// none stands for a number nobody measured.
const none = "-"

// stepTable is the table of steps, for the terminal and for the pull request alike.
// The failures are those of the crowd: added up with the lone visits they would
// describe neither.
func stepTable(l lang, v *verdict.Analysis) (head []string, rows [][]string) {
	compared := slices.ContainsFunc(v.Steps, func(s verdict.Step) bool { return s.Before.Calls > 0 })
	times := l.say("Alone -> crowd", "혼자 -> 여럿")
	if !compared {
		times = l.say("Usual time", "보통 시간")
	}
	for _, s := range v.Steps {
		rows = append(rows, stepCells(l, s, v.Text[string(l)].Steps[string(s.ID)], compared))
	}
	return []string{
		l.say("Step", "단계"), l.say("Failed", "실패"), times,
		l.say("Alone OK", "혼자 성공"), l.say("Result", "결과"),
	}, rows
}

func stepCells(l lang, s verdict.Step, phrase string, compared bool) []string {
	row := []string{s.Label, none, none, none, phrase}
	of := func(some, all int) string { return comma(some) + l.say(" of ", "/") + comma(all) }
	if s.Crowd.Calls > 0 {
		row[1] = of(s.Crowd.Failed, s.Crowd.Calls)
		// The usual time in the crowd is the one after the break: averaged over the
		// whole climb, a step that gave way at the end would look healthy.
		alone, crowd := none, none
		if s.Before.Calls > 0 {
			alone = millis(l, s.Before.P50)
		}
		if s.Worst.Calls > 0 {
			crowd = millis(l, s.Worst.P50)
		}
		row[2] = crowd
		if compared {
			row[2] = alone + " -> " + crowd
		}
	}
	if s.Alone.Calls > 0 {
		row[3] = of(s.Alone.Calls-s.Alone.Bad, s.Alone.Calls)
	}
	return row
}

// oneFailure describes a request of a step that went wrong, to look up in the server's
// own log. It is "" for a step with nothing to look up.
func oneFailure(l lang, s verdict.Step) string {
	if len(s.Failures) == 0 || s.Stalled {
		return ""
	}
	f := s.Failures[0]
	// The most common one that shows what the advice talks about: a slow answer, or an
	// error that stands in the server's log.
	if i := slices.IndexFunc(s.Failures, func(f verdict.Failure) bool { return f.Slow == (s.Symptom == verdict.SymptomSlow) }); i >= 0 {
		f = s.Failures[i]
	}
	request := s.Label
	if method, path, ok := strings.Cut(s.Label, " "); f.URL != "" {
		request = f.URL
		if ok && strings.HasPrefix(path, "/") {
			request = method + " " + f.URL // "GET /items/{id}" with the item that was asked for
		}
	}
	what := strconv.Itoa(f.Status)
	switch took := millis(l, f.LatencyMs); {
	case f.Slow:
		what = l.say(what+" after "+took, took+" 만에 "+what)
	case f.Class == obs.TimeoutClass:
		what = l.say("no answer in time", "제때 답이 없었어요")
	case f.Class == obs.TransportClass:
		what = l.say("the connection broke", "연결이 끊겼어요")
	case f.Class == obs.LoginClass:
		what = l.say("the login page", "로그인 화면")
	case f.Class == obs.IncompleteClass:
		what += l.say(", but without a value the next step needs", ", 하지만 다음 단계에 필요한 값이 없어요")
	}
	if f.Answer != "" {
		what += ` "` + f.Answer + `"`
	}
	return l.say("e.g. ", "예: ") + f.At.Local().Format("15:04:05") + " " + request + " -> " + what
}

func printSteps(s screen, l lang, v *verdict.Analysis) {
	styles, notes := make([]style, len(v.Steps)), make([]string, len(v.Steps))
	for i, st := range v.Steps {
		styles[i], notes[i] = stepStyle(st), oneFailure(l, st)
	}
	head, rows := stepTable(l, v)
	printTable(s, head, rows, styles, notes)
}

// minPhrase is the narrowest the last column of a table may get. If a long name
// would push it below that, the name gets a line of its own.
const minPhrase = 16

// printTable prints rows with numbers aligned to the right between a name and a
// phrase. The phrase takes what is left of the line and wraps within its column.
// Columns without a single value are left out. A row's note stands below it.
func printTable(s screen, head []string, rows [][]string, styles []style, notes []string) {
	last := len(head) - 1
	widths := make([]int, len(head))
	for c := 1; c < last; c++ {
		for _, row := range rows {
			if row[c] != none {
				widths[c] = max(widths[c], cells(row[c]), cells(head[c]))
			}
		}
	}
	const indent, gap = 2, 2
	numbers := 0
	for c := 1; c < last; c++ {
		if widths[c] > 0 {
			numbers += widths[c] + gap
		}
	}
	name := cells(head[0])
	for _, row := range rows {
		name = max(name, cells(row[0]))
	}
	name = min(name, max(s.width-indent-numbers-gap-minPhrase, minPhrase))
	phrase := max(s.width-indent-name-numbers-gap, minPhrase)

	put := func(row []string, st style) {
		line := strings.Repeat(" ", indent)
		if cells(row[0]) > name {
			fmt.Fprintln(s.w, line+row[0])
			line += strings.Repeat(" ", name)
		} else {
			line += padRight(row[0], name)
		}
		for c := 1; c < last; c++ {
			if widths[c] > 0 {
				line += strings.Repeat(" ", gap) + padLeft(row[c], widths[c])
			}
		}
		if row[last] == "" {
			fmt.Fprintln(s.w, strings.TrimRight(line, " "))
			return
		}
		for _, part := range wrap(row[last], phrase) {
			fmt.Fprintln(s.w, line+strings.Repeat(" ", gap)+s.paint(st, part))
			line = strings.Repeat(" ", indent+name+numbers)
		}
	}
	put(head, faint)
	for i, row := range rows {
		put(row, styles[i])
		for _, line := range wrap(notes[i], s.width-2*indent) {
			fmt.Fprintln(s.w, strings.Repeat(" ", 2*indent)+line)
		}
	}
}

// millis writes a duration the way people say it.
func millis(l lang, ms float64) string {
	switch {
	case ms >= 1000:
		return strings.TrimSuffix(strconv.FormatFloat(ms/1000, 'f', 1, 64), ".0") + l.say(" s", "초")
	case ms < 1:
		return "<1 ms"
	default:
		return strconv.Itoa(int(math.Round(ms))) + " ms"
	}
}

// rate writes a number of requests per second.
func rate(v float64) string {
	if v >= 10 {
		return comma(int(math.Round(v)))
	}
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
}

// plural writes a number of things in English: "1 step", "1,633 requests".
func plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return comma(n) + " " + one + "s"
}

func comma(n int) string {
	text := strconv.Itoa(n)
	for i := len(text) - 3; i > 0 && text[i-1] != '-'; i -= 3 {
		text = text[:i] + "," + text[i:]
	}
	return text
}

// printReport shows the bare numbers of a run without a verdict, because its workers
// only sent totals or it ended before it could tell.
func printReport(w io.Writer, l lang, r cliReport) {
	fmt.Fprintf(w, "%s: %s%s\n", r.Run.ID, r.Run.Status, workers(l, r))
	fmt.Fprintf(w, "  %s\n", l.say(
		fmt.Sprintf("%s, %s failed (%.1f%%)", plural(r.Stats.Total, "request"), comma(r.Stats.Errors), 100*r.Stats.ErrorRate),
		fmt.Sprintf("요청 %s건 가운데 %s건 실패(%.1f%%)", comma(r.Stats.Total), comma(r.Stats.Errors), 100*r.Stats.ErrorRate)))
	fmt.Fprintf(w, "  p50 %s, p95 %s, p99 %s, %s %s\n", millis(l, r.Stats.P50), millis(l, r.Stats.P95), millis(l, r.Stats.P99),
		l.say("longest", "가장 긴 응답"), millis(l, r.Stats.Max))
	if len(r.Stats.StatusCounts) > 0 {
		fmt.Fprintf(w, "  %s %s\n", l.say("answers:", "응답:"), formatStatusCounts(r.Stats.StatusCounts))
	}
	for _, n := range r.Notes {
		fmt.Fprintf(w, "\n%s%s\n", l.say("Note: ", "참고: "), n[string(l)])
	}
	for _, f := range r.Findings {
		fmt.Fprintf(w, "\n%s.\n", f.Text[string(l)])
	}
}

func workers(l lang, r cliReport) string {
	if r.Workers == 0 {
		return ""
	}
	return l.say(" with "+plural(r.Workers, "worker"), fmt.Sprintf(", 워커 %d대", r.Workers))
}
