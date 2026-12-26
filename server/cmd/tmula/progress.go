package main

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/importer"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// The phases as the engine names them; see api.Live.
const (
	phaseAlone   = string(verdict.Alone)
	phaseCrowd   = string(verdict.Crowd)
	phaseHold    = "hold"
	phaseRecover = "recover"
	phaseReplay  = string(verdict.Replay)
	phaseCleanup = "cleanup"
	phaseDone    = "done"
)

// plainEvery is how often a log file hears that the run is still going.
const plainEvery = 5 * time.Second

// stepCount is how many steps a journey has: nodes that send something.
func stepCount(spec api.RunSpec) int {
	steps := 0
	for _, n := range spec.Graph.Nodes {
		if n.APITemplateID != "" {
			steps++
		}
	}
	return steps
}

// whatWasRead says what the journey was made from, and what to know about it.
func whatWasRead(s screen, l lang, src source, steps int) {
	paragraph := func(text string) {
		for _, line := range wrap(text, s.width) {
			fmt.Fprintln(s.w, line)
		}
	}
	switch st := src.log; {
	case st != nil:
		text := l.say(
			fmt.Sprintf("Read %s: %s of %s, %s.", src.file, plural(st.Requests, "request"), plural(st.Sessions, "visit"), plural(steps, "different step")),
			fmt.Sprintf("%s 파일을 읽었어요. 방문 %s번에 요청 %s건, 서로 다른 단계 %d개예요.", src.file, comma(st.Sessions), comma(st.Requests), steps))
		if st.BusiestRPS >= 0.05 { // below that it would read 0
			text += " " + l.say(
				fmt.Sprintf("Busiest minute: %s requests/s.", rate(st.BusiestRPS)),
				fmt.Sprintf("가장 붐빈 1분에는 초당 %s건이었어요.", rate(st.BusiestRPS)))
		}
		paragraph(text)
		for _, note := range logNotes(st, l) {
			paragraph(note)
		}
	case src.file != "":
		paragraph(l.say(
			fmt.Sprintf("Read %s: %s.", src.file, plural(steps, "step")),
			fmt.Sprintf("%s 파일을 읽었어요. 단계 %d개예요.", src.file, steps)))
	}
	for _, note := range src.notes {
		paragraph(note)
	}
}

// introduce says what was read and what is about to happen, before the first request.
func introduce(s screen, l lang, src source, ready api.RunSpec) {
	whatWasRead(s, l, src, stepCount(ready))
	paragraph := func(text string) {
		for _, line := range wrap(text, s.width) {
			fmt.Fprintln(s.w, line)
		}
	}
	p, target := ready.Probe, domain.WithoutLogin(ready.TargetEnv.BaseURL)
	defer fmt.Fprintln(s.w)
	if p == nil {
		paragraph(l.say(
			fmt.Sprintf("Sending %s to %s.", howMany(ready, l), target),
			fmt.Sprintf("%s 서버에 %s 보내요.", target, howMany(ready, l))))
		return
	}
	peak := peakRate(ready)
	load := l.say(
		fmt.Sprintf("Testing %s with up to %s requests/s", target, rate(peak)),
		fmt.Sprintf("%s 서버에 초당 %s건까지 보내 봐요", target, rate(peak)))
	if p.BusiestRPS > 0 {
		load += l.say(
			fmt.Sprintf(", %s× your busiest minute", rate(peak/p.BusiestRPS)),
			fmt.Sprintf("(가장 붐빈 1분의 %s배)", rate(peak/p.BusiestRPS)))
	}
	paragraph(load + l.say(
		". This takes "+howLong(ready, l)+"; Ctrl-C stops it and shows what was found so far.",
		". "+howLong(ready, l)+" 걸리고, Ctrl-C를 누르면 멈추고 그때까지 찾은 것을 보여 줘요."))
}

// howLong says how long a probe takes. The lone visits before and after the climb
// need a quarter of a minute, as a rule.
func howLong(ready api.RunSpec, l lang) string {
	seconds := ready.Workload.DurationSeconds + 15
	switch minutes := int(math.Round(float64(seconds) / 60)); {
	case seconds < 45:
		return l.say("less than a minute", "1분도 안")
	case minutes == 1:
		return l.say("about a minute", "1분쯤")
	default:
		return l.say(fmt.Sprintf("about %d minutes", minutes), fmt.Sprintf("%d분쯤", minutes))
	}
}

