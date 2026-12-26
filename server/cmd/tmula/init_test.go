package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/importer"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// initFrom runs `tmula init` on a file with this content. It returns what the command
// said and the scenario it wrote.
func initFrom(t *testing.T, name, content string, flags ...string) (said, doc string) {
	t.Helper()
	dir := t.TempDir()
	in, out := filepath.Join(dir, name), filepath.Join(dir, "scenario.yaml")
	if err := os.WriteFile(in, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	said, err := captureStderr(t, func() error { return initScenario(append([]string{in, "--out", out}, flags...)) })
	if err != nil {
		t.Fatalf("tmula init %s: %v\n%s", strings.Join(flags, " "), err, said)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return said, string(data)
}

func TestInitFromOpenAPIWritesRunnableScenario(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "api.yaml")
	openapi := "openapi: 3.0.0\n" +
		"servers:\n  - url: http://svc.test\n" +
		"paths:\n  /ping:\n    get: {}\n  /echo:\n    post:\n      operationId: echo\n"
	if err := os.WriteFile(in, []byte(openapi), 0o644); err != nil {
		t.Fatalf("write input: %v", err)
	}
	out := filepath.Join(dir, "scenario.yaml")

	if err := initScenario([]string{"--from", in, "--out", out}); err != nil {
		t.Fatalf("initScenario: %v", err)
	}

	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	sc, err := scenariofile.Parse(data)
	if err != nil {
		t.Fatalf("parse generated scenario: %v", err)
	}
	if sc.Target != "http://svc.test" || len(sc.Flow) != 2 {
		t.Errorf("generated scenario target=%q flow=%d, want http://svc.test / 2", sc.Target, len(sc.Flow))
	}
	if _, err := scenariofile.Expand(sc); err != nil {
		t.Errorf("generated scenario does not expand: %v", err)
	}
}

// What a typo can spoil is said before the file is read, which takes a while for a big
// log: none of the logs named here exists.
func TestInitCommandLine(t *testing.T) {
	there := filepath.Join(t.TempDir(), "there.yaml")
	if err := os.WriteFile(there, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	for want, args := range map[string][]string{
		"Name an access log, e.g. tmula init access.log --target": {"--target", "http://localhost:3000"},
		"write --target http://localhost:3000":                    {"access.log", "http://localhost:3000"},
		"is an address, not a file":                               {"http://localhost:3000"},
		`there is also "b.log"`:                                   {"a.log", "b.log"},
		`there is also "c.log"`:                                   {"c.log", "--from", "a.log"},
		"Write it like http://localhost:3000":                     {"access.log", "--target", "ftp://localhost"},
		there + " already exists. Use --force":                    {"access.log", "--out", there},
		"choose accesslog, openapi or har":                        {"access.log", "--format", "xml"},
		`there is no file "nope.log"`:                             {"nope.log", "--out", there, "--force"},
		"nope.har: no such file":                                  {"nope.har", "--format", "openapi"},
	} {
		for _, l := range []string{"en", "ko"} {
			err := initScenario(append(args, "--lang", l))
			switch {
			case err == nil:
				t.Errorf("tmula init %s works", strings.Join(args, " "))
			case l == "en" && !strings.Contains(err.Error(), want):
				t.Errorf("tmula init %s: %v, want %q", strings.Join(args, " "), err, want)
			case l == "ko" && !inKorean(err.Error()) && !errors.Is(err, os.ErrNotExist):
				t.Errorf("tmula init %s: %v, want it in Korean", strings.Join(args, " "), err)
			}
		}
	}
	if data, _ := os.ReadFile(there); string(data) != "precious" {
		t.Errorf("the file that was there is now %q", data)
	}
}

func inKorean(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Hangul, r) })
}

