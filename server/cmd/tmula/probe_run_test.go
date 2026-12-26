package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/demo"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/scenariofile"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// answering starts a server that gives every request the same status.
func answering(t *testing.T, status int) string {
	t.Helper()
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	t.Cleanup(sut.Close)
	return sut.URL
}

func okServer(t *testing.T) string {
	t.Helper()
	return answering(t, http.StatusOK)
}

// TestSetLoad: what the user has decides how it is run. Only somebody who asks for a
// certain load gets something other than a probe.
func TestSetLoad(t *testing.T) {
	flow := func(more func(*scenariofile.Scenario)) scenariofile.Scenario {
		sc := scenariofile.Scenario{Flow: []scenariofile.Step{{ID: "a", Request: "GET /a"}}, Users: 20}
		if more != nil {
			more(&sc)
		}
		return sc
	}
	probed := func(sc *scenariofile.Scenario) { sc.Probe = &domain.Probe{PeakRPS: 80} }
	open := func(sc *scenariofile.Scenario) { sc.Open = &scenariofile.Open{Rate: 5, ForSeconds: 30} }

	cases := []struct {
		name string
		kind string
		sc   scenariofile.Scenario
		o    runOptions
		// what comes out: the peak and the climb of the probe (nil: no probe), the
		// visitors that arrive per second, the visitors who come at once
		probe *domain.Probe
		rate  float64
		users int
		err   string
	}{
		{name: "a log", kind: kindLog, sc: flow(probed), probe: &domain.Probe{PeakRPS: 80}, users: 20},
		{name: "a log with a suggested load", kind: kindLog, sc: flow(open), probe: &domain.Probe{}, users: 20},
		{name: "a description", kind: kindOpenAPI, sc: flow(nil), probe: &domain.Probe{}, users: 20},
		{name: "a recording", kind: kindHAR, sc: flow(nil), probe: &domain.Probe{}, users: 20},
		{name: "one request", kind: kindRequest, sc: flow(nil), probe: &domain.Probe{}, users: 20},
		{name: "one request, --users", kind: kindRequest, sc: flow(nil), o: runOptions{users: 7}, users: 7},
		{name: "one request, --open", kind: kindRequest, sc: flow(nil), o: runOptions{open: 9, forSec: 10}, rate: 9},
		{name: "a log, --users", kind: kindLog, sc: flow(probed), o: runOptions{users: 7}, users: 7},
		{name: "a log, --peak and --for", kind: kindLog, sc: flow(probed), o: runOptions{peak: 200, forSec: 60}, probe: &domain.Probe{PeakRPS: 200, CrowdSeconds: 60}},
		{name: "a log, --open", kind: kindLog, sc: flow(probed), o: runOptions{open: 9, forSec: 10}, probe: &domain.Probe{PeakRPS: 80}, rate: 9},
		{name: "a scenario runs what it says", kind: kindScenario, sc: flow(nil), users: 20},
		{name: "a scenario with visitors arriving", kind: kindScenario, sc: flow(open), rate: 5, users: 20},
		{name: "a scenario that is a probe", kind: kindScenario, sc: flow(probed), probe: &domain.Probe{PeakRPS: 80}, users: 20},
		{name: "a scenario with visitors at once, --probe", kind: kindScenario, sc: flow(nil), o: runOptions{probe: true}, probe: &domain.Probe{}},
		{name: "a scenario with visitors at once, --open", kind: kindScenario, sc: flow(nil), o: runOptions{open: 9, forSec: 10}, rate: 9},
		{name: "a scenario with visitors arriving, --users", kind: kindScenario, sc: flow(open), o: runOptions{users: 7}, users: 7},
		{name: "a scenario with visitors arriving, --for", kind: kindScenario, sc: flow(open), o: runOptions{forSec: 9}, rate: 5, users: 20},
		{name: "a scenario, --peak", kind: kindScenario, sc: flow(open), o: runOptions{peak: 90}, probe: &domain.Probe{PeakRPS: 90}},
		{name: "--keep-going", kind: kindLog, sc: flow(probed), o: runOptions{keepGoing: true}, probe: &domain.Probe{PeakRPS: 80, KeepGoing: true}, users: 20},
		{name: "--keep-going without a probe", kind: kindScenario, sc: flow(nil), o: runOptions{keepGoing: true}, err: "--probe"},
		{name: "--open without a time", kind: kindRequest, sc: flow(nil), o: runOptions{open: 9}, err: "--for"},
		{name: "--for alone", kind: kindScenario, sc: flow(nil), o: runOptions{forSec: 9}, err: "--probe"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sc := c.sc
			err := c.o.setLoad(&sc, c.kind, english)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err = %v, want a hint at %s", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if (sc.Probe == nil) != (c.probe == nil) || (sc.Probe != nil && *sc.Probe != *c.probe) {
				t.Errorf("probe = %+v, want %+v", sc.Probe, c.probe)
			}
			rate := 0.0
			if sc.Open != nil {
				rate = sc.Open.Rate
			}
			if rate != c.rate || sc.Users != c.users {
				t.Errorf("%v arrive per second and %d at once, want %v and %d", rate, sc.Users, c.rate, c.users)
			}
		})
	}
}

