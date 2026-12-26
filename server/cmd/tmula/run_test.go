package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/domain"
)

// fakeEngine emulates the slice of the control-plane API that a run needs
// (create experiment, start run, poll report) and always reports the run with
// the given status and killReason. It lets the CLI's terminal-state handling be
// tested without a real engine or SUT.
func fakeEngine(status, killReason string) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/experiments", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "exp-1"})
	})
	mux.HandleFunc("/api/experiments/exp-1/run", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"runId": "run-1"})
	})
	mux.HandleFunc("/api/runs/run-1/report", func(w http.ResponseWriter, _ *http.Request) {
		var rep cliReport
		rep.Run.ID = "run-1"
		rep.Run.Status = status
		rep.Run.KillReason = killReason
		_ = json.NewEncoder(w).Encode(rep)
	})
	return httptest.NewServer(mux)
}

// capture runs fn with a standard stream sent to a pipe and returns what it printed
// along with fn's error. The pipe is read while fn runs: a long report would fill it
// otherwise, and fn would never return.
func capture(t *testing.T, stream **os.File, fn func() error) (string, error) {
	t.Helper()
	old := *stream
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	*stream = w
	printed := make(chan string)
	go func() {
		out, _ := io.ReadAll(r)
		printed <- string(out)
	}()
	runErr := fn()
	*stream = old
	_ = w.Close()
	return <-printed, runErr
}

// The command that writes a journey to a file has to write this one: with what was copied
// for it, and of the same site.
func TestTheWayToAFileKeepsWhatWasGiven(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for name, text := range map[string]string{
		"api.yaml":  secured,
		"base.yaml": strings.Replace(secured, "openapi: 3.0.0", "openapi: 3.0.0\nservers: [{ url: http://127.0.0.1:1 }]", 1),
		"shop.har":  strings.Replace(twoSitesHAR, `"GET"`, `"DELETE"`, 1),
		"curl.txt":  "curl http://127.0.0.1:1/cart -H 'cookie: sid=1' -d a=1",
	} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for line, want := range map[string]string{
		"api.yaml --curl curl.txt":              "init api.yaml --target http://localhost:3000 --curl curl.txt --out scenario.yaml",
		"base.yaml --curl curl.txt":             "init base.yaml --curl curl.txt --out scenario.yaml",
		"shop.har --site shop.test":             "init shop.har --site shop.test --out scenario.yaml",
		"run api.yaml --target 127.0.0.1:1":     "init api.yaml --target 127.0.0.1:1 --out scenario.yaml", // how to sign in is missing
		"run base.yaml --target localhost:3000": "init base.yaml --target localhost:3000 --out scenario.yaml",
	} {
		out, err := captureStdoutErr(t, func() error { return playRun(strings.Fields(line), untilInterrupted) })
		if err != nil {
			out += err.Error()
		}
		if !strings.Contains(oneLine(out), want) {
			t.Errorf("%s: want %q in\n%s", line, want, out)
		}
	}
}

// captureStdoutErr returns what fn printed on stdout along with its error.
func captureStdoutErr(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	return capture(t, &os.Stdout, fn)
}

// captureStdout is captureStdoutErr that fails the test if fn errors.
func captureStdout(t *testing.T, fn func() error) string {
	t.Helper()
	out, err := captureStdoutErr(t, fn)
	if err != nil {
		t.Fatalf("runScenario: %v\noutput:\n%s", err, out)
	}
	return out
}

// TestRunSingleEndpointInProcess drives `tmula run --target ... --get /page` end to
// end against an httptest SUT, using the in-process engine (no separate server).
func TestRunSingleEndpointInProcess(t *testing.T) {
	var hits int64
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/page" { // the server is asked for its front page before the run
			atomic.AddInt64(&hits, 1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer sut.Close()

	out := captureStdout(t, func() error {
		return runScenario([]string{"--target", sut.URL, "--get", "/page", "--users", "3", "--json"})
	})

	var rep cliReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("parse report json: %v\n%s", err, out)
	}
	if rep.Run.Status != "completed" {
		t.Errorf("status = %q, want completed", rep.Run.Status)
	}
	if rep.Stats.Total != 3 {
		t.Errorf("total = %d, want 3 (one request per user)", rep.Stats.Total)
	}
	if got := atomic.LoadInt64(&hits); got != 3 {
		t.Errorf("SUT hits = %d, want 3", got)
	}
}

