package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/gate"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// captureStderr returns what fn printed on stderr along with its error.
func captureStderr(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	return capture(t, &os.Stderr, fn)
}

// unsteady is a server that answers every so-manieth request with an error, none if
// every is 0.
type unsteady struct {
	url   string
	every atomic.Int64
	asked atomic.Int64
}

func newUnsteady(t *testing.T) *unsteady {
	t.Helper()
	u := &unsteady{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n, every := u.asked.Add(1), u.every.Load(); every > 0 && n%every == 0 {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)
	u.url = srv.URL
	return u
}

// play runs a hundred visitors against the server and returns what the command printed,
// what it said on stderr, and its exit code.
func (u *unsteady) play(t *testing.T, args ...string) (out, said string, code int) {
	t.Helper()
	var err error
	out, err = captureStdoutErr(t, func() error {
		return runScenario(append([]string{"--target", u.url, "--get", "/", "--users", "100"}, args...))
	})
	said, _ = captureStderr(t, func() error { code = exitCode(err, langOf(args)); return nil })
	return out, said, code
}

func save(t *testing.T, name, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func parseReport(t *testing.T, text string) cliReport {
	t.Helper()
	var rep cliReport
	if err := json.Unmarshal([]byte(text), &rep); err != nil {
		t.Fatalf("no report: %v\n%s", err, text)
	}
	return rep
}

func wantAll(t *testing.T, what, text string, wants ...string) {
	t.Helper()
	joined := strings.Join(strings.Fields(text), " ") // lines are wrapped anywhere
	for _, want := range wants {
		if !strings.Contains(joined, want) {
			t.Errorf("%s: %q is missing:\n%s", what, want, text)
		}
	}
}

// TestCompareWithAnEarlierRun goes the way of a pipeline: the main branch saves a report,
// a change is held against it, and what can't be fixed today is let through for a while.
func TestCompareWithAnEarlierRun(t *testing.T) {
	sut := newUnsteady(t)
	healthy, _, code := sut.play(t, "--json")
	if code != 0 {
		t.Fatalf("a healthy server: exit code %d\n%s", code, healthy)
	}
	clean := save(t, "main.json", healthy)
	label := parseReport(t, healthy).Run.ID

	sut.every.Store(10)
	out, said, code := sut.play(t, "--baseline-file", clean)
	if code != 3 || said != "exit code 3, new or worse than in "+label+": GET / fails about 1 in 10 times\n" {
		t.Errorf("exit code %d, the last line is %q", code, said)
	}
	wantAll(t, "a new problem", out, "Compared with "+label+" new GET / fails about 1 in 10 times", "--known-issues", "- category: fails where: ")
	out, said, code = sut.play(t, "--baseline-file", clean, "--lang", "ko")
	if code != 3 || !strings.HasPrefix(said, "종료 코드 3, "+label+"보다 새롭거나 나빠진 문제: GET / 단계가 ") {
		t.Errorf("in Korean: exit code %d, the last line is %q", code, said)
	}
	wantAll(t, "a new problem in Korean", out, label+" 결과와 비교 새로 생김 GET / 단계가 ", "reason: 나중에 고쳐도 되는 이유")

	// What it tells to paste lets the same run pass.
	entry := out[strings.Index(out, "  - category: "):]
	known := save(t, "known.yaml", entry)
	for _, args := range [][]string{{"--baseline-file", clean}, {"--fail-on-findings"}} {
		out, said, code = sut.play(t, append(args, "--known-issues", known)...)
		if code != 0 || said != "" {
			t.Errorf("%s with a known issue: exit code %d, %q", args[0], code, said)
		}
		wantAll(t, args[0]+" with a known issue", out, "nown issue", "GET / fails about 1 in 10 times (until ", ": 나중에 고쳐도 되는 이유)")
	}
	// Until its day.
	over := save(t, "known.yaml", strings.Replace(entry, "expires: 2", "expires: 1", 1))
	warned, _ := captureStderr(t, func() error {
		out, said, code = sut.play(t, "--fail-on-findings", "--known-issues", over)
		return nil
	})
	if code != 2 || said != "exit code 2: GET / fails about 1 in 10 times\n" {
		t.Errorf("an expired known issue: exit code %d, %q", code, said)
	}
	wantAll(t, "an expired known issue", warned, "warning: the known issue fails/", "ended on 1")

	report, _, _ := sut.play(t, "--json")
	failing := save(t, "main.json", report)
	for _, c := range []struct {
		name  string
		every int64
		code  int
		says  string
	}{
		{"the same problem as before", 10, 0, "still there GET / fails about 1 in 10 times"},
		{"a much bigger one", 2, 3, "worse GET / fails about half the time (50 of 100, it was 10 of 100)"},
		{"it is fixed", 0, 0, "gone GET / fails about 1 in 10 times"},
	} {
		sut.every.Store(c.every)
		sut.asked.Store(0)
		out, said, code := sut.play(t, "--baseline-file", failing)
		if code != c.code {
			t.Errorf("%s: exit code %d, want %d\n%s%s", c.name, code, c.code, out, said)
		}
		wantAll(t, c.name, out, c.says)
	}
	out, _, code = sut.play(t, "--baseline-file", clean)
	if code != 0 {
		t.Errorf("nothing wrong before or after: exit code %d", code)
	}
	wantAll(t, "nothing wrong before or after", out, "No problems in either run.")

	// --fail-on-findings asks for more, so it is the first to say no.
	sut.every.Store(10)
	if _, said, code = sut.play(t, "--baseline-file", failing, "--fail-on-findings"); code != 2 {
		t.Errorf("both gates: exit code %d, %q; want 2", code, said)
	}
}

// TestCompareWithAKeptRun: results are kept on this machine anyway, so the id is enough.
func TestCompareWithAKeptRun(t *testing.T) {
	sut := newUnsteady(t)
	first, _, _ := sut.play(t, "--json")
	id := parseReport(t, first).Run.ID
	out, said, code := sut.play(t, "--baseline", id)
	if code != 0 {
		t.Errorf("exit code %d, %q\n%s", code, said, out)
	}
	wantAll(t, "the same again", out, "Compared with "+id+" No problems in either run.")
	// That is also what the result offers to do next.
	wantAll(t, "the next command", out, " --get / --users 100 --baseline run-")

	before := sut.asked.Load()
	out, said, code = sut.play(t, "--baseline", "run-nope")
	if code != 1 || !strings.Contains(said, `there is no result "run-nope" on this machine`) {
		t.Errorf("an unknown run: exit code %d, %q", code, said)
	}
	if n := sut.asked.Load() - before; n > 1 { // it is asked once whether it is there
		t.Errorf("%d requests were sent although there is nothing to compare with\n%s", n, out)
	}

	// An engine elsewhere has its own.
	engine, err := localEngine(api.WithStore(ownFolder()))
	if err != nil {
		t.Fatal(err)
	}
	defer engine.stop()
	if out, said, code = sut.play(t, "--engine", engine.base, "--baseline", id); code != 0 {
		t.Errorf("with an engine: exit code %d, %q\n%s", code, said, out)
	}
}

// TestNoGateWithoutAnswer: a run that never got to the end has few findings for no good
// reason. Nothing may be held against it, and it may not be held against another one.
func TestNoGateWithoutAnswer(t *testing.T) {
	sut := newUnsteady(t)
	report := func(status string, o verdict.Outcome) string {
		rep := cliReport{Verdict: &verdict.Analysis{Outcome: o, Text: map[string]verdict.Text{"en": {Headline: "What it said."}, "ko": {Headline: "그때의 답."}}}}
		rep.Run.ID, rep.Run.Status = "run-1", status
		data, err := json.Marshal(rep)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for name, text := range map[string]string{
		"stopped by hand":           report("killed", verdict.OutcomeHeld),
		"blocked at the first step": report("completed", verdict.OutcomeBlocked),
		"nobody there":              report("completed", verdict.OutcomeUnreachable),
		"a busy computer":           report("completed", verdict.OutcomeUnsure),
	} {
		_, said, code := sut.play(t, "--baseline-file", save(t, "main.json", text))
		if code != 1 || said != "error: nothing can be compared with run-1: What it said.\n" {
			t.Errorf("%s: exit code %d, %q", name, code, said)
		}
	}
	if n := sut.asked.Load(); n > 0 {
		t.Errorf("%d requests were sent although there is nothing to compare with", n)
	}

	g := &gates{any: true, before: &cliReport{}}
	for _, c := range []struct {
		name  string
		rep   string
		probe bool
		open  bool
	}{
		{"killed", report("killed", verdict.OutcomeBroke), true, false},
		{"blocked", report("completed", verdict.OutcomeBlocked), true, false},
		{"a probe that met hardly anybody", report("completed", verdict.OutcomeThin), true, false},
		{"three visitors were asked for", report("completed", verdict.OutcomeThin), false, true},
		{"it broke", report("completed", verdict.OutcomeBroke), true, true},
	} {
		if got := g.check(parseReport(t, c.rep), c.probe, time.Now()) != nil; got != c.open {
			t.Errorf("%s: compared = %v, want %v", c.name, got, c.open)
		}
	}
}

// TestGateFlags: what can't work is refused before anything is sent.
func TestGateFlags(t *testing.T) {
	sut := newUnsteady(t)
	clean := save(t, "main.json", `{"findings":[]}`)
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"two runs to compare with", []string{"--baseline", "run-1", "--baseline-file", clean}, "Choose one"},
		{"known issues for no gate", []string{"--known-issues", "k.yaml"}, "--fail-on-findings"},
		{"no such report", []string{"--baseline-file", "nowhere.json"}, "nowhere.json"},
		{"not JSON", []string{"--baseline-file", save(t, "a.txt", "hello")}, "a.txt"},
		{"another JSON", []string{"--baseline-file", save(t, "package.json", `{"name": "web"}`)}, "package.json is not a report. Save one with: tmula run"},
		{"no such list", []string{"--fail-on-findings", "--known-issues", "nowhere.yaml"}, "nowhere.yaml"},
		{"an incomplete known issue", []string{"--fail-on-findings", "--known-issues", save(t, "known.yaml", "- {category: fails, where: pay, reason: r}")}, "expires is missing"},
	} {
		if _, said, code := sut.play(t, c.args...); code != 1 || !strings.Contains(said, c.want) {
			t.Errorf("%s: exit code %d, %q; want %q", c.name, code, said, c.want)
		}
	}
	if n := sut.asked.Load(); n > 0 {
		t.Errorf("%d requests were sent", n)
	}
}

func problem(c domain.FindingCategory, where, en string) domain.Finding {
	return domain.Finding{Category: c, Where: where, Text: domain.Text{"en": en, "ko": en}}
}

// TestGateRows covers what the runs above don't get to.
func TestGateRows(t *testing.T) {
	slower := problem(domain.FindingBreaks, "pay", "POST /pay breaks at about 12 requests/s")
	slower.RPS = 12
	earlier := slower
	earlier.RPS = 36
	name := `POST /a: "b" | <c> @me`
	c := checked{
		Result: gate.Result{
			Compared: &gate.Comparison{
				New:   []domain.Finding{problem(domain.FindingFails, name, name+" fails")},
				Worse: []gate.Change{{Now: slower, Before: earlier}},
				Beyond: []gate.Unknown{
					{Finding: problem(domain.FindingBreaks, "cart", "POST /cart breaks"), UpTo: 50},
					{Finding: problem(domain.FindingBreaks, "ship", "POST /ship breaks"), Other: verdict.Tries{Calls: 4}},
				},
				Untested: []gate.Unknown{
					{Finding: problem(domain.FindingBreaks, "a", "GET /a breaks"), UpTo: 20},
					{Finding: problem(domain.FindingFails, "b", "GET /b fails")},
					{Finding: problem(domain.FindingFails, "c", "GET /c fails"), Other: verdict.Tries{Calls: 1200, Bad: 7}},
				},
			},
			Expired: []gate.KnownIssue{{Category: domain.FindingFails, Where: "old", Reason: "it was late", Expires: "2026-12-01"}},
		},
		label: "run-1", code: errNewFindings,
	}
	c.stopping = append(c.Compared.New, slower, slower, slower, slower)
	now := time.Date(2026, 12, 24, 23, 0, 0, 0, time.UTC)

	var out strings.Builder
	c.print(screen{w: &out, width: 100}, english, now)
	wantAll(t, "on the screen", out.String(),
		"new "+name+" fails",
		"worse POST /pay breaks at about 12 requests/s (it was 36 requests/s)",
		"unknown before POST /cart breaks (the earlier run only went up to 50 requests/s)",
		"unknown now GET /a breaks (this run only went up to 20 requests/s)",
		"unknown before POST /ship breaks (the earlier run tried it only 4 times at this load)",
		"unknown now GET /b fails (nobody got to this step in this run)",
		"unknown now GET /c fails (in this run it went wrong 7 of 1,200 times, too close to tell)",
		"expires: 2027-01-07")

	md := c.markdown(english, now)
	wantAll(t, "in the pull request", md,
		"### Compared with run-1",
		"| new | POST /a: \"b\" \\| \\<c> @<!-- -->me fails | |",
		"> the known issue fails/old ended on 2026-12-01 and lets nothing pass any more (it was late)",
		"<details><summary>To let this pass for now")

	// Whatever a step is called, the entry is one that can be read back. One lets all of its kind pass.
	block := md[strings.Index(md, "```yaml\n")+len("```yaml\n"):]
	issues, err := gate.ParseKnownIssues([]byte(block[:strings.Index(block, "```")]))
	if err != nil || len(issues) != 2 || issues[0].Where != name || issues[1].Where != slower.Where {
		t.Errorf("the entries read as %+v, %v", issues, err)
	}

	if got := c.err(english).Error(); got != "exit code 3, new or worse than in run-1: "+name+" fails; "+
		"POST /pay breaks at about 12 requests/s; POST /pay breaks at about 12 requests/s; and 2 more" {
		t.Errorf("the last line is %q", got)
	}
	if got := c.err(korean).Error(); !strings.HasSuffix(got, " 외 2개") {
		t.Errorf("the last line in Korean is %q", got)
	}

	var none *checked
	if none.print(screen{w: &out, width: 100}, english, now); none.markdown(english, now) != "" || none.err(english) != nil {
		t.Error("without gates there is nothing to say")
	}
}