// TestContradictingFlags: two answers to "how much load?" are refused, not guessed at.
func TestContradictingFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--users", "5", "--probe"}, {"--users", "5", "--peak", "50"}, {"--peak", "50", "--open", "3"},
		{"--users", "5", "--for", "30"}, {"--users", "5", "--open", "3", "--for", "30"},
		{"--peak", "-1"}, {"--peak", "NaN"}, {"--peak", "0"}, {"--users", "0"}, {"--open", "0", "--for", "5"}, {"--ramp-to", "0", "--open", "3"},
	} {
		err := runScenario(append([]string{"--target", "http://127.0.0.1:1", "--get", "/"}, args...))
		if err == nil || !strings.Contains(err.Error(), args[0]) {
			t.Errorf("%v: err = %v, want it to name %s", args, err, args[0])
		}
	}
	err := runScenario([]string{"access.log", "--target", "http://127.0.0.1:1", "--get", "/"})
	if err == nil || !strings.Contains(err.Error(), "access.log says what visitors do, --get and --post test a single page") {
		t.Errorf("a file and --get: err = %v, want a question which of them it is", err)
	}
}

// TestShortForm: `tmula <file>` takes a look, and any flag that only a run understands
// makes it a run. `tmula shop.yaml --fail-on-findings` in a pipeline once took a look, sent
// nothing, and passed.
func TestShortForm(t *testing.T) {
	var hits atomic.Int64
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" {
			hits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer sut.Close()
	dir := t.TempDir()
	file, base := filepath.Join(dir, "shop.yaml"), filepath.Join(dir, "base.json")
	for name, text := range map[string]string{
		file: "target: " + sut.URL + "\nusers: 30\nflow:\n  - {id: a, request: GET /a}\n  - {id: b, request: GET /b}\n",
		base: `{"findings":[]}`,
	} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		flags string
		code  int // -1: nothing is sent
	}{
		{"", -1}, {"--lang en", -1}, {"--skip /b", -1},
		{"--yes", 0}, {"--users 30", 0}, {"--json", 0}, {"--summary " + filepath.Join(dir, "summary.md"), 0},
		{"--target " + sut.URL, 0}, {"--fail-on-findings", 2}, {"--baseline-file " + base, 3},
	} {
		hits.Store(0)
		var code int
		out, _ := captureStdoutErr(t, func() error {
			_, err := captureStderr(t, func() error {
				code = exitCode(run(append([]string{file}, strings.Fields(c.flags)...)), english)
				return nil
			})
			return err
		})
		if c.code < 0 {
			if hits.Load() != 0 || code != 0 || !strings.Contains(out, "Nothing was sent yet") {
				t.Errorf("tmula shop.yaml %s: exit code %d, %d requests, want a look at the file:\n%s", c.flags, code, hits.Load(), out)
			}
		} else if hits.Load() == 0 || code != c.code {
			t.Errorf("tmula shop.yaml %s: exit code %d, %d requests, want a run that ends with %d:\n%s", c.flags, code, hits.Load(), c.code, out)
		}
	}
}