// logNotes says what of a log is not in the journey, and when the journey is not to be
// trusted all the way.
func logNotes(st *importer.AccessLogStats, l lang) []string {
	var out []string
	var left []string
	which := "" // it is told, because a name may mislead: people apply for a leave, too
	if names := st.Deleting; len(names) > 0 {
		which = l.say(" (", "(") + strings.Join(names[:min(len(names), 3)], ", ")
		if more := len(names) - 3; more > 0 {
			which += l.say(fmt.Sprintf(" and %d more", more), fmt.Sprintf(" 외 %d곳", more))
		}
		which += ")"
	}
	for _, k := range []struct {
		n             int
		one, what, ko string // one is made plural with an s
	}{
		{st.Assets, "image or script file", "", "이미지와 스크립트 %s건"},
		{st.Bots, "bot request", "", "봇 요청 %s건"},
		{st.Checks, "health check", "", "상태 확인 %s건"},
		{st.NeverWorked, "dead link", "", "한 번도 열리지 않은 주소 %s건"},
		{st.Deletes, "request", " to delete something" + which, "삭제 요청 %s건" + which},
		{st.Unreadable, "unreadable line", "", "읽을 수 없는 줄 %s개"},
		{st.Skipped - st.Assets - st.Bots - st.Checks - st.NeverWorked - st.Deletes - st.OtherSites - st.Unreadable, "technical request", "", "기술적인 요청 %s건"},
		{st.OtherSites, "request", " to other sites", "다른 사이트로 간 요청 %s건"},
	} {
		if k.n > 0 {
			left = append(left, l.say(plural(k.n, k.one)+k.what, strings.Replace(k.ko, "%s", comma(k.n), 1)))
		}
	}
	if len(left) > 0 {
		out = append(out, l.say("Left out: ", "뺀 것: ")+strings.Join(left, ", ")+".")
	}
	if len(st.SkippedSamples) > 0 {
		first := st.SkippedSamples[0]
		out = append(out, l.say(
			fmt.Sprintf("Line %d is the first that can't be read: %s.", first.Line, first.Reason[domain.English]),
			fmt.Sprintf("처음으로 읽지 못한 줄은 %d번째 줄이에요. %s.", first.Line, first.Reason[domain.Korean])))
	}
	if n := st.DroppedEndpoints; n > 0 {
		out = append(out, l.say(
			fmt.Sprintf("Also left out: %s that hardly anybody used.", plural(n, "step")),
			fmt.Sprintf("거의 쓰이지 않은 단계 %d개도 뺐어요.", n)))
	}
	if len(st.Failing) > 0 {
		var known []string
		for _, f := range st.Failing[:min(len(st.Failing), 3)] {
			known = append(known, l.say(
				fmt.Sprintf("%s %s (%d in %s of %s)", f.Method, f.Path, f.Status, comma(f.Failed), comma(f.Total)),
				fmt.Sprintf("%s %s(%s건 중 %s건이 %d)", f.Method, f.Path, comma(f.Total), comma(f.Failed), f.Status)))
		}
		out = append(out, l.say("Failed already while the log was written: ", "로그를 남길 때 이미 실패하던 것: ")+strings.Join(known, ", ")+".")
	}
	if st.BotsKept {
		out = append(out, l.say(
			"Nearly everything in this log was sent by scripts or crawlers, so this is their journey, not that of people.",
			"이 로그는 거의 다 스크립트나 크롤러가 보낸 요청이에요. 그래서 사람이 아니라 그것들의 여정이에요."))
	}
	if st.OneClient {
		out = append(out, l.say(
			"The visitors in this log can't be told apart, probably because a proxy hides their addresses. How often each step is called is right, the order of the steps is a guess. Logging X-Forwarded-For fixes that.",
			"이 로그에서는 방문자를 구별할 수 없어요. 아마 프록시가 주소를 가렸을 거예요. 단계마다 얼마나 자주 부르는지는 맞지만 순서는 짐작이에요. X-Forwarded-For를 로그에 남기면 해결돼요."))
	}
	if st.Truncated {
		out = append(out, l.say(
			"The log is so long that its end was not read.",
			"로그가 아주 길어서 끝부분은 읽지 않았어요."))
	}
	return out
}

// progress keeps the user company during a run: one line per phase, the current one
// overwritten in place on a terminal, a plain line now and then anywhere else.
type progress struct {
	s     screen
	l     lang
	label func(domain.ID) string
	probe bool // the run has phases; without them everything is "crowd"
	now   func() time.Time

	last api.Live
	top  verdict.Load // the most the crowd has reached
	open bool         // the line on the screen is still being written
	said time.Time    // when the last line was written

	stopped bool
}

func newProgress(s screen, l lang, spec api.RunSpec) *progress {
	return &progress{s: s, l: l, label: spec.StepLabel, probe: spec.Probe != nil, now: time.Now}
}

// show takes the next look at the run.
func (p *progress) show(v api.Live) {
	if p.stopped && v.Phase != phaseCleanup {
		return // only the deleting still goes on, whoever is in a hurry
	}
	if v.Phase != p.last.Phase {
		if v.Phase == phaseDone {
			p.last.Steps = v.Steps // with the requests that came after the last look
		}
		p.finish()
		p.top = verdict.Load{}
	}
	p.last = v
	if v.Load.RPS > p.top.RPS {
		p.top = v.Load
	}
	text := p.text(false)
	switch {
	case text == "":
	case p.s.live:
		// One column stays free: a full line would wrap, and the next one could not
		// overwrite it.
		p.overwrite(clip(text, p.s.width-1))
		p.open, p.said = true, p.now()
	case p.now().Sub(p.said) >= plainEvery:
		fmt.Fprintln(p.s.w, text)
		p.said = p.now()
	}
}

