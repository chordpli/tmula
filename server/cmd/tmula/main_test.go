package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

// TestMain keeps the tests out of the developer's own folder of results, and away from
// the language of their terminal.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "tmula-test-")
	if err != nil {
		panic(err)
	}
	for name, value := range map[string]string{
		"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config"), "LC_ALL": "en_US.UTF-8", "GITHUB_STEP_SUMMARY": "",
	} {
		os.Setenv(name, value)
	}
	os.Unsetenv("CLAUDECODE") // whoever runs the tests is not who runs the commands in them
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// TestRunVersion: each way of asking prints the version and nothing else, and starts
// nothing.
func TestRunVersion(t *testing.T) {
	for _, word := range []string{"version", "--version", "-version", "-v"} {
		out := captureStdout(t, func() error { return run([]string{word}) })
		if out != version+"\n" {
			t.Errorf("tmula %s printed %q, want %q", word, out, version+"\n")
		}
	}
}

// TestUnknownCommand: a typo is an error with a way out. It used to start a server.
func TestUnknownCommand(t *testing.T) {
	dir := t.TempDir()
	notes := filepath.Join(dir, "notes")
	if err := os.WriteFile(notes, []byte("buy milk"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"rnu"}, `unknown command "rnu". Did you mean "run"?`},
		{[]string{"frobnicate"}, `unknown command "frobnicate". All commands: tmula help`},
		{[]string{"help", "dmeo"}, `Did you mean "demo"?`},
		{[]string{"acess.log"}, `there is no file "acess.log"`},
		{[]string{dir}, "is a folder"},
		{[]string{notes}, "is nothing tmula can read"},
		{[]string{"http://localhost:3000"}, " access.log --target http://localhost:3000"},
		{[]string{"--prot", "80"}, "unknown flag --prot. All flags: tmula serve --help"},
		{[]string{"rnu", "--lang", "ko"}, `"rnu" 명령은 없어요. 혹시 "run"인가요?`},
	} {
		err := run(c.args)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("tmula %s: err = %v, want it to say %q", strings.Join(c.args, " "), err, c.want)
		}
		if code := exitCode(err, english); code != 1 {
			t.Errorf("tmula %s: exit code %d, want 1", strings.Join(c.args, " "), code)
		}
	}
}

// TestExitCode pins what scripts and the GitHub action rely on, and how mistakes look.
func TestExitCode(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		l    lang
		code int
		said string
	}{
		{"success", nil, english, 0, ""},
		{"help", flag.ErrHelp, english, 0, ""},
		{"the screen says it already", errSaid, english, 1, ""},
		{"a mistake", errors.New("there is no file \"a\""), english, 1, "error: there is no file \"a\"\n"},
		{"no engine", notRunning(english, "http://localhost:9", fmt.Errorf("create experiment: %w", &net.OpError{Op: "dial", Err: errors.New("refused")})), english, 1,
			"error: no tmula answers at http://localhost:9. Start one there with: tmula serve\n"},
		{"an engine that says no", notRunning(english, "http://localhost:9", errors.New("create experiment: 400")), english, 1, "error: create experiment: 400\n"},
		{"in Korean", errors.New("파일이 없어요"), korean, 1, "오류: 파일이 없어요\n"},
		{"package names stay inside", fmt.Errorf("a.yaml: %w", errors.New("api: scenariofile: no steps")), english, 1, "error: a.yaml: no steps\n"},
		{"addresses stay whole", errors.New("GET /store: refused"), english, 1, "error: GET /store: refused\n"},
		{"findings", codedError{errFindings, "exit code 2: GET / fails"}, english, 2, "exit code 2: GET / fails\n"},
		{"new findings", codedError{errNewFindings, "exit code 3: GET / fails"}, english, 3, "exit code 3: GET / fails\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var code int
			said, _ := captureStderr(t, func() error { code = exitCode(c.err, c.l); return nil })
			if code != c.code || said != c.said {
				t.Errorf("exit code %d and %q, want %d and %q", code, said, c.code, c.said)
			}
		})
	}
}