// TestRunScenarioFileInProcess drives a run from a YAML scenario file.
func TestRunScenarioFileInProcess(t *testing.T) {
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer sut.Close()

	file := filepath.Join(t.TempDir(), "scenario.yaml")
	doc := "target: " + sut.URL + "\nflow:\n  - id: a\n    request: GET /a\nusers: 4\n"
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}

	out := captureStdout(t, func() error {
		return runScenario([]string{file, "--json"})
	})
	var rep cliReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("parse report json: %v\n%s", err, out)
	}
	if rep.Run.Status != "completed" || rep.Stats.Total != 4 {
		t.Errorf("got status=%q total=%d, want completed/4", rep.Run.Status, rep.Stats.Total)
	}
}

// TestRunScenarioFileAuthInProcess drives `tmula run scenario.yaml` where the
// scenario carries an auth block, and asserts the in-process run actually sends
// the pool's bearer tokens to the SUT — the end-to-end proof that a credential
// secret survives to the runtime (it cannot cross the wire, json:"-"), so the CLI
// authenticates without the web UI.
func TestRunScenarioFileAuthInProcess(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]int{}
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.Header.Get("Authorization")]++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer sut.Close()

	file := filepath.Join(t.TempDir(), "scenario.yaml")
	doc := "target: " + sut.URL + "\n" +
		"users: 2\n" +
		"flow:\n" +
		"  - id: a\n" +
		"    request: GET /a\n" +
		"    headers:\n" +
		"      Authorization: \"Bearer {{.token}}\"\n" +
		"auth:\n" +
		"  users:\n" +
		"    - subject: alice\n" +
		"      token: tok-alice\n" +
		"    - subject: bob\n" +
		"      token: tok-bob\n"
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}

	out := captureStdout(t, func() error {
		return runScenario([]string{file, "--json"})
	})
	var rep cliReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("parse report json: %v\n%s", err, out)
	}
	if rep.Run.Status != "completed" || rep.Stats.Total != 2 {
		t.Fatalf("got status=%q total=%d, want completed/2", rep.Run.Status, rep.Stats.Total)
	}

	mu.Lock()
	defer mu.Unlock()
	// Two users, two pool entries: user 0 -> tok-alice, user 1 -> tok-bob.
	if seen["Bearer tok-alice"] != 1 || seen["Bearer tok-bob"] != 1 {
		t.Errorf("auth headers seen = %v, want one each of tok-alice and tok-bob", seen)
	}
}

// TestRunLoginAuthInProcess drives a login (token-minting) scenario end to end
// against an httptest SUT in-process: the CLI mints a token from the login flow and
// the protected endpoint sees the minted bearer token.
func TestRunLoginAuthInProcess(t *testing.T) {
	var mu sync.Mutex
	var protectedAuths []string
	var loginHits int
	mux := http.NewServeMux()
	mux.HandleFunc("/login", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		loginHits++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "minted-tok", "user": "svc"})
	})
	mux.HandleFunc("/a", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		protectedAuths = append(protectedAuths, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	sut := httptest.NewServer(mux)
	defer sut.Close()

	file := filepath.Join(t.TempDir(), "login.yaml")
	doc := "target: " + sut.URL + "\n" +
		"users: 2\n" +
		"flow:\n" +
		"  - id: a\n" +
		"    request: GET /a\n" +
		"    headers:\n" +
		"      Authorization: \"Bearer {{.token}}\"\n" +
		"auth:\n" +
		"  strategy: login\n" +
		"  login:\n" +
		"    flow:\n" +
		"      - id: login\n" +
		"        request: POST /login\n" +
		"        extract:\n" +
		"          token: access_token\n" +
		"          subject: user\n" +
		"    capture:\n" +
		"      token: token\n" +
		"      subject: subject\n"
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}

	out := captureStdout(t, func() error { return runScenario([]string{file, "--json"}) })
	var rep cliReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("parse report json: %v\n%s", err, out)
	}
	if rep.Run.Status != "completed" || rep.Stats.Total != 2 {
		t.Fatalf("got status=%q total=%d, want completed/2", rep.Run.Status, rep.Stats.Total)
	}
	mu.Lock()
	defer mu.Unlock()
	if loginHits == 0 {
		t.Error("login endpoint was never hit; no token minted")
	}
	for _, a := range protectedAuths {
		if a != "Bearer minted-tok" {
			t.Errorf("protected endpoint saw %q, want the minted Bearer minted-tok", a)
		}
	}
}

