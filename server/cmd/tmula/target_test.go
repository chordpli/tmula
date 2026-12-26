package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/demo"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// demoRun is the run that the sample log becomes, against the given address.
func demoRun(t *testing.T, target string) api.RunSpec {
	t.Helper()
	src := source{kind: kindLog, file: "shop-access.log"}
	var err error
	if src.sc, src.log, err = importScenarioStats(demo.AccessLog, src.kind, src.file); err != nil {
		t.Fatal(err)
	}
	spec, err := (&runOptions{target: target}).build(&src, english)
	if err != nil {
		t.Fatal(err)
	}
	ready, err := spec.Ready()
	if err != nil {
		t.Fatal(err)
	}
	return ready
}

// TestConfirmTarget: `go test` has no terminal, as a CI job has none. A server somewhere
// else then needs --yes, and the message says what it would have got.
func TestConfirmTarget(t *testing.T) {
	for _, own := range []string{"http://127.0.0.1:3000", "http://localhost:3000", "http://192.168.0.12", "http://[::1]:3000"} {
		if err := confirmTarget(context.Background(), demoRun(t, own), "", false, english); err != nil {
			t.Errorf("%s: err = %v, want no question for a machine of one's own", own, err)
		}
	}
	away := demoRun(t, "http://203.0.113.10")
	for l, want := range map[lang][]string{
		english: {"203.0.113.10 is not on this machine", "2 kinds of write requests (POST /cart, POST /checkout)", "up to 73 requests/s", "--yes"},
		korean:  {"203.0.113.10 서버", "쓰기 요청 2종류(POST /cart, POST /checkout)", "초당 73건까지", "--yes"},
	} {
		err := confirmTarget(context.Background(), away, howMany(away, l), false, l)
		if err == nil {
			t.Fatalf("%s: a server elsewhere was accepted without --yes", l)
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: err = %q, want it to contain %q", l, err, w)
			}
		}
	}
}

// TestWhatIsSentAroundTheJourney: a scenario that only looks at a page can still sign up a
// thousand people first. Nobody should learn that from the user table.
func TestWhatIsSentAroundTheJourney(t *testing.T) {
	const page = `
target: http://203.0.113.10
flow:
  - { id: me, request: GET /me, headers: { Authorization: "Bearer {{.token}}" } }
`
	const signUp = `
auth:
  strategy: bootstrap-signup
  signup:
    flow:
      - { id: new, request: POST /users, body: "{}", extract: { token: token, account: id } }
    capture: { token: token, subject: account }
    teardown:
      - { id: gone, request: "DELETE /users/{{.subject}}" }
`
	const logIn = `
auth:
  strategy: login
  users: [{ subject: kim, token: pw }]
  login:
    flow:
      - { id: form, request: GET /login }
      - { id: login, request: POST /login, body: "{}", extract: { token: token } }
`
	const load = "probe: { peakRps: 40 }\n"
	for name, c := range map[string]struct {
		text   string
		en, ko string
	}{
		"only pages": {page + load, "up to 40 requests/s, all of them only reading", "읽기 요청만 초당 40건까지"},
		"sign-ups": {page + load + signUp,
			"2 kinds of write requests (POST /users, DELETE /users/{subject}) and up to 40 requests/s, with a new account for every visitor",
			"쓰기 요청 2종류(POST /users, DELETE /users/{subject})를 포함해 방문자마다 새 계정을 만들면서 초당 40건까지"},
		"accounts that stay": {page + load + strings.Replace(signUp, "bootstrap-signup", "bootstrap-signup\n  keepAccounts: true", 1),
			"1 kind of write request (POST /users) and up to 40 requests/s, with a new account for every visitor",
			"쓰기 요청 1종류(POST /users)를 포함해 방문자마다 새 계정을 만들면서 초당 40건까지"},
		"logins": {page + load + logIn,
			"1 kind of write request (POST /login) and up to 40 requests/s", "쓰기 요청 1종류(POST /login)를 포함해 초당 40건까지"},
		// Not every run looks at how the logins do, but it sends them all the same.
		"a crowd at once": {page + "users: 30\n" + signUp,
			"2 kinds of write requests (POST /users, DELETE /users/{subject}) and 30 visitors at once, with a new account for every visitor",
			"쓰기 요청 2종류(POST /users, DELETE /users/{subject})를 포함해 방문자마다 새 계정을 만들면서 방문자 30명을 한꺼번에"},
	} {
		sc, err := scenariofile.Parse([]byte(c.text))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		spec, err := scenariofile.Expand(sc)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ready, err := spec.Ready()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for l, want := range map[lang]string{english: c.en, korean: c.ko} {
			if got := whatIsSent(ready, howMany(ready, l), l); got != want {
				t.Errorf("%s:\ngot  %s\nwant %s", name, got, want)
			}
		}
	}
}

