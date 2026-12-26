package main

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/chordpli/tmula/server/internal/bench"
)

// TestBenchSingleEndpointInProcess drives `tmula bench --target ... --get /`
// end to end against an httptest SUT and asserts that the result has
// TotalRequests > 0 and a finite AchievedRPS.
func TestBenchSingleEndpointInProcess(t *testing.T) {
	var hits int64
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt64(&hits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer sut.Close()

	out, err := captureStdoutErr(t, func() error {
		return runBench([]string{
			"--target", sut.URL,
			"--get", "/",
			"--users", "5",
			"--max-steps", "1",
			"--for", "1",
			"--timeout", "5s",
			"--json",
		})
	})
	if err != nil {
		t.Fatalf("runBench: %v\noutput:\n%s", err, out)
	}

	var result bench.Result
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("parse bench result JSON: %v\n%s", err, out)
	}
	if result.TotalRequests <= 0 {
		t.Errorf("TotalRequests = %d, want > 0", result.TotalRequests)
	}
	if math.IsNaN(result.AchievedRPS) || math.IsInf(result.AchievedRPS, 0) {
		t.Errorf("AchievedRPS = %v, want a finite value", result.AchievedRPS)
	}
	if result.TotalRequests != int(atomic.LoadInt64(&hits)) || result.DurationMs < 1000 {
		t.Errorf("%d requests in %.0f ms were counted, the server saw %d", result.TotalRequests, result.DurationMs, hits)
	}
	if result.TargetConcurrency != 5 {
		t.Errorf("TargetConcurrency = %d, want 5", result.TargetConcurrency)
	}
}

// TestBenchScenarioFileInProcess drives bench from a YAML scenario file.
func TestBenchScenarioFileInProcess(t *testing.T) {
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer sut.Close()

	file := filepath.Join(t.TempDir(), "scenario.yaml")
	doc := "target: " + sut.URL + "\nflow:\n  - id: a\n    request: GET /a\nusers: 3\n"
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}

	out, err := captureStdoutErr(t, func() error {
		return runBench([]string{file, "--users", "3", "--for", "1", "--max-steps", "1", "--json"})
	})
	if err != nil {
		t.Fatalf("runBench: %v\noutput:\n%s", err, out)
	}

	var result bench.Result
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("parse bench result JSON: %v\n%s", err, out)
	}
	if result.TotalRequests <= 0 {
		t.Errorf("TotalRequests = %d, want > 0", result.TotalRequests)
	}
}

// TestBenchTakesTheFileAtItsWord: bench once sent the steps under skip, and did without
// the ones with a placeholder it could not read.
func TestBenchTakesTheFileAtItsWord(t *testing.T) {
	var kept, skipped atomic.Int64
	sut := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" {
			kept.Add(1)
		} else {
			skipped.Add(1)
		}
	}))
	defer sut.Close()
	file := filepath.Join(t.TempDir(), "scenario.yaml")
	bench := func(rest string) error {
		doc := "target: " + sut.URL + "\nflow:\n  - {id: a, request: GET /a}\n  - {id: b, request: \"GET /b" + rest
		if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := captureStdoutErr(t, func() error { return runBench([]string{file, "--users", "2", "--for", "1", "--json"}) })
		return err
	}
	if err := bench("\"}\nskip: [b]\n"); err != nil || kept.Load() == 0 || skipped.Load() != 0 {
		t.Errorf("%d requests for a, %d for b, which is under skip: %v", kept.Load(), skipped.Load(), err)
	}
	kept.Store(0)
	if err := bench("/{{id}}\"}\n"); err == nil || !strings.Contains(err.Error(), `step "b": {{id}} can't be filled in`) || kept.Load() != 0 {
		t.Errorf("%d requests, and %v, want none and what is wrong with b", kept.Load(), err)
	}
}

