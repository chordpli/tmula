package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/gate"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// A run that a gate stops ends with a code of its own, see exitCode: a pipeline can tell
// "something is broken" from "this change broke something".
var (
	errFindings    = errors.New("there is a problem")
	errNewFindings = errors.New("there is a new problem")
)

// gates are what a run has to pass in a pipeline, besides ending with an answer.
type gates struct {
	any    bool // no problem at all may be left, new or not
	known  []gate.KnownIssue
	before *cliReport // the run to compare with
	label  string     // and its name
}

// loadGates reads the files the gates need, nil if there are no gates. An earlier run
// that an engine keeps is fetched later, see fetch.
func loadGates(o *runOptions, l lang) (*gates, error) {
	if !o.gated() {
		return nil, nil
	}
	g := &gates{any: o.failOnFindings}
	if o.knownIssues != "" {
		data, err := os.ReadFile(o.knownIssues)
		if err != nil {
			return nil, fmt.Errorf("read the known issues: %w", err)
		}
		if g.known, err = gate.ParseKnownIssues(data); err != nil {
			return nil, fmt.Errorf("%s: %w", o.knownIssues, err)
		}
	}
	if o.baselineFile != "" {
		data, err := os.ReadFile(o.baselineFile)
		if err != nil {
			return nil, fmt.Errorf("read the earlier report: %w", err)
		}
		g.before, g.label = &cliReport{}, o.baselineFile
		if err := json.Unmarshal(data, g.before); err != nil {
			return nil, fmt.Errorf("read the earlier report %s: %w", o.baselineFile, err)
		}
		switch b := g.before; {
		case b.Run.ID != "":
			g.label = b.Run.ID
		case b.Verdict == nil && b.Findings == nil:
			return nil, l.fail(
				o.baselineFile+" is not a report. Save one with: tmula run ... --json > "+o.baselineFile,
				o.baselineFile+" 파일은 보고서가 아니에요. 이렇게 저장하세요: tmula run ... --json > "+o.baselineFile)
		}
	}
	return g, nil
}

// fetch gets the run to compare with from the engine that kept it.
func (g *gates) fetch(ctx context.Context, eng *engine, id string, l lang) error {
	g.before, g.label = &cliReport{}, id
	err := getJSON(ctx, eng.base+"/api/runs/"+id+"/report", g.before)
	switch {
	case err != nil && strings.Contains(err.Error(), "404") && eng.srv != nil:
		return l.fail(
			fmt.Sprintf("there is no result %q on this machine. The console lists those there are: tmula", id),
			fmt.Sprintf("이 컴퓨터에 %q 결과가 없어요. 남아 있는 결과는 콘솔에서 볼 수 있어요: tmula", id))
	case err != nil:
		return fmt.Errorf("get the earlier run %q: %w", id, err)
	}
	return nil
}

// usable refuses to compare with a run that didn't get to the end: whatever it did not
// come to would look new.
func (g *gates) usable(probe bool, l lang) error {
	if g == nil || g.before == nil || conclusive(*g.before, probe) {
		return nil
	}
	en, ko := "it did not get to its end", "끝까지 가지 못했어요"
	if v := g.before.Verdict; v != nil {
		en, ko = v.Text[string(english)].Headline, v.Text[string(korean)].Headline
	}
	return l.fail(
		fmt.Sprintf("nothing can be compared with %s: %s", g.label, en),
		fmt.Sprintf("%s 결과와는 비교할 수 없어요: %s", g.label, ko))
}

// conclusive reports whether a run found out what it was made for. One that was cut
// short or met nobody finds little for no good reason, and one that can't tell the
// target's trouble from this computer's finds too much. A handful of requests is all
// that some scenarios ask for, but not enough for a probe.
func conclusive(rep cliReport, probe bool) bool {
	if s := rep.Run.Status; s != "completed" && s != "" {
		return false
	}
	if rep.Verdict == nil {
		return true
	}
	switch rep.Verdict.Outcome {
	case verdict.OutcomeBlocked, verdict.OutcomeUnreachable, verdict.OutcomeStopped, verdict.OutcomeUnsure:
		return false
	case verdict.OutcomeThin:
		return !probe
	}
	return true
}

// checked is what the gates make of a run.
type checked struct {
	gate.Result
	label string
	// stopping are the problems a gate stops the run for, and code says which gate. Both
	// are nil when it may pass.
	stopping []domain.Finding
	code     error
}