// TestRunLoginRejectedAgainstRemoteEngine pins invariant 8: a login credential
// pool is refused against a remote --engine exactly like a static pool — the minted
// token is a json:"-" secret that cannot cross the wire, so the run must stay
// in-process.
func TestRunLoginRejectedAgainstRemoteEngine(t *testing.T) {
	eng := fakeEngine("completed", "")
	defer eng.Close()

	file := filepath.Join(t.TempDir(), "login.yaml")
	doc := "target: http://sut.invalid\n" +
		"users: 1\n" +
		"flow:\n" +
		"  - id: a\n" +
		"    request: GET /a\n" +
		"auth:\n" +
		"  strategy: login\n" +
		"  login:\n" +
		"    flow:\n" +
		"      - id: login\n" +
		"        request: POST /login\n" +
		"        extract:\n" +
		"          token: access_token\n" +
		"    capture:\n" +
		"      token: token\n"
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}

	_, err := captureStdoutErr(t, func() error { return runScenario([]string{file, "--engine", eng.URL}) })
	if err == nil {
		t.Fatal("a login pool against a remote --engine must be rejected")
	}
	if !strings.Contains(err.Error(), "without --engine") {
		t.Errorf("rejection = %v, want the secret-cannot-cross-the-wire message", err)
	}
}

// Two braces are the one text that can't simply be written down. The way around that, which
// an error recommends, has to work wherever a step can hold a text.
func TestBracesArriveAsTheyAre(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	sut := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		got[r.URL.Path] = r.Header.Get("X-T") + string(body)
	}))
	defer sut.Close()

	_, err := captureStdoutErr(t, func() error {
		return runScenario([]string{"--target", sut.URL, "--get", "/{{}}", "--users", "1"})
	})
	if err == nil {
		t.Fatal("nothing between the braces, and no error")
	}
	advice := regexp.MustCompile(`write (\S+)$`).FindStringSubmatch(err.Error())
	if advice == nil {
		t.Fatalf("no advice in %q", err)
	}
	file := filepath.Join(t.TempDir(), "braces.yaml")
	doc := strings.ReplaceAll(`flow:
  - { id: fields, request: POST /fields, body: { t: 'HEREx}}' } }
  - { id: text, request: POST /text, body: '{"t":"HEREx}}"}' }
  - { id: header, request: POST /header, headers: { X-T: 'HEREx}}' } }
users: 1
target: `, "HERE", advice[1]) + sut.URL
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := captureStdoutErr(t, func() error { return runScenario([]string{file}) }); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	delete(got, "/") // before a run, somebody looks whether the server is there
	if want := map[string]string{"/fields": `{"t":"{{x}}"}`, "/text": `{"t":"{{x}}"}`, "/header": "{{x}}"}; !maps.Equal(got, want) {
		t.Errorf("the server got %q, want %q", got, want)
	}
}