// TestBenchSendsTheLoginOfTheFile: bench has no use for the accounts under auth, so the steps
// go on with whatever the login among them has brought, a token or a cookie.
func TestBenchSendsTheLoginOfTheFile(t *testing.T) {
	var logins, orders, others atomic.Int64
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, _ := r.Cookie("sid")
		switch {
		case r.URL.Path == "/login":
			logins.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "mine"})
			_, _ = io.WriteString(w, `{"access":"mine"}`)
		case cookie != nil && r.Header.Get("Authorization") == "Bearer mine":
			orders.Add(1)
		default:
			others.Add(1)
		}
	}))
	defer sut.Close()
	file := filepath.Join(t.TempDir(), "scenario.yaml")
	doc := "target: " + sut.URL + `
flow:
  - {id: login, request: POST /login, body: {user: me, password: pw}, extract: {access: access}}
  - {id: orders, request: GET /orders, headers: {Authorization: "Bearer {{.access}}"}}
auth:
  strategy: login
  users: [{subject: kim, token: a}, {subject: lee, token: b}]
  login:
    flow: [{id: in, request: POST /login, body: {user: "{{.username}}", password: "{{.password}}"}}]
`
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := captureStdoutErr(t, func() error { return runBench([]string{file, "--users", "2", "--for", "1", "--json"}) })
	if err != nil || logins.Load() == 0 || orders.Load() == 0 || others.Load() != 0 {
		t.Errorf("%d logins, %d requests with the login of the file and %d without it: %v", logins.Load(), orders.Load(), others.Load(), err)
	}
}

// TestBenchArguments: what is missing is asked for, and nothing goes to a server that is
// not here unless somebody says that it may.
func TestBenchArguments(t *testing.T) {
	for _, c := range []struct {
		args string
		want string
	}{
		{"", "what to send?"},
		{"--lang ko", "무엇을 보낼까요?"},
		{"--get /", "where to send it?"},
		{"--get / --post / --target http://127.0.0.1:1", "one request at a time"},
		{"a.yaml b.yaml", "one file at a time"},
		{"missing.yaml", "cannot read missing.yaml"},
		{"--get / --target http://127.0.0.1:1 --users 0", "--users has to be 1 or more"},
		{"--get / --target https://shop.example.com", "shop.example.com is not on this machine, and the run sends as many as this machine can in 5 seconds"},
	} {
		err := runBench(strings.Fields(c.args))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("bench %s: got %v, want %q", c.args, err, c.want)
		}
	}
}

func TestBenchInWords(t *testing.T) {
	for _, c := range []struct {
		l       lang
		r       bench.Result
		want    []string
		without string
	}{
		{english, bench.Result{TargetConcurrency: 50, AchievedRPS: 2058.4, TotalRequests: 6000, DurationMs: 2915, P50: 21, P95: 40, P99: 71},
			[]string{"2,058 requests/s with 50 visitors at once.", "6,000 requests in 2.9 s. Half were answered within 21 ms, 95% within 40 ms, 99% within 71 ms."}, "failed"},
		{english, bench.Result{TargetConcurrency: 1, AchievedRPS: 90, TotalRequests: 1, DurationMs: 11, ErrorRate: 1},
			[]string{"90 requests/s with 1 visitor at once.", "100.0% of them failed."}, "NaN"},
		{korean, bench.Result{TargetConcurrency: 2000, AchievedRPS: 5279, TotalRequests: 20000, DurationMs: 3789, ErrorRate: 0.021},
			[]string{"방문자 2,000명을 한꺼번에 보내니 초당 5,279건이 오갔어요.", "3.8초 동안 20,000건을 보냈어요.", "2.1%는 실패했어요."}, "NaN"},
	} {
		var out strings.Builder
		printBench(&out, c.l, c.r)
		for _, want := range c.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%q is missing in\n%s", want, out.String())
			}
		}
		if strings.Contains(out.String(), c.without) {
			t.Errorf("%q should not be in\n%s", c.without, out.String())
		}
	}
}

// TestRunDispatchStillWorks guards that wiring bench into main.go did not break
// the existing run/init dispatch.
func TestRunDispatchStillWorks(t *testing.T) {
	// --version exercises the serve branch (which exits early), confirming the
	// switch falls through correctly for unrecognized subcommands.
	if err := run([]string{"--version"}); err != nil {
		t.Fatalf("run --version: %v", err)
	}
	// bench with no args should error (not panic or route to serve).
	if err := run([]string{"bench"}); err == nil {
		t.Error("tmula bench with no args should error")
	}
}