func TestInitReplacesAFileWhenTold(t *testing.T) {
	in, out := filepath.Join(t.TempDir(), "api.yaml"), filepath.Join(t.TempDir(), "scenario.yaml")
	for file, content := range map[string]string{in: smallOpenAPI, out: strings.Repeat("# old\n", 1000)} {
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := initScenario([]string{in, "--out", out, "--force"}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(out); err != nil || !strings.Contains(string(data), "/items") || strings.Contains(string(data), "# old") {
		t.Errorf("%v\n%s", err, data)
	}
	if info, err := os.Stat(out); err != nil || info.Mode().Perm()&0o077 != 0 && runtime.GOOS != "windows" {
		t.Errorf("a file that can hold a login has the rights %v (%v)", info.Mode(), err)
	}
}

func TestInitOfAScenario(t *testing.T) {
	in := filepath.Join(t.TempDir(), "mine.yaml")
	if err := os.WriteFile(in, []byte(smallFlow), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := initScenario([]string{in}); err == nil || !strings.HasSuffix(err.Error(), " run "+in) {
		t.Errorf("err = %v, want it to say that the file can be run as it is", err)
	}
}

// sampleAccessLog is a tiny combined-format capture: one client browsing then
// buying, one client browsing then leaving.
const sampleAccessLog = `1.1.1.1 - - [10/Jun/2026:10:00:00 +0000] "GET /browse HTTP/1.1" 200 512 "-" "ua-a"
1.1.1.1 - - [10/Jun/2026:10:00:05 +0000] "POST /cart HTTP/1.1" 200 64 "-" "ua-a"
2.2.2.2 - - [10/Jun/2026:10:00:02 +0000] "GET /browse HTTP/1.1" 200 512 "-" "ua-b"
`

func TestInitFromAccessLogWritesGraphFirstScenario(t *testing.T) {
	in := filepath.Join(t.TempDir(), "access.log")
	if err := os.WriteFile(in, []byte(sampleAccessLog), 0o600); err != nil {
		t.Fatal(err)
	}
	// A log does not name its server, so init says what to add...
	err := initScenario([]string{"--from", in, "--target", "", "--force"})
	if want := " init --from " + in + " --force --target http://localhost:3000"; err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("err = %v, want it to end with the whole command:%s", err, want)
	}
	// ...and does with a target, even if its beginning is missing.
	_, doc := initFrom(t, "access.log", sampleAccessLog, "--target", "svc.test:3000/")
	sc, err := scenariofile.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("parse generated scenario: %v", err)
	}
	if sc.Target != "http://svc.test:3000" {
		t.Errorf("target = %q, want http://svc.test:3000", sc.Target)
	}
	if sc.Graph == nil || len(sc.Graph.Nodes) < 3 || sc.Start == "" {
		t.Fatalf("generated scenario should be graph-first with a start; graph=%+v start=%q", sc.Graph, sc.Start)
	}
	if _, err := scenariofile.Expand(sc); err != nil {
		t.Errorf("generated scenario does not expand: %v", err)
	}
	// A log says how much traffic there was, so the file says how hard to push, and
	// its header what that means.
	if sc.Probe == nil || sc.Probe.PeakRPS < 50 || sc.Open != nil {
		t.Errorf("probe = %+v, open = %+v, want a push to at least 50 requests per second", sc.Probe, sc.Open)
	}
	if header, _, _ := strings.Cut(doc, "\ngraph:"); !strings.Contains(header, "# probe:") {
		t.Errorf("the header does not explain the probe block:\n%s", header)
	}
}

// TestTheFileSaysWhereTheGuideIs: a result may advise to list accounts under auth, and whoever
// has only the program finds nowhere else how that is written.
func TestTheFileSaysWhereTheGuideIs(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		_, doc := initFrom(t, "access.log", sampleAccessLog, "--target", "svc.test:3000", "--lang", lang)
		page := "docs/guide." + lang + ".md"
		if !strings.Contains(doc, "\n#   https://github.com/chordpli/tmula/blob/main/"+page+"\n") {
			t.Errorf("no way to %s:\n%s", page, doc)
		}
		if _, err := os.Stat(filepath.Join("..", "..", "..", page)); err != nil {
			t.Error(err)
		}
	}
}

func TestInitReadsRotatedLogs(t *testing.T) {
	_, doc := initFrom(t, "access.log.2.gz", string(zipped(t, []byte(sampleAccessLog))), "--target", "http://svc.test")
	if !strings.Contains(doc, "/browse") {
		t.Errorf("the log was not learned:\n%s", doc)
	}
}

// A file that tmula gets wrong, and what is piped into it, with the format given.
func TestInitTakesTheUsersWordForTheFormat(t *testing.T) {
	if _, doc := initFrom(t, "api.log", smallOpenAPI, "--format", "openapi"); !strings.Contains(doc, "GET /items") {
		t.Errorf("api.log was not read as OpenAPI:\n%s", doc)
	}
	in, err := os.Create(filepath.Join(t.TempDir(), "piped"))
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := in.WriteString(sampleAccessLog); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = old }()
	doc := captureStdout(t, func() error {
		return initScenario([]string{"-", "--format", "accesslog", "--target", "http://svc.test"})
	})
	if sc, err := scenariofile.Parse([]byte(doc)); err != nil || sc.Graph == nil {
		t.Errorf("%v in what was printed:\n%s", err, doc)
	}
}