func TestRunInvalidRole(t *testing.T) {
	if err := run([]string{"--role", "bogus"}); err == nil {
		t.Fatal("expected error for invalid role, got nil")
	}
}

// TestWhereResultsAreKept: in tmula's own folder, in a file, or nowhere, and the same for
// every role. "none" was once a file with that name for a master.
func TestWhereResultsAreKept(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, role := range []domain.Role{domain.RoleLocal, domain.RoleMaster} {
		for where, kept := range map[string]bool{"": true, "none": false, filepath.Join(dir, string(role)+".json"): true} {
			id := domain.ID("run-" + string(role))
			for start := range 2 {
				st, closeStore, err := setupStore(role, where, "", english)
				if err != nil {
					t.Fatalf("%s, %q: %v", role, where, err)
				}
				_, err = st.GetRun(id)
				if found := err == nil; found != (kept && start == 1) {
					t.Errorf("%s, %q, start %d: the run is there = %v", role, where, start, found)
				}
				if err := st.SaveRun(domain.RunExecution{ID: id, Status: domain.RunCompleted}); err != nil {
					t.Fatal(err)
				}
				closeStore()
			}
		}
	}
	if _, err := os.Stat("none"); err == nil {
		t.Error(`"none" is a file now`)
	}
}

// TestSetupStoreLocalSnapshotRoundTrip: with a --store path, the closer writes a
// snapshot and a fresh setup loads it, so a local restart keeps run history. A
// missing file on first start is not an error.
func TestSetupStoreLocalSnapshotRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snap.json")

	first, closeFirst, err := setupStore(domain.RoleLocal, path, "", english)
	if err != nil {
		t.Fatalf("setupStore (first, missing file): %v", err)
	}
	if err := first.SaveRun(domain.RunExecution{ID: "r1", Status: domain.RunCompleted}); err != nil {
		t.Fatalf("save run: %v", err)
	}
	closeFirst() // writes the snapshot

	second, closeSecond, err := setupStore(domain.RoleLocal, path, "", english)
	if err != nil {
		t.Fatalf("setupStore (second, existing file): %v", err)
	}
	defer closeSecond()
	if r, err := second.GetRun("r1"); err != nil || r.Status != domain.RunCompleted {
		t.Errorf("reloaded run = %+v, %v; history did not survive restart", r, err)
	}
}

// TestSetupStoreLeavesAnUnreadableFileAlone: tmula writes its results over this file
// when it ends. If it could not read them at the start, that would be the end of them.
func TestSetupStoreLeavesAnUnreadableFileAlone(t *testing.T) {
	dir := t.TempDir()
	cut := filepath.Join(dir, "cut.json")
	secret := filepath.Join(dir, "secret.json")
	for _, file := range []string{cut, secret} {
		if err := os.WriteFile(file, []byte(`{"runs": [{"id": "r1", "sta`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(secret, 0); err != nil {
		t.Fatal(err)
	}
	whys := map[string]string{cut: "unexpected end of JSON input", secret: "permission denied", dir: "is a directory"}
	if _, err := os.ReadFile(secret); err == nil {
		delete(whys, secret) // root may read everything
	}
	for file, why := range whys {
		for l, advice := range map[lang]string{english: "Move it away or choose another file with --store", korean: "--store로 다른 파일을 고르세요"} {
			_, closeStore, err := setupStore(domain.RoleLocal, file, "", l)
			closeStore()
			if err == nil {
				t.Fatalf("%s was accepted as an empty store", file)
			}
			for _, want := range []string{file, why, advice} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s: err = %v, want it to say %q", l, err, want)
				}
			}
			if strings.Count(err.Error(), file) > 1 {
				t.Errorf("%s: the file is named twice: %v", l, err)
			}
		}
	}
	// The command that would have written the file ends with the same error.
	err := run([]string{"serve", "--store", cut, "--addr", "127.0.0.1:0"})
	if err == nil || !strings.Contains(err.Error(), cut) {
		t.Errorf("tmula serve --store: err = %v, want it to name the file", err)
	}
	if after, err := os.ReadFile(cut); err != nil || string(after) != `{"runs": [{"id": "r1", "sta` {
		t.Errorf("the file now holds %q (%v), want it untouched", after, err)
	}
}

// Another web site must not put the console into an invisible frame and let the user click
// in there.
func TestTheConsoleCannotBeFramed(t *testing.T) {
	_, handler := newEngineServer(domain.RoleLocal)
	for _, path := range []string{"/", "/api/runs", "/healthz"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil))
		if h := rec.Header(); rec.Code != http.StatusOK || h.Get("X-Frame-Options") != "DENY" ||
			h.Get("Content-Security-Policy") != "frame-ancestors 'none'" || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: %d %v", path, rec.Code, h)
		}
	}
}