// TestRunFailOnFindings: what is wrong with the server fails the command only for those
// who ask for that.
func TestRunFailOnFindings(t *testing.T) {
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer sut.Close()

	_, err := captureStdoutErr(t, func() error {
		return runScenario([]string{"--target", sut.URL, "--get", "/", "--users", "5", "--fail-on-findings"})
	})
	if !errors.Is(err, errFindings) {
		t.Fatalf("err = %v, want errFindings", err)
	}

	// Same run without the flag must not error.
	captureStdout(t, func() error {
		return runScenario([]string{"--target", sut.URL, "--get", "/", "--users", "5"})
	})
}

func TestRunScenarioArgErrors(t *testing.T) {
	if err := runScenario([]string{}); err == nil {
		t.Error("no scenario file and no flags should error")
	}
	if err := runScenario([]string{"--get", "/"}); err == nil {
		t.Error("single-endpoint mode without --target should error")
	}
}

// TestRunFailedStatusNoKillReason covers the failed/killed terminal-state error:
// a "failed" run usually carries no kill reason, so the error must end without a
// dangling colon; a "killed" run with a reason keeps it.
func TestRunFailedStatusNoKillReason(t *testing.T) {
	failed := fakeEngine("failed", "")
	defer failed.Close()
	_, err := captureStdoutErr(t, func() error {
		return runScenario([]string{"--target", "http://sut.invalid", "--yes", "--get", "/", "--engine", failed.URL})
	})
	if err == nil {
		t.Fatal("failed run should return an error")
	}
	if got := err.Error(); got != "the run failed" {
		t.Errorf("error = %q, want %q (no dangling colon for an empty kill reason)", got, "the run failed")
	}

	killed := fakeEngine("killed", "circuit breaker tripped")
	defer killed.Close()
	_, err = captureStdoutErr(t, func() error {
		return runScenario([]string{"--target", "http://sut.invalid", "--yes", "--get", "/", "--engine", killed.URL})
	})
	if err == nil {
		t.Fatal("killed run should return an error")
	}
	if got := err.Error(); got != "the run was stopped before its end: circuit breaker tripped" {
		t.Errorf("error = %q, want the reason appended", got)
	}
}

// TestHTTPClientHasTimeout guards fix: the report-poll loop must use a dedicated
// client with a per-request timeout, not http.DefaultClient (which has none), so
// a single stalled connection cannot hang the poll past the run timeout.
func TestHTTPClientHasTimeout(t *testing.T) {
	if httpClient == http.DefaultClient {
		t.Fatal("poll loop must not use http.DefaultClient (no timeout)")
	}
	if httpClient.Timeout <= 0 {
		t.Errorf("httpClient.Timeout = %v, want a positive per-request bound", httpClient.Timeout)
	}
}

// TestDoJSONReadErrorIsNetworkError covers fix: a body read that fails midway
// must surface as a clear "read response" network error, not fall through into a
// confusing JSON decode error. A handler that under-delivers its Content-Length
// (then the connection drops) triggers an io.ReadAll error.
func TestDoJSONReadErrorIsNetworkError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1024") // promise more than we send
		_, _ = io.WriteString(w, `{"id":"x"`)    // partial body, then close
		if hj, ok := w.(http.Hijacker); ok {
			conn, _, err := hj.Hijack()
			if err == nil {
				_ = conn.Close() // abrupt close mid-body -> ReadAll errors
			}
		}
	}))
	defer srv.Close()

	var out struct {
		ID string `json:"id"`
	}
	err := getJSON(context.Background(), srv.URL, &out)
	if err == nil {
		t.Fatal("a truncated body should error")
	}
	if !strings.Contains(err.Error(), "read response") {
		t.Errorf("error = %q, want a clear read/network error (not a decode error)", err)
	}
}