// check returns nil if there are no gates, and for a run without an answer: that one
// fails anyway, and what it found or didn't find says little.
func (g *gates) check(rep cliReport, probe bool, now time.Time) *checked {
	if g == nil || !conclusive(rep, probe) {
		return nil
	}
	var before *gate.Run
	if g.before != nil {
		before = &gate.Run{Findings: g.before.Findings, Verdict: g.before.Verdict}
	}
	c := &checked{Result: gate.Check(gate.Run{Findings: rep.Findings, Verdict: rep.Verdict}, before, g.known, now), label: g.label}
	switch {
	case g.any && len(c.Open) > 0:
		c.stopping, c.code = c.Open, errFindings
	case c.Compared != nil && !c.Compared.Clear():
		c.stopping, c.code = c.Compared.New, errNewFindings
		for _, w := range c.Compared.Worse {
			c.stopping = append(c.stopping, w.Now)
		}
	}
	return c
}

// namedInError is how many problems the last line names.
const namedInError = 3

// err is how the command ends. In the log of a pipeline this is the last line, so it
// says what the gate stopped the run for.
func (c *checked) err(l lang) error {
	if c == nil || c.code == nil {
		return nil
	}
	var names []string
	for _, f := range c.stopping[:min(len(c.stopping), namedInError)] {
		names = append(names, f.Text[string(l)])
	}
	text := strings.Join(names, "; ")
	if more := len(c.stopping) - namedInError; more > 0 {
		text += l.say(fmt.Sprintf("; and %d more", more), fmt.Sprintf(" 외 %d개", more))
	}
	if errors.Is(c.code, errNewFindings) {
		return codedError{c.code, l.say("exit code 3, new or worse than in "+c.label+": ", "종료 코드 3, "+c.label+"보다 새롭거나 나빠진 문제: ") + text}
	}
	return codedError{c.code, l.say("exit code 2: ", "종료 코드 2: ") + text}
}

// gateRow is one problem, what became of it, and a remark.
type gateRow struct {
	style              style
	status, text, note string
}

func (c *checked) rows(l lang) []gateRow {
	var out []gateRow
	add := func(st style, en, ko string, f domain.Finding, note string) {
		out = append(out, gateRow{st, l.say(en, ko), f.Text[string(l)], note})
	}
	if cmp := c.Compared; cmp != nil {
		for _, f := range cmp.New {
			add(red, "new", "새로 생김", f, "")
		}
		for _, w := range cmp.Worse {
			add(red, "worse", "더 나빠짐", w.Now, itWas(l, w))
		}
		for _, f := range cmp.Same {
			add(yellow, "still there", "그대로", f, "")
		}
		for _, u := range cmp.Beyond {
			add(yellow, "unknown before", "전에는 몰랐음", u.Finding, whyUnknown(l, u, l.say("the earlier run", "예전 실행")))
		}
		for _, u := range cmp.Untested {
			add(faint, "unknown now", "이번에는 모름", u.Finding, whyUnknown(l, u, l.say("this run", "이번 실행")))
		}
		for _, f := range cmp.Gone {
			add(green, "gone", "사라짐", f, "")
		}
	}
	for _, a := range c.Accepted {
		add(faint, "known issue", "알고 있는 문제", a.Finding, l.say("until ", "")+a.Issue.Expires+l.say(": ", "까지: ")+a.Issue.Reason)
	}
	return out
}

// whyUnknown says why one of the two runs can't tell about a problem of the other.
func whyUnknown(l lang, u gate.Unknown, run string) string {
	if u.UpTo > 0 {
		return l.say(run+" only went up to "+rate(u.UpTo)+" requests/s", run+"은 초당 "+rate(u.UpTo)+"건까지만 갔어요")
	}
	at, atKo := "", ""
	if u.Category == domain.FindingBreaks {
		at, atKo = " at this load", " 이 부하일 때"
	}
	switch bad, calls := comma(u.Other.Bad), comma(u.Other.Calls); {
	case u.Other.Calls == 0:
		return l.say("nobody got to this step in "+run+at, run+"에서는"+atKo+" 이 단계까지 간 방문이 없었어요")
	case u.Other.Bad == 0:
		return l.say(run+" tried it only "+calls+" times"+at, run+"에서는"+atKo+" "+calls+"번만 시도했어요")
	default:
		return l.say("in "+run+" it went wrong "+bad+" of "+calls+" times"+at+", too close to tell",
			run+"에서도"+atKo+" "+calls+"번 중 "+bad+"번 잘못돼서 달라졌는지 알 수 없어요")
	}
}

// itWas gives the earlier numbers of a problem that has grown.
func itWas(l lang, c gate.Change) string {
	if c.Before.RPS > 0 {
		return l.say("it was "+rate(c.Before.RPS)+" requests/s", "전에는 초당 "+rate(c.Before.RPS)+"건쯤이었어요")
	}
	of := func(f domain.Finding) string { return comma(f.Count) + l.say(" of ", "/") + comma(f.Calls) }
	return l.say(of(c.Now)+", it was "+of(c.Before), of(c.Now)+", 전에는 "+of(c.Before))
}