// What only the user can fill in is said right away and written into the file, in
// their language.
func TestInitSaysWhatIsLeftToDo(t *testing.T) {
	const (
		openapi = "openapi: 3.0.0\nservers:\n  - url: http://svc.test\n" +
			"paths:\n  /items/{id}:\n    get: {}\n  /orders:\n    get: {}\n    post: {}\n  /account/delete:\n    post: {}\n"
		secured = "openapi: 3.0.0\nservers:\n  - url: http://svc.test\n" +
			"components:\n  securitySchemes:\n    oauth:\n      type: oauth2\n      flows:\n        password:\n          tokenUrl: /oauth/token\n" +
			"security:\n  - oauth: []\npaths:\n  /items:\n    get: {}\n"
		recorded = `{"log":{"entries":[{"request":{"method":"GET","url":"http://svc.test/me","headers":[{"name":"Authorization","value":"Bearer abc123"}]},"response":{"status":200,"content":{"mimeType":"application/json"}}}]}}`
	)
	target := []string{"--target", "http://svc.test"}
	for _, c := range []struct {
		name, file string
		flags      []string
		en, ko     []string
	}{
		{"access.log", sampleAccessLog, target,
			[]string{"no body yet: POST /cart.", "body: { item: 7 }"}, []string{"본문이 비어 있어요: POST /cart.", "body: { item: 7 }"}},
		{"api.yaml", openapi, nil,
			[]string{"no body: POST /orders.", "  body: { item: 7 }", "where the {…} is: GET /items/{id}.", "delete anything unasked: POST /account/delete."}, []string{"본문이 비어 있어요: POST /orders.", "  body: { item: 7 }", "실제 값이 없어서 뺐어요: GET /items/{id}.", "멋대로 지우면 안 되니 뺐어요: POST /account/delete."}},
		{"api.yaml", secured, nil,
			[]string{"REPLACE_ME", "--auth-source env:TOKEN"}, []string{"REPLACE_ME", "--auth-source env:TOKEN"}},
		{"session.har", recorded, nil,
			[]string{"Don't share it"}, []string{"공유하지 마세요"}},
		{"api.yaml", smallOpenAPI, nil, nil, nil},
	} {
		for l, want := range map[string][]string{"en": c.en, "ko": c.ko} {
			said, doc := initFrom(t, c.name, c.file, append(slices.Clone(c.flags), "--lang", l)...)
			var comment strings.Builder
			for line := range strings.Lines(doc) {
				if text, ok := strings.CutPrefix(line, "#"); ok {
					comment.WriteString(text)
				}
			}
			// Lines are broken where the screen ends, so compare the words.
			words := func(text string) string { return strings.Join(strings.Fields(text), " ") }
			for where, text := range map[string]string{"the screen": said, "the file": comment.String()} {
				for _, w := range want {
					if !strings.Contains(words(text), words(w)) {
						t.Errorf("%s in %s: %q is missing on %s:\n%s", c.name, l, w, where, text)
					}
				}
				if want == nil && strings.Contains(text, "body") {
					t.Errorf("there is nothing to do, but %s says\n%s", where, text)
				}
				if inKorean(text) != (l == "ko") {
					t.Errorf("%s in %s: the wrong language on %s:\n%s", c.name, l, where, text)
				}
			}
			if sc, err := scenariofile.Parse([]byte(doc)); err != nil || sc.Target != "http://svc.test" {
				t.Errorf("%s: target %q, %v", c.name, sc.Target, err)
			}
		}
	}
}

// secured is a description of an API that wants a login. Its paths leave something open,
// and one of them deletes.
const secured = "openapi: 3.0.0\n" +
	"components: { securitySchemes: { b: { type: http, scheme: bearer } } }\nsecurity: [{ b: [] }]\n" +
	"paths:\n  /cart: { get: {}, post: {} }\n  /items/{id}: { get: {} }\n  /cart/all: { delete: {} }\n"