// recordingEngine is fakeEngine that also captures the raw create-experiment
// request body, so a test can assert exactly what the CLI shipped to a remote
// engine (e.g. a reference-only credential source, never a secret).
func recordingEngine(t *testing.T, status string) (*httptest.Server, *[]byte) {
	t.Helper()
	var body []byte
	mux := http.NewServeMux()
	mux.HandleFunc("/api/experiments", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = b
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "exp-1"})
	})
	mux.HandleFunc("/api/experiments/exp-1/run", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"runId": "run-1"})
	})
	mux.HandleFunc("/api/runs/run-1/report", func(w http.ResponseWriter, _ *http.Request) {
		var rep cliReport
		rep.Run.ID = "run-1"
		rep.Run.Status = status
		_ = json.NewEncoder(w).Encode(rep)
	})
	return httptest.NewServer(mux), &body
}

// TestRunSourcePoolShipsReferenceToEngine pins PR6: a SOURCE-backed auth pool is
// allowed against a remote --engine and ships only its reference-only SourceRef —
// the engine's workers resolve it locally. The create-experiment body the CLI
// posts must carry credentialPool.source (file + format) and NO inline entries or
// secret, and the credential file need not even be read by the CLI.
func TestRunSourcePoolShipsReferenceToEngine(t *testing.T) {
	eng, body := recordingEngine(t, "completed")
	defer eng.Close()

	dir := t.TempDir()
	// Note: we deliberately do NOT create creds.csv — the CLI must ship the
	// reference without reading the file when targeting a remote engine.
	file := filepath.Join(dir, "scenario.yaml")
	doc := "target: http://sut.invalid\n" +
		"users: 4\n" +
		"flow:\n" +
		"  - id: a\n" +
		"    request: GET /a\n" +
		"auth:\n" +
		"  source:\n" +
		"    file: creds.csv\n" +
		"    format: csv\n"
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}

	if _, err := captureStdoutErr(t, func() error { return runScenario([]string{file, "--yes", "--engine", eng.URL}) }); err != nil {
		t.Fatalf("a source pool against --engine must be accepted, got: %v", err)
	}

	if body == nil || len(*body) == 0 {
		t.Fatal("the CLI did not post a create-experiment body")
	}
	var sent struct {
		CredentialPool *struct {
			Strategy string `json:"strategy"`
			Entries  []struct {
				Subject string `json:"subject"`
			} `json:"entries"`
			Source *struct {
				File   string `json:"file"`
				Format string `json:"format"`
			} `json:"source"`
		} `json:"credentialPool"`
	}
	if err := json.Unmarshal(*body, &sent); err != nil {
		t.Fatalf("decode shipped spec: %v", err)
	}
	if sent.CredentialPool == nil {
		t.Fatal("the shipped spec carries no credential pool")
	}
	if sent.CredentialPool.Source == nil {
		t.Fatal("the shipped pool must carry a reference-only source")
	}
	if sent.CredentialPool.Source.File != "creds.csv" || sent.CredentialPool.Source.Format != "csv" {
		t.Errorf("source reference not shipped faithfully: %+v", sent.CredentialPool.Source)
	}
	if len(sent.CredentialPool.Entries) != 0 {
		t.Error("the shipped pool must NOT carry inline entries (no secret crosses the wire)")
	}
	// Defense in depth: the raw body must not contain a token field at all.
	if strings.Contains(string(*body), "\"token\"") {
		t.Errorf("the shipped body must contain no token bytes: %s", *body)
	}
}

// TestRejectedTokensInTheReport: a run in which the server refuses everybody says that a
// token may be to blame, and one with answers says nothing about it.
func TestRejectedTokensInTheReport(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusUnauthorized} {
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		defer target.Close()
		rep := parseReport(t, captureStdout(t, func() error {
			return runScenario([]string{"--target", target.URL, "--get", "/", "--users", "5", "--json"})
		}))
		if status == http.StatusOK {
			if len(rep.Notes) > 0 {
				t.Errorf("nothing was refused, but it says %v", rep.Notes)
			}
			continue
		}
		if len(rep.Notes) != 1 || !strings.Contains(rep.Notes[0]["en"], "token") || !strings.Contains(rep.Notes[0]["ko"], "토큰") {
			t.Errorf("the report should mention the token, got %v", rep.Notes)
		}
	}
}

