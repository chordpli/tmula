package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/demo"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/importer"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// story is what the engine tells during a run of the sample log, twice a second.
func story(p *progress, clock *time.Time) {
	steps := func(calls, failed int) api.Live {
		return api.Live{Steps: map[domain.ID]api.LiveStep{"post_checkout": {Calls: calls, Failed: failed}}}
	}
	tell := func(v api.Live) {
		p.show(v)
		*clock = clock.Add(500 * time.Millisecond)
	}
	tell(api.Live{Phase: phaseAlone})
	for i := 1; i <= 8; i++ {
		v := steps(4*i, 0)
		v.Phase, v.Elapsed, v.Planned = phaseAlone, float64(i)/2, 10
		tell(v)
	}
	tell(api.Live{Phase: phaseCrowd, Planned: 40})
	for i := 1; i <= 80; i++ {
		v := steps(10*i, i/10)
		v.Phase, v.Elapsed, v.Planned = phaseCrowd, float64(i)/2, 40
		v.Load = verdict.Load{RPS: float64(i), Multiple: float64(i) / 7.3}
		if i > 50 {
			v.Broke = &api.LiveBreak{Step: "post_checkout", At: verdict.Load{RPS: 42}}
		}
		tell(v)
	}
	v := steps(800, 8)
	v.Phase, v.Elapsed = phaseRecover, 0.5
	tell(v)
	for i := 0; i < 10; i++ {
		v := steps(20+i, 0)
		v.Phase, v.Elapsed, v.Planned, v.Asking, v.Tries = phaseReplay, float64(i)/2, 30, "post_checkout", i
		tell(v)
	}
	v = steps(33, 1)
	v.Phase = phaseDone
	tell(v)
	p.finish()
}

func TestProgressOnATerminal(t *testing.T) {
	var out bytes.Buffer
	clock := time.Unix(0, 0)
	p := newProgress(screen{w: &out, width: 80, live: true}, english, demoRun(t, "http://127.0.0.1:1"))
	p.now = func() time.Time { return clock }
	story(p, &clock)

	raw := out.String()
	if !strings.Contains(raw, "Growing crowd: 24 requests/s, 3.3× your busiest minute, 12 of 40 s\x1b[K") {
		t.Errorf("the climb does not show how far it is:\n%q", raw[:min(len(raw), 2000)])
	}
	if !strings.Contains(raw, "60 requests/s, POST /checkout can't keep up, 30 of 40 s\x1b[K") {
		t.Error("the moment something breaks is not shown while it happens")
	}
	if strings.Contains(raw, " 0 requests") {
		t.Error("before the first answer there is nothing to count")
	}
	// Only \r and "erase to the end of the line" move the cursor, so what stays on the
	// screen is the last thing written on every line.
	var left []string
	for _, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		last := line[strings.LastIndex(line, "\r")+1:]
		left = append(left, strings.TrimSuffix(last, "\x1b[K"))
	}
	want := []string{
		"  1/3  One visitor at a time: 32 requests, 0 failed",
		"  2/3  Growing crowd: up to 80 requests/s, POST /checkout could not keep up",
		"  3/3  The failed visits again, alone: 33 requests, 1 failed",
	}
	if strings.Join(left, "\n") != strings.Join(want, "\n") {
		t.Errorf("left on the screen:\n%s\nwant one line per phase:\n%s", strings.Join(left, "\n"), strings.Join(want, "\n"))
	}
	for _, line := range strings.FieldsFunc(raw, func(r rune) bool { return r == '\r' || r == '\n' }) {
		if n := cells(strings.TrimSuffix(line, "\x1b[K")); n > 79 {
			t.Errorf("%d columns on a terminal of 80: a full line wraps and cannot be overwritten: %q", n, line)
		}
	}
}