// close ends the progress and keeps it apart from the result.
func (p *progress) close() {
	p.finish()
	if !p.said.IsZero() {
		fmt.Fprintln(p.s.w)
	}
}

// finish leaves the line of the current phase behind with what came of it.
func (p *progress) finish() {
	if !p.open {
		return
	}
	p.open = false
	if (p.last.Phase == phaseRecover || p.last.Phase == phaseCleanup) && p.last.Elapsed < 1 {
		p.overwrite("") // nobody had to wait
		return
	}
	p.overwrite(p.text(true))
	fmt.Fprintln(p.s.w)
}

func (p *progress) overwrite(text string) { fmt.Fprint(p.s.w, "\r"+text+"\x1b[K") }

// stopping says that the run is being called off, and why.
func (p *progress) stopping(why string) {
	if p.stopped {
		return
	}
	p.stopped = true
	p.finish()
	fmt.Fprintln(p.s.w, why)
}

// text describes the current phase, while it goes on or once it is over.
func (p *progress) text(over bool) string {
	l, v := p.l, p.last
	calls, failed := 0, 0
	for _, st := range v.Steps {
		calls += st.Calls
		failed += st.Failed
	}
	sent := l.say(
		fmt.Sprintf("%s, %s failed", plural(calls, "request"), comma(failed)),
		fmt.Sprintf("요청 %s건, 실패 %s건", comma(calls), comma(failed)))
	counted := ""
	if calls > 0 {
		counted = ": " + sent
	}
	seconds := int(v.Elapsed)

	switch v.Phase {
	case phaseAlone:
		return "  1/3  " + l.say("One visitor at a time", "한 명씩") + counted
	case phaseCrowd, phaseHold:
		if !over && v.Planned > 0 && v.Elapsed > v.Planned {
			return "       " + l.say("Waiting for the last visits to end", "마지막 방문이 끝나기를 기다려요")
		}
		return p.crowd(over, sent)
	case phaseRecover:
		return "       " + l.say(
			fmt.Sprintf("Waiting for the server to recover: %d s", seconds),
			fmt.Sprintf("서버가 회복하기를 기다려요: %d초", seconds))
	case phaseReplay:
		head := "  3/3  " + l.say("The failed visits again, alone", "실패한 방문을 다시 한 명씩")
		if over || v.Asking == "" {
			return head + counted
		}
		return head + l.say(
			fmt.Sprintf(": %s, try %d", p.label(v.Asking), v.Tries+1),
			fmt.Sprintf(": %s, %d번째", p.label(v.Asking), v.Tries+1))
	case phaseCleanup:
		return "       " + l.say(
			fmt.Sprintf("Deleting the test accounts: %s of %s", comma(v.Deleted), comma(v.Accounts)),
			fmt.Sprintf("시험용 계정을 지우고 있어요: %s개 중 %s개", comma(v.Accounts), comma(v.Deleted)))
	default:
		return ""
	}
}

func (p *progress) crowd(over bool, sent string) string {
	l, v := p.l, p.last
	head := "  2/3  " + l.say("Growing crowd: ", "사람 늘리기: ")
	switch {
	case v.Phase == phaseHold:
		head = "       " + l.say("Holding the peak: ", "가장 센 부하를 유지하는 중: ")
	case !p.probe:
		head = "  " + l.say("Sending: ", "보내는 중: ")
	}
	if !over && v.Elapsed < 1 {
		return strings.TrimSuffix(head, ": ") // too early to measure a rate
	}
	var parts []string
	load := v.Load
	if over {
		load = p.top
	}
	if over && v.Phase != phaseHold {
		parts = append(parts, l.say("up to "+rate(load.RPS)+" requests/s", "최고 초당 "+rate(load.RPS)+"건"))
	} else {
		parts = append(parts, l.say(rate(load.RPS)+" requests/s", "초당 "+rate(load.RPS)+"건"))
	}
	if load.Multiple > 0 && v.Broke == nil {
		parts = append(parts, l.say(rate(load.Multiple)+"× your busiest minute", "가장 붐빈 1분의 "+rate(load.Multiple)+"배"))
	}
	if v.Broke != nil {
		// Without a number: where exactly it broke only shows once all is over, and two
		// different answers on one screen would be one too many.
		name := p.label(v.Broke.Step)
		if over {
			parts = append(parts, l.say(name+" could not keep up", name+" 단계가 못 버텼어요"))
		} else {
			parts = append(parts, l.say(name+" can't keep up", name+" 단계가 못 버텨요"))
		}
	}
	// The least important comes last: a narrow terminal cuts it off.
	switch planned := int(v.Planned); {
	case over:
	case planned > 0:
		parts = append(parts, l.say(
			fmt.Sprintf("%d of %d s", min(int(v.Elapsed), planned), planned),
			fmt.Sprintf("%d/%d초", min(int(v.Elapsed), planned), planned)))
	default:
		parts = append(parts, sent)
	}
	return head + strings.Join(parts, ", ")
}