// authSeenSUT returns an httptest SUT that records each Authorization header it
// sees (under a mutex) and always 200s, plus accessors for the test to assert
// what bearer tokens reached it.
func authSeenSUT(t *testing.T) (*httptest.Server, func() map[string]int) {
	t.Helper()
	var mu sync.Mutex
	seen := map[string]int{}
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.Header.Get("Authorization")]++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(sut.Close)
	return sut, func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		out := make(map[string]int, len(seen))
		for k, v := range seen {
			out[k] = v
		}
		return out
	}
}

// authSourceScenario writes a scenario that sends "Bearer {{.token}}" but
// declares NO auth block, so the only credentials a run can carry come from the
// --auth-source flag. Returns the scenario file path.
func authSourceScenario(t *testing.T, target string, users int) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "scenario.yaml")
	doc := "target: " + target + "\n" +
		"users: " + itoa(users) + "\n" +
		"flow:\n" +
		"  - id: a\n" +
		"    request: GET /a\n" +
		"    headers:\n" +
		"      Authorization: \"Bearer {{.token}}\"\n"
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}
	return file
}

func itoa(n int) string { return strconv.Itoa(n) }

// TestRunAuthSourceFileFlag pins TASK 1: --auth-source file:<path> attaches an
// external credential pool to a scenario that declares no auth, resolving the
// file in-process (the secret never crosses the wire) and authenticating the run.
// The format is inferred from the .csv extension.
func TestRunAuthSourceFileFlag(t *testing.T) {
	sut, seenFn := authSeenSUT(t)

	dir := t.TempDir()
	pool := filepath.Join(dir, "pool.csv")
	if err := os.WriteFile(pool, []byte("subject,token\nalice,tok-alice\nbob,tok-bob\n"), 0o644); err != nil {
		t.Fatalf("write pool: %v", err)
	}
	file := authSourceScenario(t, sut.URL, 2)

	out := captureStdout(t, func() error {
		return runScenario([]string{file, "--auth-source", "file:" + pool, "--json"})
	})
	var rep cliReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("parse report json: %v\n%s", err, out)
	}
	if rep.Run.Status != "completed" || rep.Stats.Total != 2 {
		t.Fatalf("got status=%q total=%d, want completed/2", rep.Run.Status, rep.Stats.Total)
	}
	seen := seenFn()
	if seen["Bearer tok-alice"] != 1 || seen["Bearer tok-bob"] != 1 {
		t.Errorf("auth headers seen = %v, want one each of tok-alice and tok-bob", seen)
	}
}

// TestRunAuthSourceEnvFlag pins that --auth-source env:VAR reads the pool from an
// environment variable. The tokens format (one secret per line) is explicit here.
func TestRunAuthSourceEnvFlag(t *testing.T) {
	sut, seenFn := authSeenSUT(t)
	t.Setenv("TMULA_TEST_CREDS", "tok-x\ntok-y\n")
	file := authSourceScenario(t, sut.URL, 2)

	out := captureStdout(t, func() error {
		return runScenario([]string{file, "--auth-source", "env:TMULA_TEST_CREDS", "--auth-format", "tokens", "--json"})
	})
	var rep cliReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("parse report json: %v\n%s", err, out)
	}
	if rep.Run.Status != "completed" || rep.Stats.Total != 2 {
		t.Fatalf("got status=%q total=%d, want completed/2", rep.Run.Status, rep.Stats.Total)
	}
	seen := seenFn()
	if seen["Bearer tok-x"] != 1 || seen["Bearer tok-y"] != 1 {
		t.Errorf("auth headers seen = %v, want one each of tok-x and tok-y", seen)
	}
}