// TestYesOfAnAgent: --yes counts for people and CI jobs. Claude Code needs the user to have
// opened the server.
func TestYesOfAnAgent(t *testing.T) {
	t.Chdir(t.TempDir())
	away := demoRun(t, "http://203.0.113.10:8080")
	confirm := func() error { return confirmTarget(context.Background(), away, "", true, english) }

	t.Setenv("TMULA_ALLOW_TARGET", "")
	t.Setenv("CLAUDECODE", "")
	if err := confirm(); err != nil {
		t.Errorf("--yes was refused: %v", err)
	}
	t.Setenv("CLAUDECODE", "1")
	if err := confirmTarget(context.Background(), demoRun(t, "http://localhost:3000"), "", true, english); err != nil {
		t.Errorf("a server on this machine was refused: %v", err)
	}
	for text, want := range map[string]bool{
		"":                          false,
		"# 203.0.113.10\n":          false,
		"203.0.113.1\n":             false,
		"# test shop\n203.0.113.10": true,
	} {
		if err := os.WriteFile(".tmula-allow", []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := confirm(); (err == nil) != want || !want && !strings.Contains(err.Error(), ".tmula-allow") {
			t.Errorf("with %q in .tmula-allow: %v", text, err)
		}
	}
	if err := os.Remove(".tmula-allow"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMULA_ALLOW_TARGET", "other.example, 203.0.113.10")
	if err := confirm(); err != nil {
		t.Errorf("a server from TMULA_ALLOW_TARGET was refused: %v", err)
	}
}

// TestALoginFromThisMachineIsNamed: a scenario of somebody else can name any variable.
func TestALoginFromThisMachineIsNamed(t *testing.T) {
	t.Setenv("TMULA_TEST_TOKEN", "s3cr3t")
	file := filepath.Join(t.TempDir(), "s.yaml")
	if err := os.WriteFile(file, []byte("target: http://203.0.113.10\nauth: { source: { env: TMULA_TEST_TOKEN, format: tokens } }\n"+
		"flow: [{ id: a, request: GET /, headers: { Authorization: \"Bearer {{.token}}\" } }]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := playRun([]string{"run", file, "--lang", "en"}, untilInterrupted)
	if err == nil || !strings.Contains(err.Error(), "signed in with what $TMULA_TEST_TOKEN holds") || strings.Contains(err.Error(), "s3cr3t") {
		t.Errorf("err = %v, want the name of the variable", err)
	}
}

// TestAsk: only a clear yes is a yes.
func TestAsk(t *testing.T) {
	for answer, want := range map[string]bool{
		"y\n": true, "Y\n": true, "yes\r\n": true, "네\n": true, "ㅛ\n": true,
		"n\n": false, "\n": false, "": false, "yeah no\n": false,
	} {
		var out bytes.Buffer
		got, err := ask(strings.NewReader(answer), &out, "Continue? [y/N] ")
		if err != nil || got != want {
			t.Errorf("ask with %q = %v, %v; want %v", answer, got, err, want)
		}
		if out.String() != "Continue? [y/N] " {
			t.Errorf("printed %q, want the question", out.String())
		}
	}
}