// TestProgressHolding: nothing broke on the way up, so the engine keeps the load where
// it is. That takes its own line, and the most the crowd reached is said once.
func TestProgressHolding(t *testing.T) {
	for l, want := range map[lang][4]string{
		english: {"Holding the peak: 80 requests/s, 11× your busiest minute, 5 of 20 s", "Growing crowd: up to 79 requests/s, 11× your busiest minute", "Holding the peak: 80 requests/s, 11× your busiest minute", "Waiting for the last visits to end"},
		korean:  {"가장 센 부하를 유지하는 중: 초당 80건, 가장 붐빈 1분의 11배, 5/20초", "사람 늘리기: 최고 초당 79건, 가장 붐빈 1분의 11배", "가장 센 부하를 유지하는 중: 초당 80건, 가장 붐빈 1분의 11배", "마지막 방문이 끝나기를 기다려요"},
	} {
		var out bytes.Buffer
		p := newProgress(screen{w: &out, width: 100, live: true}, l, demoRun(t, "http://127.0.0.1:1"))
		p.show(api.Live{Phase: phaseCrowd, Elapsed: 40, Planned: 40, Load: verdict.Load{RPS: 79, Multiple: 10.8}})
		p.show(api.Live{Phase: phaseHold, Elapsed: 0.2, Planned: 20, Load: verdict.Load{RPS: 80, Multiple: 10.9}})
		p.show(api.Live{Phase: phaseHold, Elapsed: 5, Planned: 20, Load: verdict.Load{RPS: 80, Multiple: 10.9}})
		p.show(api.Live{Phase: phaseHold, Elapsed: 23, Planned: 20, Load: verdict.Load{RPS: 2, Multiple: 0.3}})
		p.show(api.Live{Phase: phaseRecover})
		lines := strings.Split(out.String(), "\n")
		if len(lines) != 3 {
			t.Fatalf("%s: %d lines, want one for the climb and one for the peak:\n%q", l, len(lines)-1, out.String())
		}
		if !strings.Contains(lines[1], want[0]+"\x1b[K") {
			t.Errorf("%s: %q is missing while it holds: %q", l, want[0], lines[1])
		}
		if !strings.Contains(lines[1], want[3]) {
			t.Errorf("%s: no word that nothing more is sent: %q", l, lines[1])
		}
		for i, line := range lines[:2] {
			if last := line[strings.LastIndex(line, "\r")+1:]; !strings.HasSuffix(last, want[i+1]+"\x1b[K") {
				t.Errorf("%s: line %d ends as %q, want %q", l, i+1, last, want[i+1])
			}
		}
	}
}

// TestProgressTidyingUp: deleting a thousand accounts takes a while, and nobody should
// think that the program hangs. If it is over in a moment there is nothing to tell.
func TestProgressTidyingUp(t *testing.T) {
	for l, want := range map[lang]string{
		english: "Deleting the test accounts: 1,230 of 2,000",
		korean:  "시험용 계정을 지우고 있어요: 2,000개 중 1,230개",
	} {
		for _, long := range []bool{true, false} {
			var out bytes.Buffer
			p := newProgress(screen{w: &out, width: 100, live: true}, l, demoRun(t, "http://127.0.0.1:1"))
			p.show(api.Live{Phase: phaseCleanup, Elapsed: 0.2, Accounts: 2000})
			if long {
				p.show(api.Live{Phase: phaseCleanup, Elapsed: 12.4, Accounts: 2000, Deleted: 1230})
			}
			p.show(api.Live{Phase: phaseDone})
			if last := out.String()[strings.LastIndex(out.String(), "\r")+1:]; strings.Contains(last, want) != long {
				t.Errorf("%s: %q is left on the screen after a long wait (%v)", l, last, long)
			}
		}
	}
}