// TestRunAuthSourceOverridesScenarioAuth pins the documented precedence: when the
// scenario ALSO declares an auth block, the --auth-source flag wins — the run
// authenticates with the flag's pool, not the file's.
func TestRunAuthSourceOverridesScenarioAuth(t *testing.T) {
	sut, seenFn := authSeenSUT(t)

	dir := t.TempDir()
	pool := filepath.Join(dir, "pool.csv")
	if err := os.WriteFile(pool, []byte("subject,token\nflagged,tok-from-flag\n"), 0o644); err != nil {
		t.Fatalf("write pool: %v", err)
	}
	file := filepath.Join(dir, "scenario.yaml")
	doc := "target: " + sut.URL + "\n" +
		"users: 1\n" +
		"flow:\n" +
		"  - id: a\n" +
		"    request: GET /a\n" +
		"    headers:\n" +
		"      Authorization: \"Bearer {{.token}}\"\n" +
		"auth:\n" +
		"  users:\n" +
		"    - subject: scenario\n" +
		"      token: tok-from-scenario\n"
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}

	out := captureStdout(t, func() error {
		return runScenario([]string{file, "--auth-source", "file:" + pool, "--json"})
	})
	var rep cliReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("parse report json: %v\n%s", err, out)
	}
	if rep.Run.Status != "completed" {
		t.Fatalf("status = %q, want completed", rep.Run.Status)
	}
	seen := seenFn()
	if seen["Bearer tok-from-flag"] == 0 {
		t.Errorf("flag pool token never reached the SUT; seen = %v", seen)
	}
	if seen["Bearer tok-from-scenario"] != 0 {
		t.Errorf("scenario auth block was used despite --auth-source override; seen = %v", seen)
	}
}

// TestTheTokensGoBeforeTheOneInTheSteps: the steps have the login of whoever made the file or
// copied the request. With a token for everybody at hand, nobody comes as that person, and the
// server gets the header in the form it had.
func TestTheTokensGoBeforeTheOneInTheSteps(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	pool := write("pool.csv", "subject,token\nalice,tok-alice\nbob,tok-bob\n")
	sut, seenFn := authSeenSUT(t)
	fixed := write("scenario.yaml", "target: "+sut.URL+"\nflow:\n  - {id: a, request: GET /a, headers: {authorization: Token mine}}\n")
	pasted := write("mine.txt", "curl '"+sut.URL+"/a' -H 'authorization: Token mine' -H 'cookie: sid=mine'")
	const note = "The visitors used the logins given under auth, not the one that is written in the steps (Authorization)."
	for _, args := range [][]string{{fixed}, {"--target", sut.URL, "--get", "/a", "--curl", pasted}} {
		earlier := seenFn()
		var out string
		before, err := captureStderr(t, func() (err error) {
			out, err = captureStdoutErr(t, func() error { return runScenario(append(args, "--users", "2", "--auth-source", "file:"+pool)) })
			return err
		})
		if err != nil {
			t.Fatalf("%v: %v\n%s%s", args, err, before, out)
		}
		seen := seenFn()
		if a, b := seen["Token tok-alice"]-earlier["Token tok-alice"], seen["Token tok-bob"]-earlier["Token tok-bob"]; a != 1 || b != 1 || seen["Token mine"] != 0 {
			t.Errorf("%v: headers seen: %v, want one more of alice and of bob", args, seen)
		}
		if said := strings.Join(strings.Fields(out), " "); !strings.Contains(strings.ToLower(said), strings.ToLower(note)) {
			t.Errorf("%v: the answer should say whose logins were used\n%s", args, out)
		}
		// Only the cookie is the same for all.
		if pasted := len(args) > 1; strings.Contains(before, "goes with every step") != pasted || strings.Contains(before, "(Cookie)") != pasted {
			t.Errorf("%v: %s", args, before)
		}
	}
}