func TestStepsNamed(t *testing.T) {
	ready := demoRun(t, "http://127.0.0.1:1")
	for _, c := range []struct {
		name string
		want domain.ID
	}{
		{"POST /checkout", "post_checkout"}, {"post /checkout", "post_checkout"}, {"/checkout", "post_checkout"},
		{"post_checkout", "post_checkout"}, {"GET /product/{id}", "get_product_id"},
	} {
		got, err := stepsNamed([]string{c.name}, ready, english)
		if err != nil || len(got) != 1 || got[0] != c.want {
			t.Errorf("stepsNamed(%q) = %v, %v; want %s", c.name, got, err, c.want)
		}
	}
	_, err := stepsNamed([]string{"POST /chekout"}, ready, english)
	if err == nil || !strings.Contains(err.Error(), "POST /checkout, ") && !strings.Contains(err.Error(), ", POST /checkout") {
		t.Errorf("err = %v, want the list of steps to choose from", err)
	}
}

// TestAskForWhatIsMissing: the first command people try is `tmula run access.log`.
func TestAskForWhatIsMissing(t *testing.T) {
	file := filepath.Join(t.TempDir(), "access.log")
	if err := os.WriteFile(file, demo.AccessLog, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{file}, " run " + file + " --target http://localhost:3000\nTo see what is in the file first, without sending anything: "},
		{[]string{file, "--lang", "ko"}, " run " + file + " --lang ko --target http://localhost:3000\n아무것도 보내지 않고"},
		{[]string{"--get", "/"}, " run --get / --target http://localhost:3000"},
		{nil, "what should be tested?"},
		{[]string{file, "http://localhost:3000"}, "write --target http://localhost:3000"},
		{[]string{"http://localhost:3000"}, "tmula run access.log --target http://localhost:3000"},
		{[]string{file, "--target", "ftp://files"}, "is not the address of a server"},
		{[]string{file, "--target", "http://203.0.113.10"}, "--yes"},
	} {
		if err := runScenario(c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("tmula run %q: err = %v, want it to say %q", c.args, err, c.want)
		}
	}
}