// What people paste for a run goes into a file as well. They used to lose it on the way: the
// file that was to help them stopped at the step they had just filled in.
func TestInitFillsInWhatWasCopied(t *testing.T) {
	copied := filepath.Join(t.TempDir(), "requests.txt")
	if err := os.WriteFile(copied, []byte(`curl 'http://svc.test/api/cart' -H 'cookie: sid=s3cret' -H 'content-type: application/json' --data-raw '{"productId":104,"coupon":"{{x}}"}'`), 0o600); err != nil {
		t.Fatal(err)
	}
	key := strings.Replace(secured, "type: http, scheme: bearer", "type: apiKey, in: query, name: key", 1)
	for name, content := range map[string]string{"access.log": sampleAccessLog, "api.yaml": secured, "key.yaml": key} {
		said, doc := initFrom(t, name, content, "--target", "http://svc.test", "--curl", copied)
		for _, want := range []string{"Filled in POST /cart from " + copied, "(Cookie) goes with every step", "logins included (Cookie). Don't share it."} {
			if !strings.Contains(oneLine(said), want) {
				t.Errorf("%s: %q is missing:\n%s", name, want, said)
			}
		}
		if strings.Contains(doc, "payloadTemplate") || strings.Contains(doc, "REPLACE_ME") || strings.Contains(doc, ".token") {
			t.Errorf("%s: a body is called body, and the copied login takes the place of the one to fill in:\n%s", name, doc)
		}
		file, err := scenariofile.Parse([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		run, err := scenariofile.Expand(file)
		if err != nil {
			t.Fatalf("%v\n%s", err, doc)
		}
		filled := 0
		for _, step := range run.Templates {
			if step.Headers["Cookie"] != "sid=s3cret" || step.Headers["Authorization"] != "" {
				t.Errorf("%s: %s goes out with %v", name, step.Name(), step.Headers)
			}
			if step.PayloadTemplate != "" {
				filled++
				if want := "{\"productId\":104,\"coupon\":\"{{`{{`}}x}}\"}"; step.Name() != "POST /cart" || step.PayloadTemplate != want {
					t.Errorf("%s: %s sends %s, want %s", name, step.Name(), step.PayloadTemplate, want)
				}
			}
		}
		if filled != 1 {
			t.Errorf("%s: %d steps have a body, want one", name, filled)
		}
	}

	// A request also tells what an API description leaves open. Its step can be sent then,
	// unless it deletes something.
	if err := os.WriteFile(copied, []byte("curl http://svc.test/api/v2/items/104\ncurl -X DELETE http://svc.test/api/v2/cart/7"), 0o600); err != nil {
		t.Fatal(err)
	}
	open := strings.Replace(secured, "/cart/all", "/cart/{line}", 1) + "servers: [{ url: http://svc.test/v2 }]\n"
	said, doc := initFrom(t, "api.yaml", open, "--curl", copied)
	file, err := scenariofile.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	asks := map[string]bool{}
	for _, step := range file.Flow {
		asks[step.Request] = slices.Contains(file.Skip, domain.ID(step.ID))
	}
	if want := map[string]bool{"GET /v2/cart": false, "POST /v2/cart": false, "GET /v2/items/104": false, "DELETE /v2/cart/7": true}; !maps.Equal(asks, want) {
		t.Errorf("the file has the requests %v, want %v", asks, want)
	}
	if said = oneLine(said); strings.Contains(said, "{…}") || !strings.Contains(said, "should not delete anything unasked: DELETE /v2/cart/7") {
		t.Errorf("nothing is open any more, but it says:\n%s", said)
	}

	// What the server insists on in a query is open as well, and the name of the step does not
	// show it.
	dated := strings.Replace(secured, "/items/{id}: { get: {} }", "/slots: { get: { parameters: [{ name: date, in: query, required: true }] } }", 1)
	if said, _ := initFrom(t, "api.yaml", dated, "--target", "http://svc.test"); !strings.Contains(oneLine(said), "a real value where the {…} is: GET /slots?date={date}.") {
		t.Errorf("nobody learns that a date is missing:\n%s", said)
	}

	// Visitors go on asking for all the items of a log, and nobody may think that they all ask
	// for the pasted one.
	items := strings.NewReplacer("GET /browse HTTP/1.1", "GET /items/1 HTTP/1.1", "POST /cart", "GET /items/2").Replace(sampleAccessLog)
	for copy, told := range map[string]bool{"curl http://svc.test/items/9": true, "curl http://svc.test/items/2": false} {
		if err := os.WriteFile(copied, []byte(copy), 0o600); err != nil {
			t.Fatal(err)
		}
		said, _ := initFrom(t, "access.log", items, "--target", "http://svc.test", "--curl", copied)
		if got := strings.Contains(oneLine(said), "the pasted one is not used: GET /items/{id}."); got != told || !strings.Contains(oneLine(said), "Filled in GET /items/{id}") {
			t.Errorf("%s: told that it is not used: %v, want %v\n%s", copy, got, told, said)
		}
	}

	// A log can take a while to read, so what is wrong with the other file is said first.
	err = initScenario([]string{"nope.log", "--target", "http://svc.test", "--curl", "nope.txt"})
	if err == nil || !strings.Contains(err.Error(), "nope.txt") {
		t.Errorf("err = %v, want the missing file of --curl", err)
	}
}

// TestAccountsInAFileOfInit goes the way of the guide: a file made from a log and from copied
// requests gets accounts under auth. The login step moves there, often as it is, with the token
// of whoever has copied it. Nobody may come as that person.
func TestAccountsInAFileOfInit(t *testing.T) {
	copied := filepath.Join(t.TempDir(), "requests.txt")
	const login = `curl 'http://svc.test/login' -H 'authorization: Bearer t-me' --data-raw '{"user":"me","password":"pw-1"}'`
	if err := os.WriteFile(copied, []byte(login), 0o600); err != nil {
		t.Fatal(err)
	}
	_, doc := initFrom(t, "access.log", strings.ReplaceAll(sampleAccessLog, "GET /browse", "POST /login"), "--target", "http://svc.test", "--curl", copied)
	if n := strings.Count(doc, "Authorization: Bearer t-me"); n < 2 {
		t.Fatalf("%d steps have the token that was copied:\n%s", n, doc)
	}
	for _, headers := range []string{"", "        headers: { Authorization: Bearer t-me }\n"} {
		file, err := scenariofile.Parse([]byte(doc + `
auth:
  strategy: login
  users: [{ subject: kim, token: pw-2 }, { subject: lee, token: pw-3 }]
  login:
    flow:
      - id: signin
        request: POST /login
` + headers + `        body: '{"user":"{{.username}}","password":"{{.password}}"}'
`))
		if err != nil {
			t.Fatal(err)
		}
		run, err := scenariofile.Expand(file)
		if err != nil {
			t.Fatal(err)
		}
		if run, err = run.Ready(); err != nil {
			t.Fatal(err)
		}
		sent := 0
		for _, n := range run.Graph.Nodes {
			step, sends := run.Templates[n.APITemplateID]
			if !sends {
				continue
			}
			sent++
			req, err := load.Render(step, "http://svc.test", domain.Credential{Subject: "kim", Secret: "t-kim"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if step.Path == "/login" || req.Headers["Authorization"] != "Bearer t-kim" {
				t.Errorf("with %q under auth, %s goes out with %v", headers, step.Name(), req.Headers)
			}
		}
		if sent == 0 {
			t.Error("nothing is left to send")
		}
	}
}

// A file runs the way its source does: alone, in a crowd, alone again. A file made from an
// API description used to send everybody at once, which answers another question.
func TestEveryFileOfInitIsAProbe(t *testing.T) {
	for name, content := range map[string]string{"access.log": sampleAccessLog, "api.yaml": smallOpenAPI, "shop.har": smallHAR} {
		for _, l := range []string{"en", "ko"} {
			_, doc := initFrom(t, name, content, "--target", "http://svc.test", "--lang", l)
			file, err := scenariofile.Parse([]byte(doc))
			if err != nil || file.Probe == nil || file.Users != 0 {
				t.Errorf("%s: probe = %+v with %d users, %v", name, file.Probe, file.Users, err)
			}
			if !strings.Contains(doc, "\n# probe: ") {
				t.Errorf("%s in %s: nothing explains the probe:\n%s", name, l, doc)
			}
		}
	}
}

// A file is for reading, so it has only the popular addresses, and says so. Nobody real is
// asked for, and that is said, too: a server may answer that it knows no such person.
func TestInitSaysWhatIsNotInTheFile(t *testing.T) {
	var log strings.Builder
	for i := range 60 {
		for _, path := range []string{fmt.Sprintf("/items/%d", 100+i), fmt.Sprintf("/users/kim%d@shop.example/orders", i), "/call/010-1234-5678"} {
			fmt.Fprintf(&log, "10.0.1.%d - - [10/Jun/2026:10:%02d:00 +0000] \"GET %s HTTP/1.1\" 200 512 \"-\" \"Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0\"\n", i, i, path)
		}
	}
	for l, want := range map[string][]string{
		"en": {"these steps have only their 50 most popular addresses: GET /items/{id}.", "ask for somebody made up (someone@example.com, 010-0000-0000): "},
		"ko": {"이 단계에는 가장 많이 찾은 주소 50개만 담았어요: GET /items/{id}.", "지어낸 값(someone@example.com, 010-0000-0000)을 넣었어요: "},
	} {
		said, doc := initFrom(t, "access.log", log.String(), "--target", "http://svc.test", "--lang", l)
		comment := oneLine(strings.ReplaceAll(doc, "\n#", "\n"))
		for _, w := range want {
			if !strings.Contains(oneLine(said), w) || !strings.Contains(comment, w) {
				t.Errorf("%q is missing on the screen or in the file:\n%s\n%s", w, said, doc)
			}
		}
		if strings.Contains(doc, "kim") || strings.Contains(doc, "1234") {
			t.Errorf("a customer is in the file:\n%s", doc)
		}
		if n := strings.Count(doc, "      /items/"); n != 50 {
			t.Errorf("%d addresses of items, want 50", n)
		}
	}
	if said, doc := initFrom(t, "access.log", sampleAccessLog, "--target", "http://svc.test"); strings.Contains(said+doc, "made up") || strings.Contains(said+doc, "popular") {
		t.Errorf("nothing was cut or made up:\n%s\n%s", said, doc)
	}

	// Without a file there is no reason to leave any out.
	file := filepath.Join(t.TempDir(), "access.log")
	if err := os.WriteFile(file, []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	src, err := (&runOptions{}).source([]string{file}, english)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(src.sc.Templates["t_get_items_id"].Seen); n != 60 {
		t.Errorf("a run asks for %d items, want all 60", n)
	}
	out := captureStdout(t, func() error { return playRun([]string{file}, untilInterrupted) })
	if !strings.Contains(oneLine(out), "These steps ask for somebody made up (someone@example.com, 010-0000-0000)") {
		t.Errorf("nothing about the people:\n%s", out)
	}
}

// What an API description or a recording leaves out, and which logins it holds, has to
// reach the console: there the user puts it back, or decides not to share it.
func TestImportEndpointNamesWhatIsLeftOutAndSecret(t *testing.T) {
	srv := api.NewServer(load.NewRESTAdapter(time.Second), api.WithImporter(importRunSpecWithStats))
	recorded := `{"log":{"entries":[
		{"request":{"method":"POST","url":"http://svc.test/login","headers":[{"name":"X-Api-Key","value":"k3y"}],"postData":{"mimeType":"application/json","text":"{\"password\":\"s3cret\"}"}},"response":{"status":200}},
		{"request":{"method":"DELETE","url":"http://svc.test/cart/7"},"response":{"status":204}}]}}`
	for file, want := range map[string][2]string{
		secured:         {`["delete_cart_all","get_items_id"]`, ``},
		recorded:        {`["delete_cart_7"]`, `["X-Api-Key","password"]`},
		smallOpenAPI:    {``, ``},
		sampleAccessLog: {``, ``},
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "http://localhost/import", strings.NewReader(file)))
		var got struct {
			Skip, Secrets []string
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%d %s (%v)", rec.Code, rec.Body, err)
		}
		slices.Sort(got.Skip)
		slices.Sort(got.Secrets)
		for i, list := range [][]string{got.Skip, got.Secrets} {
			text := ""
			if len(list) > 0 {
				raw, _ := json.Marshal(list)
				text = string(raw)
			}
			if text != want[i] {
				t.Errorf("%.40q: %s = %s, want %s", file, []string{"skip", "secrets"}[i], text, want[i])
			}
		}
	}
}

// The first lines nobody could read tell what is wrong with the log.
func TestInitShowsUnreadableLines(t *testing.T) {
	garbled := sampleAccessLog
	for i := range 5 {
		garbled += fmt.Sprintf("panic: goroutine %d\n", i)
	}
	said, _ := initFrom(t, "access.log", garbled, "--target", "http://svc.test")
	for _, want := range []string{"5 unreadable lines", "Line 4 is unreadable: panic: goroutine 0", "Line 6 is unreadable: panic: goroutine 2"} {
		if !strings.Contains(said, want) {
			t.Errorf("%q is missing:\n%s", want, said)
		}
	}
	if strings.Contains(said, "Line 7") {
		t.Errorf("three lines are enough:\n%s", said)
	}
}

// What people will notice most has to survive every way out of a log: how busy it was,
// how hard to push, and which addresses were asked for how often, the broken one
// included.
func TestWhatALogTeachesArrivesEverywhere(t *testing.T) {
	var log strings.Builder
	at := time.Date(2026, 6, 10, 10, 0, 0, 0, time.UTC)
	request := func(visitor int, what string, status int) {
		fmt.Fprintf(&log, "10.0.0.%d - - [%s] \"%s HTTP/1.1\" %d 512 \"-\" \"Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0\"\n",
			visitor, at.Format("02/Jan/2006:15:04:05 -0700"), what, status)
		at = at.Add(150 * time.Millisecond)
	}
	for v := range 120 {
		item, status := 1+v%5, http.StatusOK
		if item == 4 {
			status = http.StatusInternalServerError
		}
		request(1+v, "GET /items", http.StatusOK)
		request(1+v, fmt.Sprintf("GET /items/%d", item), status)
		request(1+v, "POST /cart", http.StatusCreated)
	}
	want := map[string]int{"/items/1": 24, "/items/2": 24, "/items/3": 24, "/items/4": 24, "/items/5": 24}
	// 360 requests, one every 150 ms, so there are 359 pauses.
	const busiest, peak = 6.68, 67
	check := func(way string, graph *domain.ScenarioGraph, templates map[domain.ID]domain.APITemplate, probe *domain.Probe) {
		t.Helper()
		if probe == nil || probe.BusiestRPS != busiest || probe.PeakRPS != peak || probe.VisitSeconds <= 0 {
			t.Errorf("%s: probe = %+v, want a busiest minute of %v and about ten times that", way, probe, busiest)
		}
		for _, n := range graph.Nodes {
			if n.Label != "GET /items/{id}" {
				continue
			}
			if got := templates[n.APITemplateID].Seen; !reflect.DeepEqual(got, want) {
				t.Errorf("%s: visitors asked for %v, want %v", way, got, want)
			}
			return
		}
		t.Errorf("%s: there is no step GET /items/{id}", way)
	}

	learned, _, err := importScenarioStats([]byte(log.String()), "auto", "access.log")
	if err != nil {
		t.Fatal(err)
	}
	check("the learner", learned.Graph, learned.Templates, learned.Probe)

	_, doc := initFrom(t, "access.log", log.String(), "--target", "http://svc.test")
	file, err := scenariofile.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	check("tmula init", file.Graph, file.Templates, file.Probe)
	run, err := scenariofile.Expand(file)
	if err != nil {
		t.Fatal(err)
	}
	check("tmula run", &run.Graph, run.Templates, run.Probe)

	srv := api.NewServer(load.NewRESTAdapter(time.Second), api.WithImporter(importRunSpecWithStats))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "http://localhost/import", strings.NewReader(log.String())))
	var console struct {
		Graph     domain.ScenarioGraph
		Templates map[domain.ID]domain.APITemplate
		Probe     *domain.Probe
		Stats     api.ImportStats
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &console); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s (%v)", rec.Code, rec.Body, err)
	}
	check("the console", &console.Graph, console.Templates, console.Probe)
	if want := []api.ImportFailing{{Method: "GET", Path: "/items/4", Status: 500, Failed: 24, Total: 24}}; !slices.Equal(console.Stats.Failing, want) {
		t.Errorf("already failing: %+v, want %+v", console.Stats.Failing, want)
	}
}