// TestProgressOnANarrowTerminal: while a line changes it has to fit, but the last word
// on a phase is there in full.
func TestProgressOnANarrowTerminal(t *testing.T) {
	var out bytes.Buffer
	clock := time.Unix(0, 0)
	p := newProgress(screen{w: &out, width: 50, live: true}, english, demoRun(t, "http://127.0.0.1:1"))
	p.now = func() time.Time { return clock }
	story(p, &clock)
	for _, line := range strings.Split(out.String(), "\r") {
		text, _, _ := strings.Cut(line, "\x1b[K")
		if last := strings.Contains(line, "\n"); !last && cells(text) > 49 {
			t.Errorf("%d columns on a terminal of 50: %q", cells(text), text)
		}
	}
	if want := "up to 80 requests/s, POST /checkout could not keep up\x1b[K\n"; !strings.Contains(out.String(), want) {
		t.Errorf("the end of the climb was cut off:\n%q", out.String())
	}
}

// TestProgressInALogFile: no escape codes, and a line every five seconds at most.
func TestProgressInALogFile(t *testing.T) {
	var out bytes.Buffer
	clock := time.Unix(0, 0)
	p := newProgress(screen{w: &out, width: 80}, korean, demoRun(t, "http://127.0.0.1:1"))
	p.now = func() time.Time { return clock }
	story(p, &clock)

	text := out.String()
	if strings.ContainsAny(text, "\r\x1b") {
		t.Errorf("a log file got control characters:\n%q", text)
	}
	lines := strings.Count(text, "\n")
	if seconds := int(clock.Sub(time.Unix(0, 0)).Seconds()); lines > seconds/5+1 || lines < 5 {
		t.Errorf("%d lines in %d s, want one every 5 s:\n%s", lines, seconds, text)
	}
	for _, want := range []string{"한 명씩", "사람 늘리기", "못 버텨요"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing:\n%s", want, text)
		}
	}
}

func TestProgressStopping(t *testing.T) {
	var out bytes.Buffer
	p := newProgress(screen{w: &out, width: 80, live: true}, english, demoRun(t, "http://127.0.0.1:1"))
	p.show(api.Live{Phase: phaseCrowd, Planned: 40})
	p.stopping("Stopping.")
	p.stopping("Stopping.")
	p.show(api.Live{Phase: phaseCrowd, Planned: 40, Elapsed: 9})
	if text := out.String(); !strings.HasSuffix(text, "Stopping.\n") || strings.Count(text, "Stopping.") != 1 {
		t.Errorf("Ctrl-C has to be confirmed once, and nothing goes on after it:\n%q", text)
	}
	p.show(api.Live{Phase: phaseCleanup, Accounts: 9})
	if !strings.HasSuffix(out.String(), "Stopping.\n\r       Deleting the test accounts: 0 of 9\x1b[K") {
		t.Errorf("the accounts are being deleted, but it says:\n%q", out.String())
	}
}

// TestIntroduce: before anything is sent, the user sees that the file was understood.
func TestIntroduce(t *testing.T) {
	src := source{kind: kindLog, file: "shop-access.log"}
	var err error
	if src.sc, src.log, err = importScenarioStats(demo.AccessLog, src.kind, src.file); err != nil {
		t.Fatal(err)
	}
	ready := demoRun(t, "http://localhost:3000")
	for l, want := range map[lang][]string{
		english: {"Read shop-access.log: 1,633 requests of 404 visits, 6 different steps. Busiest minute: 7.3 requests/s.", "Left out: 82 image or script files, ",
			"Testing http://localhost:3000 with up to 73 requests/s, 10× your busiest minute. This takes about a minute;"},
		korean: {"shop-access.log 파일을 읽었어요. 방문 404번에 요청 1,633건, 서로 다른 단계 6개예요. 가장 붐빈 1분에는 초당 7.3건이었어요.", "뺀 것: 이미지와 스크립트 82건, ",
			"http://localhost:3000 서버에 초당 73건까지 보내 봐요(가장 붐빈 1분의 10배). 1분쯤 걸리고,"},
	} {
		var out bytes.Buffer
		introduce(screen{w: &out, width: 200}, l, src, ready)
		for _, w := range want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("%s: %q is missing:\n%s", l, w, out.String())
			}
		}
	}
}