// TestRunLog is the promise of the product: a log and an address, nothing else. The
// checkout wants a login here, so no load is sent and the answer comes fast.
func TestRunLog(t *testing.T) {
	var checkouts, tokens atomic.Int64
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/checkout" {
			return
		}
		checkouts.Add(1)
		if r.Header.Get("Authorization") == "Bearer s3cret" {
			tokens.Add(1)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer sut.Close()
	file := filepath.Join(t.TempDir(), "access.log")
	if err := os.WriteFile(file, demo.AccessLog, 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := captureStdoutErr(t, func() error { return runScenario([]string{file, "--target", sut.URL}) })
	if !errors.Is(err, errSaid) || exitCode(err, english) != 1 {
		t.Errorf("err = %v, want exit code 1: a job must not pass when nothing was tested", err)
	}
	for _, want := range []string{"POST /checkout", "401", "--auth-source env:TOKEN", `--skip "POST /checkout"`} {
		if !strings.Contains(out, want) {
			t.Errorf("the answer lacks %q:\n%s", want, out)
		}
	}
	if n := checkouts.Load(); n == 0 || n > 20 {
		t.Errorf("%d requests to a step that a single visitor cannot use, want a handful", n)
	}

	// With --json the screen does not say it, so the error has to.
	jsonOut, err := captureStdoutErr(t, func() error { return runScenario([]string{file, "--target", sut.URL, "--json"}) })
	var rep cliReport
	if jsonErr := json.Unmarshal([]byte(jsonOut), &rep); jsonErr != nil || rep.Verdict == nil {
		t.Fatalf("--json: %v, verdict %v\n%s", jsonErr, rep.Verdict, jsonOut)
	}
	if rep.Verdict.Outcome != verdict.OutcomeBlocked || err == nil || err.Error() != rep.Verdict.Text["en"].Headline {
		t.Errorf("--json: outcome %s, err = %v, want the headline as the error", rep.Verdict.Outcome, err)
	}

	// The advice works: with a token the visitors get through.
	t.Setenv("TOKEN", "s3cret")
	out, err = captureStdoutErr(t, func() error {
		return runScenario([]string{file, "--target", sut.URL, "--auth-source", "env:TOKEN", "--peak", "60", "--for", "3"})
	})
	if err != nil || tokens.Load() == 0 {
		t.Errorf("with a token: err = %v and %d checkouts let in\n%s", err, tokens.Load(), out)
	}
	// So does leaving the step out.
	before := checkouts.Load()
	out, err = captureStdoutErr(t, func() error {
		return runScenario([]string{file, "--target", sut.URL, "--skip", "POST /checkout", "--peak", "60", "--for", "3"})
	})
	if err != nil || checkouts.Load() != before {
		t.Errorf("without the step: err = %v and %d requests to it\n%s", err, checkouts.Load()-before, out)
	}
}

// TestNothingTestedFails: "the server was down" must not be a green job, whatever the
// gates say.
func TestNothingTestedFails(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	for _, args := range [][]string{
		{"--target", down.URL, "--get", "/"},
		{"--target", down.URL, "--get", "/", "--users", "20"},
		{"--target", down.URL, "--get", "/", "--fail-on-findings"},
	} {
		out, err := captureStdoutErr(t, func() error { return runScenario(args) })
		if code := exitCode(err, english); code != 1 {
			t.Errorf("tmula run %s: exit code %d (%v), want 1\n%s", strings.Join(args[2:], " "), code, err, out)
		}
	}
}

// TestNobodyThere: whether anybody answers at the address is found out before the run,
// and said in one sentence. There is nothing to compare or to list then.
func TestNobodyThere(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	dir := t.TempDir()
	base, summary := filepath.Join(dir, "base.json"), filepath.Join(dir, "summary.md")
	if err := os.WriteFile(base, []byte(`{"findings":[{"category":"fails","where":"step"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	signIn := filepath.Join(dir, "scenario.yaml")
	if err := os.WriteFile(signIn, []byte(`
flow:
  - {id: home, request: GET /, headers: {Authorization: "Bearer {{.token}}"}}
auth:
  strategy: login
  login:
    flow:
      - {id: login, request: POST /login}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--get", "/"}, {"--get", "/", "--users", "5"}, {signIn}, {signIn, "--probe"}} {
		out, err := captureStdoutErr(t, func() error {
			return runScenario(append(args, "--target", down.URL, "--json", "--baseline-file", base, "--summary", summary))
		})
		var rep struct {
			Verdict  verdict.Analysis `json:"verdict"`
			Findings []domain.Finding `json:"findings"`
			Notes    []domain.Text    `json:"notes"`
		}
		if jsonErr := json.Unmarshal([]byte(out), &rep); jsonErr != nil {
			t.Fatalf("%q: %v\n%s", args, jsonErr, out)
		}
		said := rep.Verdict.Text["en"].Headline
		if rep.Verdict.Outcome != verdict.OutcomeUnreachable || err == nil || err.Error() != said {
			t.Errorf("%q: outcome %q, err = %v; want the headline %q", args, rep.Verdict.Outcome, err, said)
		}
		if rep.Findings == nil || rep.Notes == nil {
			t.Errorf("%q: findings %v, notes %v; a script that counts them needs lists", args, rep.Findings, rep.Notes)
		}
		md, err := os.ReadFile(summary)
		if err != nil || !strings.HasPrefix(string(md), "## ") || strings.Contains(string(md), "Compared with") || strings.Contains(string(md), "tmula run `") {
			t.Errorf("%q: %v; want the answer and no run in the summary:\n%s", args, err, md)
		}
		os.Remove(summary)
	}
}

// TestJudge covers the ladder of exit codes without playing a run for each.
func TestJudge(t *testing.T) {
	report := func(o verdict.Outcome, findings ...domain.Finding) cliReport {
		var rep cliReport
		rep.Run.Status, rep.Findings = "completed", findings
		rep.Verdict = &verdict.Analysis{Outcome: o, Text: map[string]verdict.Text{"en": {Headline: "the answer"}, "ko": {Headline: "답"}}}
		return rep
	}
	stopped := report(verdict.OutcomeBroke)
	stopped.Run.Status, stopped.Run.KillReason = "killed", stoppedByUser
	killed := report(verdict.OutcomeHeld)
	killed.Run.Status, killed.Run.KillReason = "killed", "auto: error rate"
	bug := problem(domain.FindingFails, "cart", "POST /cart fails")

	// said is the last line: what the gates decided, and nothing where the result on the
	// screen says it already.
	for _, c := range []struct {
		name  string
		rep   cliReport
		o     runOptions
		probe bool
		code  int
		said  string
	}{
		{"it held", report(verdict.OutcomeHeld), runOptions{failOnFindings: true}, true, 0, ""},
		{"it broke, no gate", report(verdict.OutcomeBroke, bug), runOptions{}, true, 0, ""},
		{"a bug, gate", report(verdict.OutcomeBug, bug), runOptions{failOnFindings: true}, true, 2, "exit code 2: POST /cart fails\n"},
		{"a bug, gate and JSON", report(verdict.OutcomeBug, bug), runOptions{failOnFindings: true, json: true}, true, 2, "exit code 2: POST /cart fails\n"},
		{"blocked", report(verdict.OutcomeBlocked, bug), runOptions{failOnFindings: true}, true, 1, ""},
		{"blocked, JSON", report(verdict.OutcomeBlocked), runOptions{json: true}, true, 1, "error: the answer\n"},
		{"unreachable", report(verdict.OutcomeUnreachable), runOptions{}, false, 1, ""},
		{"a probe with too little traffic", report(verdict.OutcomeThin), runOptions{}, true, 1, ""},
		{"three visitors were asked for", report(verdict.OutcomeThin), runOptions{}, false, 0, ""},
		{"this computer was too busy", report(verdict.OutcomeUnsure, bug), runOptions{failOnFindings: true}, false, 1, ""},
		{"stopped before the crowd came", report(verdict.OutcomeStopped, bug), runOptions{failOnFindings: true}, true, 1, ""},
		{"Ctrl-C", stopped, runOptions{}, true, 1, ""},
		{"called off by the engine", killed, runOptions{}, true, 1, "error: the run was stopped before its end: auto: error rate\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, err := loadGates(&c.o, english)
			if err != nil {
				t.Fatal(err)
			}
			err = c.o.judge(english, c.rep, g.check(c.rep, c.probe, time.Now()), c.probe)
			var code int
			said, _ := captureStderr(t, func() error { code = exitCode(err, english); return nil })
			if code != c.code || said != c.said {
				t.Errorf("exit code %d and %q, want %d and %q", code, said, c.code, c.said)
			}
		})
	}
}

// TestTimeLimit: --timeout used to be two minutes, which cut a long climb short. Now it
// follows from what the run plans.
func TestTimeLimit(t *testing.T) {
	src := source{kind: kindRequest, sc: scenariofile.Scenario{Flow: []scenariofile.Step{{ID: "a", Request: "GET /"}}}}
	for _, seconds := range []int{0, 600} {
		spec, err := (&runOptions{target: "http://127.0.0.1:1", forSec: seconds}).build(&src, english)
		if err != nil {
			t.Fatal(err)
		}
		ready, err := spec.Ready()
		if err != nil {
			t.Fatal(err)
		}
		p := ready.Probe
		longest := time.Duration(p.AloneSeconds+ready.Workload.DurationSeconds+15+p.ReplaySeconds) * time.Second
		if got := plannedTime(ready); got < longest {
			t.Errorf("--for %d: planned %s, but such a run can take %s", seconds, got, longest)
		}
	}

	// When the time is up, what was measured until then is still shown.
	summary := filepath.Join(t.TempDir(), "summary.md")
	out, err := captureStdoutErr(t, func() error {
		return runScenario([]string{"--target", okServer(t), "--get", "/", "--open", "20", "--for", "120", "--timeout", "3s", "--json", "--summary", summary})
	})
	if exitCode(err, english) != 1 || !strings.Contains(err.Error(), "was not over after 3s") || !strings.Contains(err.Error(), "--timeout") {
		t.Errorf("err = %v, want exit code 1, the limit and the flag that raises it", err)
	}
	var rep cliReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	if rep.Run.Status != "killed" || rep.Stats.Total == 0 || rep.Verdict == nil {
		t.Errorf("status %q, %d requests, verdict %v; want the result so far", rep.Run.Status, rep.Stats.Total, rep.Verdict)
	}
	if md, err := os.ReadFile(summary); err != nil || !strings.Contains(string(md), rep.Run.ID) {
		t.Errorf("the summary lacks the run: %v\n%s", err, md)
	}
}

// TestCtrlC: the first one ends the load, and what was learned so far is still shown.
func TestCtrlC(t *testing.T) {
	var hits atomic.Int64
	press := make(chan struct{})
	sut := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		if hits.Add(1) == 200 {
			close(press)
		}
	}))
	defer sut.Close()
	interrupted := func() (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		go func() { <-press; cancel() }()
		return ctx, cancel
	}
	var out string
	began := time.Now()
	said, err := captureStderr(t, func() (err error) {
		out, err = captureStdoutErr(t, func() error {
			return playRun([]string{"run", "--target", sut.URL, "--get", "/", "--peak", "100", "--for", "120"}, interrupted)
		})
		return err
	})
	if took := time.Since(began); took > 60*time.Second {
		t.Fatalf("it went on for %s after Ctrl-C", took)
	}
	if exitCode(err, english) != 1 {
		t.Errorf("err = %v, want exit code 1: the run is not complete", err)
	}
	if !strings.Contains(said, "Stopping.") {
		t.Errorf("Ctrl-C was not confirmed:\n%s", said)
	}
	if !strings.Contains(out, "GET /") || !strings.Contains(out, "Result") {
		t.Errorf("what was learned until then is missing:\n%s", out)
	}
	last := hits.Load()
	time.Sleep(300 * time.Millisecond)
	if now := hits.Load(); now != last {
		t.Errorf("%d requests came after the end", now-last)
	}
}