func TestImportRunSpecWithStatsLearnsFromAccessLogWithoutTarget(t *testing.T) {
	// A log names no host that could be tested, so it must still convert instead of
	// failing on the missing target — and the access-log path must carry the
	// learner's coverage stats, mapped field-for-field onto the wire type.
	garbled := sampleAccessLog + "definitely not an access log line\n"
	spec, stats, err := importRunSpecWithStats(strings.NewReader(garbled), "auto")
	if err != nil {
		t.Fatalf("importRunSpecWithStats: %v", err)
	}
	if len(spec.Graph.Nodes) < 3 || spec.Start == "" {
		t.Errorf("learned spec graph=%d nodes start=%q, want a populated graph", len(spec.Graph.Nodes), spec.Start)
	}
	if spec.TargetEnv.BaseURL != "" {
		t.Errorf("target = %q, want it left to the user", spec.TargetEnv.BaseURL)
	}
	if stats == nil {
		t.Fatal("stats = nil, want the learner's coverage report for an access-log import")
	}
	if stats.Requests != 3 || stats.Sessions != 2 || stats.Clients != 2 {
		t.Errorf("stats = %+v, want requests/sessions/clients = 3/2/2", stats)
	}
	if stats.Format != "combined" {
		t.Errorf("stats.Format = %q, want the detected profile (combined)", stats.Format)
	}
	if stats.Skipped != 1 || len(stats.SkippedSamples) != 1 {
		t.Fatalf("skipped = %d with %d sample(s), want the garbage line counted and sampled", stats.Skipped, len(stats.SkippedSamples))
	}
	if s := stats.SkippedSamples[0]; s.Line != 4 || s.Reason[domain.Korean] == "" || s.Text == "" {
		t.Errorf("skipped sample = %+v, want line 4 with a reason and the line text", s)
	}
}