func TestHowLong(t *testing.T) {
	for seconds, want := range map[int][2]string{
		10:  {"less than a minute", "1분도 안"},
		40:  {"about a minute", "1분쯤"},
		600: {"about 10 minutes", "10분쯤"},
	} {
		ready := api.RunSpec{Workload: &domain.WorkloadModel{DurationSeconds: seconds}}
		for i, l := range []lang{english, korean} {
			if got := howLong(ready, l); got != want[i] {
				t.Errorf("howLong(%d s) = %q, want %q", seconds, got, want[i])
			}
		}
	}
}

// TestLogNotes: a log that cannot tell the whole truth says so.
func TestLogNotes(t *testing.T) {
	all := &importer.AccessLogStats{
		Skipped: 1238, Unreadable: 1, Bots: 1234, Deletes: 2, DroppedEndpoints: 1, BotsKept: true, OneClient: true, Truncated: true,
		Deleting:       []string{"DELETE /cart/{id}", "POST /leave/50%/apply"},
		SkippedSamples: []importer.SkippedLine{{Line: 4, Text: "secret", Reason: domain.Text{"en": "no request", "ko": "요청이 없어요"}}, {Line: 9}},
		Failing: []importer.Failing{
			{Method: "GET", Path: "/items/113", Status: 500, Failed: 1061, Total: 1062}, {Method: "POST", Path: "/pay", Status: 503, Failed: 2, Total: 40},
			{Method: "GET", Path: "/c", Status: 500, Failed: 1, Total: 2}, {Method: "GET", Path: "/d", Status: 500, Failed: 1, Total: 2},
		},
	}
	for l, want := range map[lang][]string{
		english: {"Left out: 1,234 bot requests, 2 requests to delete something (DELETE /cart/{id}, POST /leave/50%/apply), 1 unreadable line, 1 technical request.", "Line 4 is the first that can't be read: no request.", "Also left out: 1 step that hardly anybody used.",
			"Failed already while the log was written: GET /items/113 (500 in 1,061 of 1,062), POST /pay (503 in 2 of 40), GET /c (500 in 1 of 2).",
			"scripts or crawlers", "can't be told apart", "its end was not read"},
		korean: {"뺀 것: 봇 요청 1,234건, 삭제 요청 2건(DELETE /cart/{id}, POST /leave/50%/apply), 읽을 수 없는 줄 1개, 기술적인 요청 1건.", "처음으로 읽지 못한 줄은 4번째 줄이에요. 요청이 없어요.", "단계 1개도 뺐어요",
			"로그를 남길 때 이미 실패하던 것: GET /items/113(1,062건 중 1,061건이 500), POST /pay(40건 중 2건이 503), GET /c(2건 중 1건이 500).",
			"크롤러가 보낸", "구별할 수 없어요", "끝부분은 읽지 않았어요"},
	} {
		got := logNotes(all, l)
		if len(got) != len(want) {
			t.Fatalf("%s: %d notes, want %d: %q", l, len(got), len(want), got)
		}
		for i, w := range want {
			if !strings.Contains(got[i], w) {
				t.Errorf("%s: note %d = %q, want it to contain %q", l, i, got[i], w)
			}
		}
	}
	many := &importer.AccessLogStats{Skipped: 9, Deletes: 9, Deleting: []string{"DELETE /a", "DELETE /b", "DELETE /c", "DELETE /d", "DELETE /e"}}
	for l, want := range map[lang]string{
		english: "Left out: 9 requests to delete something (DELETE /a, DELETE /b, DELETE /c and 2 more).",
		korean:  "뺀 것: 삭제 요청 9건(DELETE /a, DELETE /b, DELETE /c 외 2곳).",
	} {
		if got := logNotes(many, l); len(got) != 1 || got[0] != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	if got := logNotes(&importer.AccessLogStats{Requests: 10}, english); len(got) > 0 {
		t.Errorf("a clean log needs no notes, got %q", got)
	}
}