func (c *checked) title(l lang) string {
	if c.Compared != nil {
		return l.say("Compared with "+c.label, c.label+" 결과와 비교")
	}
	return l.say("Known issues", "알고 있는 문제")
}

func noProblems(l lang) string {
	return l.say("No problems in either run.", "두 번 모두 문제가 없었어요.")
}

// passFor is how long a known issue passes unless somebody writes another day.
const passFor = 14 * 24 * time.Hour

func (c *checked) howToPass(l lang) string {
	return l.say("To let this pass for now, put it into the file for --known-issues", "당장은 넘어가려면 --known-issues로 주는 파일에 이렇게 적으세요")
}

// plainYAML matches names that mean the same with and without quotes.
var plainYAML = regexp.MustCompile(`^[A-Za-z_][\w./-]*$`)

// entries are the known issues that would let the run pass, ready to be pasted. One is enough for
// all problems of a kind in one place.
func (c *checked) entries(l lang, now time.Time) []string {
	var out []string
	for i, f := range c.stopping {
		if slices.ContainsFunc(c.stopping[:i], func(g domain.Finding) bool { return g.Category == f.Category && g.Where == f.Where }) {
			continue
		}
		where := f.Where
		if !plainYAML.MatchString(where) {
			where = fmt.Sprintf("%q", where)
		}
		out = append(out,
			"- category: "+string(f.Category),
			"  where: "+where,
			"  reason: "+l.say("why it can wait", "나중에 고쳐도 되는 이유"),
			"  expires: "+now.UTC().Add(passFor).Format(time.DateOnly))
	}
	return out
}

// print shows what became of the problems of the earlier run, and those that pass only
// because somebody said so: a problem must not go unseen because it is known.
func (c *checked) print(s screen, l lang, now time.Time) {
	if c == nil {
		return
	}
	rows := c.rows(l)
	if c.Compared != nil || len(rows) > 0 {
		fmt.Fprintf(s.w, "\n%s\n", s.paint(bold, c.title(l)))
		if len(rows) == 0 {
			fmt.Fprintln(s.w, "  "+noProblems(l))
		}
	}
	width := 0
	for _, r := range rows {
		width = max(width, cells(r.status))
	}
	for _, r := range rows {
		text := r.text
		if r.note != "" {
			text += " (" + r.note + ")"
		}
		mark := s.paint(r.style, padRight(r.status, width))
		for _, line := range wrap(text, s.width-width-4) {
			fmt.Fprintln(s.w, "  "+mark+"  "+line)
			mark = strings.Repeat(" ", width)
		}
	}
	if c.code != nil {
		fmt.Fprintf(s.w, "\n%s\n", s.paint(bold, c.howToPass(l)))
		for _, line := range c.entries(l, now) {
			fmt.Fprintln(s.w, "  "+line)
		}
	}
}

// expiredNote tells that a known issue doesn't count any more. The problem behind it
// stops the run again, which would be a riddle otherwise.
func expiredNote(l lang, k gate.KnownIssue) string {
	return l.say(
		fmt.Sprintf("the known issue %s/%s ended on %s and lets nothing pass any more (%s)", k.Category, k.Where, k.Expires, k.Reason),
		fmt.Sprintf("알고 있는 문제 %s/%s의 기한이 %s에 끝나서 더는 넘어가지 않아요(%s)", k.Category, k.Where, k.Expires, k.Reason))
}

// markdown is the same for a pull request.
func (c *checked) markdown(l lang, now time.Time) string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	rows := c.rows(l)
	if c.Compared != nil || len(rows)+len(c.Expired) > 0 {
		fmt.Fprintf(&b, "### %s\n\n", mdEscape(c.title(l)))
	}
	for _, k := range c.Expired {
		fmt.Fprintf(&b, "> %s\n\n", mdEscape(expiredNote(l, k)))
	}
	switch {
	case len(rows) > 0:
		fmt.Fprintf(&b, "| | %s | |\n|:--|:--|:--|\n", l.say("Problem", "문제"))
		for _, r := range rows {
			fmt.Fprintf(&b, "| %s | %s | %s |\n", r.status, mdEscape(r.text), mdEscape(r.note))
		}
		b.WriteString("\n")
	case c.Compared != nil:
		fmt.Fprintf(&b, "%s\n\n", noProblems(l))
	}
	if c.code != nil {
		fmt.Fprintf(&b, "<details><summary>%s</summary>\n\n```yaml\n%s\n```\n\n</details>\n\n", c.howToPass(l), strings.Join(c.entries(l, now), "\n"))
	}
	return b.String()
}