// TestNoEngineLog: what the engine logs is for operators of a server. Between the
// question and the answer it is noise.
func TestNoEngineLog(t *testing.T) {
	var logged bytes.Buffer
	before := slog.Default()
	defer slog.SetDefault(before)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	// Signing in is what the engine logs most about.
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			fmt.Fprint(w, `{"access_token":"s3cret"}`)
		}
	}))
	defer sut.Close()
	file := filepath.Join(t.TempDir(), "scenario.yaml")
	if err := os.WriteFile(file, []byte(`
users: 30
auth:
  strategy: login
  login:
    flow:
      - {id: login, request: POST /login}
flow:
  - {id: home, request: GET /, headers: {Authorization: "Bearer {{.token}}"}}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := captureStdoutErr(t, func() error { return run([]string{"run", file, "--target", sut.URL}) }); err != nil {
		t.Fatal(err)
	}
	if logged.Len() > 0 {
		t.Errorf("the engine logged:\n%s", logged.String())
	}
}

// TestInsecure: a test server with a certificate of its own is refused at first, and
// the answer names the flag that lets the user go on.
func TestInsecure(t *testing.T) {
	sut := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	sut.Config.ErrorLog = log.New(io.Discard, "", 0) // it complains about every handshake
	sut.StartTLS()
	defer sut.Close()
	args := []string{"--target", sut.URL, "--get", "/", "--users", "3"}
	out, err := captureStdoutErr(t, func() error { return runScenario(args) })
	if exitCode(err, english) != 1 || !strings.Contains(out, " --users 3 --insecure\n") {
		t.Errorf("err = %v, want exit code 1 and the command with --insecure:\n%s", err, out)
	}
	if out, err := captureStdoutErr(t, func() error { return runScenario(append(args, "--insecure")) }); err != nil {
		t.Errorf("with --insecure: %v\n%s", err, out)
	}
}