// TestRunAuthSourceErrors covers the clear-failure paths: a malformed flag form
// (no scheme), an unknown scheme, a missing file, and an unset env var must each
// error before or during expansion rather than silently running unauthenticated.
func TestRunAuthSourceErrors(t *testing.T) {
	sut, _ := authSeenSUT(t)
	file := authSourceScenario(t, sut.URL, 1)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"the token itself", []string{file, "--auth-source", "s3cret"}, "takes env:TOKEN"},
		{"unknown scheme", []string{file, "--auth-source", "vault:s3cret"}, "takes env:TOKEN"},
		{"no name", []string{file, "--auth-source", "env:"}, "takes env:TOKEN"},
		{"missing file", []string{file, "--auth-source", "file:/no/such/pool.csv"}, `there is no file "/no/such/pool.csv"`},
		{"unset env", []string{file, "--auth-source", "env:s3cret"}, "names a variable that is empty"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := captureStdoutErr(t, func() error { return runScenario(c.args) })
			if err == nil {
				t.Fatalf("%s: expected an error, got nil", c.name)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: error = %q, want it to mention %q", c.name, err, c.want)
			}
			if strings.Contains(err.Error(), "s3cret") {
				t.Errorf("%s: the error repeats what may be a token: %q", c.name, err)
			}
		})
	}
}

// TestAuthSourceNextDoor: the file may lie anywhere, also above the current folder.
func TestAuthSourceNextDoor(t *testing.T) {
	dir := t.TempDir()
	here := filepath.Join(dir, "here")
	if err := os.Mkdir(here, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tokens.txt"), []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(here)
	pool, err := resolveAuthSourceFlag("file:../tokens.txt", "", english)
	if err != nil || len(pool.Entries) != 2 {
		t.Errorf("pool = %v, %v; want the two tokens", pool, err)
	}
}

// TestRunInlinePoolStillRejectedAgainstEngine pins that an INLINE-entries pool is
// still refused against a remote --engine (its secret cannot cross the wire),
// even though a source pool now may.
func TestRunInlinePoolStillRejectedAgainstEngine(t *testing.T) {
	eng := fakeEngine("completed", "")
	defer eng.Close()

	file := filepath.Join(t.TempDir(), "scenario.yaml")
	doc := "target: http://sut.invalid\n" +
		"users: 1\n" +
		"flow:\n" +
		"  - id: a\n" +
		"    request: GET /a\n" +
		"auth:\n" +
		"  users:\n" +
		"    - subject: u0\n" +
		"      token: secret-0\n"
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}

	_, err := captureStdoutErr(t, func() error { return runScenario([]string{file, "--engine", eng.URL}) })
	if err == nil {
		t.Fatal("an inline credential pool against a remote --engine must be rejected")
	}
	if !strings.Contains(err.Error(), "without --engine") {
		t.Errorf("the refusal should say what to do, got: %v", err)
	}
}

// TestTookTooLong: the advice is always the same, but where every visitor signs in
// first, that is most likely what took the time.
func TestTookTooLong(t *testing.T) {
	for strategy, signsIn := range map[domain.CredentialStrategy]bool{
		domain.CredLogin: true, domain.CredBootstrapSignup: true, domain.CredPool: false,
	} {
		spec := api.RunSpec{CredentialPool: &domain.CredentialPool{ID: "p", Strategy: strategy}, UserCount: 5000}
		got := tookTooLong(english, 30*time.Second, spec).Error()
		if !strings.Contains(got, "not over after 30s") || !strings.Contains(got, "--timeout") {
			t.Errorf("%s: want the limit and how to raise it, got %q", strategy, got)
		}
		if said := strings.Contains(got, "sign in 5,000 visitors first, 16 at a time"); said != signsIn {
			t.Errorf("%s: names the sign-ins = %v, want %v: %q", strategy, said, signsIn, got)
		}
		// Visitors who keep coming sign in on arrival.
		spec.Probe = &domain.Probe{}
		if got := tookTooLong(english, 30*time.Second, spec).Error(); strings.Contains(got, "sign in") {
			t.Errorf("%s: nobody signs in first here: %q", strategy, got)
		}
	}
}