func TestImportRunSpecWithStatsNilForSpecConversions(t *testing.T) {
	// OpenAPI/HAR conversions have no coverage to report: stats must be nil so
	// the endpoint omits the field and old clients see the pre-stats shape.
	openapi := "openapi: 3.0.0\nservers:\n  - url: http://svc.test\npaths:\n  /ping:\n    get: {}\n"
	_, stats, err := importRunSpecWithStats(strings.NewReader(openapi), "auto")
	if err != nil {
		t.Fatalf("importRunSpecWithStats: %v", err)
	}
	if stats != nil {
		t.Errorf("stats = %+v, want nil for an OpenAPI conversion", stats)
	}
}

// The whole way of an upload: a compressed log goes in, and what the console needs
// comes out.
func TestImportEndpointLearnsFromAnAccessLog(t *testing.T) {
	log := strings.ReplaceAll(sampleAccessLog, "GET /browse", "GET https://shop.example.com/browse")
	srv := api.NewServer(load.NewRESTAdapter(time.Second), api.WithImporter(importRunSpecWithStats))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "http://localhost/import", bytes.NewReader(zipped(t, []byte(log)))))
	var got struct {
		BaseURL string        `json:"baseUrl"`
		Probe   *domain.Probe `json:"probe"`
		Stats   struct {
			Requests   int     `json:"requests"`
			BusiestRPS float64 `json:"busiestRps"`
			From       string  `json:"from"`
			To         string  `json:"to"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s (%v)", rec.Code, rec.Body, err)
	}
	if got.BaseURL != "" {
		t.Errorf("baseUrl = %q: the server that wrote a log is in production and must not be suggested", got.BaseURL)
	}
	// Three requests within five seconds, counted over the least span of ten.
	if got.Stats.Requests != 3 || got.Stats.BusiestRPS != 0.3 || got.Stats.From != "2026-06-10T10:00:00Z" || got.Stats.To != "2026-06-10T10:00:05Z" {
		t.Errorf("stats = %+v", got.Stats)
	}
	if got.Probe == nil || got.Probe.PeakRPS != 50 || got.Probe.BusiestRPS != got.Stats.BusiestRPS {
		t.Errorf("probe = %+v, want the least push of 50 and the busiest minute", got.Probe)
	}
}

// The console hears of the other sites in a log and in a recording alike.
func TestImportEndpointNamesTheSites(t *testing.T) {
	srv := api.NewServer(load.NewRESTAdapter(time.Second), api.WithImporter(importRunSpecWithStats))
	for file, want := range map[string]string{
		twoSitesLog(0):  `"sites":[{"name":"shop.example","requests":6},{"name":"blog.example","requests":2}],"stats":{"format":"traefik","requests":6,"skipped":2,`,
		twoSitesHAR:     `"sites":[{"name":"shop.test","requests":2},{"name":"api.shop.test","requests":1}]}`,
		smallHAR:        "",
		sampleAccessLog: "",
		smallOpenAPI:    "",
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "http://localhost/import", strings.NewReader(file)))
		if got := rec.Body.String(); want != "" && !strings.Contains(got, want) || want == "" && strings.Contains(got, `"sites"`) {
			t.Errorf("answer = %s, want in it %s", got, want)
		}
	}
}

func TestImportRunSpecKeepsTheServerOfADocument(t *testing.T) {
	for doc, want := range map[string]string{
		"openapi: 3.0.0\nservers:\n  - url: http://svc.test/v1\npaths:\n  /ping:\n    get: {}\n":                                            "http://svc.test",
		"openapi: 3.0.0\npaths:\n  /ping:\n    get: {}\n":                                                                                   "",
		`{"log":{"entries":[{"request":{"method":"GET","url":"http://recorded.test/a"},"response":{"content":{"mimeType":"text/html"}}}]}}`: "http://recorded.test",
	} {
		spec, _, err := importRunSpecWithStats(strings.NewReader("\ufeff"+doc), "auto") // Windows tools put a mark in front
		if err != nil {
			t.Errorf("%s: %v", doc, err)
		} else if got := spec.TargetEnv.BaseURL; got != want {
			t.Errorf("target = %q, want %q for %s", got, want, doc)
		}
	}
}

// The steps of a document go by the same kind of name as those of a log. Without one
// the console shows their ids, and a query must not get into it: results are shared.
func TestStepsOfADocumentHaveNames(t *testing.T) {
	recorded := strings.ReplaceAll(smallHAR, "http://svc.test/items", "http://svc.test/items?token=s3cret")
	for doc, want := range map[string]string{smallOpenAPI: "GET /items", recorded: "GET /items"} {
		spec, _, err := importRunSpecWithStats(strings.NewReader(doc), "auto")
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range spec.Graph.Nodes {
			if n.APITemplateID != "" && n.Label != want {
				t.Errorf("a step of %.40q is called %q, want %q", doc, n.Label, want)
			}
		}
	}
}

// Every number of the learner reaches the console: a field that is forgotten in the
// mapping would silently read as zero there.
func TestToImportStatsMapsEverything(t *testing.T) {
	var stats importer.AccessLogStats
	fill := reflect.ValueOf(&stats).Elem()
	for i := range fill.NumField() {
		switch f := fill.Field(i); f.Interface().(type) {
		case int:
			f.SetInt(int64(i + 1))
		case float64:
			f.SetFloat(float64(i + 1))
		case bool:
			f.SetBool(true)
		case string:
			f.SetString("combined")
		case []string:
			f.Set(reflect.ValueOf([]string{"DELETE /a"}))
		case time.Time:
			f.Set(reflect.ValueOf(time.Unix(int64(i), 0)))
		case []importer.Failing:
			f.Set(reflect.ValueOf([]importer.Failing{{Method: "GET", Path: "/a", Status: 500, Failed: 3, Total: 4}}))
		case []importer.SkippedLine:
			f.Set(reflect.ValueOf([]importer.SkippedLine{{Line: 1, Text: "x", Reason: domain.Text{domain.English: "y"}}}))
		default:
			t.Fatalf("no value for the field %s", fill.Type().Field(i).Name)
		}
	}
	out := reflect.ValueOf(toImportStats(stats)).Elem()
	const besides = 1 // Sites, which recordings have too; see TestImportEndpointNamesTheSites
	if out.NumField() != fill.NumField()+besides {
		t.Errorf("the learner reports %d values, the console gets %d", fill.NumField(), out.NumField()-besides)
	}
	for i := range out.NumField() {
		name := out.Type().Field(i).Name
		if name == "Sites" {
			continue
		}
		switch got := out.Field(i).Interface().(type) {
		case int, float64, bool:
			if want := fill.FieldByName(name).Interface(); got != want {
				t.Errorf("%s = %v, want %v", name, got, want)
			}
		default:
			if out.Field(i).IsZero() {
				t.Errorf("%s is lost", name)
			}
		}
	}
}

func TestImportStreamLimitsOnlyDocuments(t *testing.T) {
	const limit = 100
	openapi := "openapi: 3.0.0\npaths:\n  /ping:\n    get: {}\n" + strings.Repeat("# filler\n", 50)
	var tooBig *http.MaxBytesError
	if _, _, err := importStream(strings.NewReader(openapi), "auto", "", importer.AccessLogOptions{}, limit); !errors.As(err, &tooBig) {
		t.Errorf("a document over the limit: %v", err)
	}
	if _, _, err := importStream(strings.NewReader(sampleAccessLog), "auto", "", importer.AccessLogOptions{}, limit); err != nil {
		t.Errorf("a log is never held in memory, so it has no limit: %v", err)
	}
}

func TestImportEndpointHoldsNoHugeDocument(t *testing.T) {
	doc := "openapi: 3.0.0\npaths: {}\n" + strings.Repeat("#", 65<<20)
	var tooBig *http.MaxBytesError
	if _, _, err := importRunSpecWithStats(strings.NewReader(doc), "auto"); !errors.As(err, &tooBig) || tooBig.Limit != 64<<20 {
		t.Errorf("err = %v, want it stopped at 64 MiB", err)
	}
}

func TestImportNamesAFileThatIsNothing(t *testing.T) {
	_, _, err := importScenarioStats([]byte("Dear diary,\ntoday I deployed.\n"), "auto", "diary.txt")
	if err == nil || !strings.Contains(err.Error(), "neither") || !strings.Contains(err.Error(), "Dear diary") {
		t.Errorf("err = %v, want it to say what the file is not and how it begins", err)
	}
	for _, file := range [][]byte{[]byte("\n"), zipped(t, nil)} {
		if _, _, err := importScenarioStats(file, "auto", "upload"); err == nil || !strings.Contains(err.Error(), "empty") {
			t.Errorf("err = %v, want it to say that the file is empty", err)
		}
	}
}

func TestSniffFormat(t *testing.T) {
	for _, c := range []struct{ name, data, want string }{
		{"session.har", `{}`, "har"},
		{"spec.yaml", `{"log":{"entries":[]}}`, "har"},
		{"spec.yaml", "openapi: 3.0.0", "openapi"},
		// The reported bug: a HAR uploaded via the web UI arrives with no filename,
		// so it must be detected structurally from its log/entries shape, not
		// fall through to OpenAPI ("openapi has no paths").
		{"", `{"log":{"version":"1.2","entries":[{"request":{"method":"GET","url":"http://h/a"}}]}}`, "har"},
		{"", `{"openapi":"3.0.0","paths":{"/a":{"get":{}}}}`, "openapi"},
		{"", "swagger: \"2.0\"\npaths:\n  /a:\n    get: {}", "openapi"},
		// Access logs: by extension, by combined-format content, and by JSON-lines
		// content (a multi-line JSONL never parses as one OpenAPI/HAR document).
		{"access.log", "", "accesslog"},
		{"", `1.1.1.1 - - [10/Jun/2026:10:00:00 +0000] "GET /a HTTP/1.1" 200 1 "-" "ua"`, "accesslog"},
		{"", `{"time":"2026-06-10T10:00:00Z","method":"GET","path":"/a","status":200}` + "\n" +
			`{"time":"2026-06-10T10:00:01Z","method":"GET","path":"/b","status":200}`, "accesslog"},
		// Only the first part of a big file is looked at, so it ends anywhere.
		{"", `{"log":{"version":"1.2","entries":[{"request":{"method":"GET","url":"http://h/a`, "har"},
		{"", `{"openapi":"3.0.0","paths":{"/a":{"get":{"summ`, "openapi"},
		// An API that writes logs itself, and one that comes after a member called log.
		{"", `{"openapi":"3.0.0","paths":{"/log":{}},"components":{"schemas":{"log":{"properties":{"entries":{}`, "openapi"},
		{"", `{"log":{"entries":[]},"openapi":"3.0.0"}`, "openapi"},
		// A log line of an application that has a member called log.
		{"", `{"log":{"level":"info"},"@timestamp":"2026-06-10T10:00:00Z","http":{"request":{"method":"GET"}},"url":{"path":"/a"}}`, "accesslog"},
		{"diary.txt", "Dear diary", ""},
	} {
		if got := sniffFormat(c.name, []byte(c.data)); got != c.want {
			t.Errorf("sniffFormat(%q, %q) = %q, want %q", c.name, c.data, got, c.want)
		}
	}
}