// TestEngineImportStatsWiredE2E is the regression guard for the production
// import wiring: a review found it referenced only by the api
// package's own tests while both real servers (serve and `tmula demo`) still
// registered the legacy importer, so POST /api/import never returned stats and
// the web coverage panel stayed invisible. Both servers now assemble their
// engine through newEngineServer, so POSTing a real access log to that exact
// surface proves the coverage report ships in production, not just in stubs.
func TestEngineImportStatsWiredE2E(t *testing.T) {
	_, handler := newEngineServer(domain.RoleLocal)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	logData := sampleAccessLog + "definitely not an access log line\n"
	resp, err := http.Post(ts.URL+"/api/import", "text/plain", strings.NewReader(logData))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 200; body: %s", resp.StatusCode, body)
	}
	var got struct {
		Start string `json:"start"`
		Stats *struct {
			Format         string `json:"format"`
			Requests       int    `json:"requests"`
			Skipped        int    `json:"skipped"`
			Sessions       int    `json:"sessions"`
			Clients        int    `json:"clients"`
			SkippedSamples []struct {
				Line   int         `json:"line"`
				Text   string      `json:"text"`
				Reason domain.Text `json:"reason"`
			} `json:"skippedSamples"`
		} `json:"stats"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Start == "" {
		t.Error("imported spec has no start node")
	}
	if got.Stats == nil {
		t.Fatal("stats missing: the production server is not wired with the stats-aware importer")
	}
	if got.Stats.Requests != 3 || got.Stats.Sessions != 2 || got.Stats.Clients != 2 {
		t.Errorf("stats = %+v, want requests/sessions/clients = 3/2/2", got.Stats)
	}
	if got.Stats.Format != "combined" {
		t.Errorf("stats.format = %q, want combined", got.Stats.Format)
	}
	if got.Stats.Skipped != 1 || len(got.Stats.SkippedSamples) != 1 {
		t.Fatalf("skipped = %d with %d sample(s), want the garbage line counted and sampled",
			got.Stats.Skipped, len(got.Stats.SkippedSamples))
	}
	if s := got.Stats.SkippedSamples[0]; s.Line != 4 || s.Reason[domain.Korean] == "" {
		t.Errorf("skipped sample = %+v, want line 4 with a reason", s)
	}
}

func TestResolveDSN(t *testing.T) {
	if got := resolveDSN("flag-dsn"); got != "flag-dsn" {
		t.Errorf("flag should win: got %q", got)
	}
	t.Setenv("TMULA_DB_DSN", "env-dsn")
	if got := resolveDSN(""); got != "env-dsn" {
		t.Errorf("env should be used when flag blank: got %q", got)
	}
	if got := resolveDSN("  flag  "); got != "  flag  " {
		t.Errorf("non-blank flag should win verbatim: got %q", got)
	}
}
