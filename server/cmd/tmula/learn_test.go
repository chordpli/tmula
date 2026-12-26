package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/demo"
	"github.com/chordpli/tmula/server/internal/importer"
)

const (
	smallOpenAPI = "openapi: 3.0.0\nservers:\n  - url: http://svc.test\npaths:\n  /items:\n    get:\n      operationId: listItems\n"
	smallHAR     = `{"log":{"version":"1.2","entries":[{"startedDateTime":"2026-03-02T10:00:00.000Z","request":{"method":"GET","url":"http://svc.test/items","headers":[]},"response":{"status":200,"headers":[],"content":{"mimeType":"application/json"}}}]}}`
	smallFlow    = "target: http://svc.test\nflow:\n  - id: a\n    request: GET /a\n"
)

// twoSitesLog is what a proxy in front of a shop and a blog writes down. more makes the
// shop's part so much bigger.
func twoSitesLog(more int) string {
	var b strings.Builder
	request := func(visitor int, host, method, path string) {
		fmt.Fprintf(&b, `{"ClientHost":"198.51.100.%d","RequestHost":%q,"RequestMethod":%q,"RequestPath":%q,"DownstreamStatus":200,"StartUTC":"2026-03-02T10:%02d:%02dZ","request_User-Agent":"Mozilla/5.0"}`+"\n",
			visitor, host, method, path, b.Len()/300/60%60, b.Len()/300%60)
	}
	for n := range 2 + more {
		request(n%250, "www.shop.example", "GET", "/")
		request(n%250, "shop.example", "GET", "/items")
		request(n%250, "shop.example", "POST", "/checkout")
	}
	request(251, "blog.example", "GET", "/")
	request(251, "blog.example", "GET", "/posts")
	return b.String()
}

const twoSitesHAR = `{"log":{"entries":[
	{"request":{"method":"GET","url":"https://shop.test/"},"response":{"status":200}},
	{"request":{"method":"POST","url":"https://api.shop.test/cart"},"response":{"status":200}},
	{"request":{"method":"GET","url":"https://shop.test/items"},"response":{"status":200}}]}}`

// Only one site can be tested at a time. Which one that is, and how to take another one, is
// said in one sentence.
func TestAFileWithSeveralSites(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	log, recording := write("access.log", twoSitesLog(0)), write("shop.har", twoSitesHAR)
	for _, tc := range []struct {
		args  []string
		want  string
		steps []string
	}{
		{[]string{log}, "This log has requests to 2 sites, and this is the journey on shop.example (75% of the requests). Choose another one with --site: blog.example (25%).",
			[]string{"GET /", "GET /items", "POST /checkout"}},
		{[]string{log, "--lang", "ko"}, "이 로그에는 사이트 2곳의 요청이 섞여 있어서 shop.example의 여정만 담았어요(요청의 75%). 다른 곳은 --site로 고르세요: blog.example 25%.",
			[]string{"GET /", "GET /items", "POST /checkout"}},
		{[]string{log, "--site", "blog.example"}, "this is the journey on blog.example (25% of the requests). Choose another one with --site: shop.example (75%).",
			[]string{"GET /", "GET /posts"}},
		{[]string{recording}, "This recording has requests to 2 sites, and this is the journey on shop.test (2 requests). Choose another one with --site: api.shop.test (1 request).",
			[]string{"GET /", "GET /items"}},
		{[]string{recording, "--site", "api.shop.test", "--lang", "ko"}, "이 기록에는 사이트 2곳의 요청이 섞여 있어서 api.shop.test의 여정만 담았어요(요청 1건). 다른 곳은 --site로 고르세요: shop.test 요청 2건.",
			[]string{"POST /cart"}},
		// Next to nothing is no site of its own, but it is not in the journey either.
		{[]string{write("big.log", twoSitesLog(200))}, "Left out: 2 requests to other sites.", []string{"GET /", "GET /items", "POST /checkout"}},
	} {
		out := captureStdout(t, func() error { return playRun(tc.args, untilInterrupted) })
		if !strings.Contains(oneLine(out), tc.want) {
			t.Errorf("%v: %s\nwant: %s", tc.args[1:], out, tc.want)
		}
		if got := stepRE.FindAllString(out, -1); strings.Join(got, ",") != "\n  "+strings.Join(tc.steps, ",\n  ") {
			t.Errorf("%v: steps %q, want %q", tc.args[1:], got, tc.steps)
		}
	}
	if out := captureStdout(t, func() error { return playRun([]string{filepath.Join(dir, "big.log")}, untilInterrupted) }); strings.Contains(out, "--site") {
		t.Errorf("two requests in six hundred are worth no word:\n%s", out)
	}

	said, doc := initFrom(t, "access.log", twoSitesLog(0), "--target", "http://svc.test", "--site", "blog.example")
	if !strings.Contains(doc, "GET /posts") || strings.Contains(doc, "/checkout") || !strings.Contains(oneLine(said), "this is the journey on blog.example") {
		t.Errorf("init wrote another site:\n%s\n%s", said, doc)
	}

	for _, flag := range []string{"--get", "--post"} {
		if err := playRun([]string{"run", flag, "/a", "--site", "blog.example", "--target", "http://127.0.0.1:1"}, untilInterrupted); err == nil || !strings.Contains(err.Error(), "--target") {
			t.Errorf("%s with --site: %v, want to hear where the server goes", flag, err)
		}
	}
	for _, tc := range []struct{ file, en, ko string }{
		{log, `access.log: nobody in this log went to "nope.example". The sites in it: shop.example, blog.example`,
			`access.log: 이 로그에는 "nope.example" 사이트에 간 사람이 없어요. 로그에 있는 사이트: shop.example, blog.example`},
		{recording, `shop.har: nothing in this recording went to "nope.example". The sites in it: shop.test, api.shop.test`,
			`shop.har: 이 기록에는 "nope.example" 사이트로 간 요청이 없어요. 기록에 있는 사이트: shop.test, api.shop.test`},
		{write("api.yaml", smallOpenAPI), "api.yaml is neither", "api.yaml 파일은 둘 다 아니에요"},
		{write("mine.yaml", smallFlow), "mine.yaml is neither", "mine.yaml 파일은 둘 다 아니에요"},
	} {
		for lang, want := range map[string]string{"en": tc.en, "ko": tc.ko} {
			if err := playRun([]string{tc.file, "--site", "nope.example", "--lang", lang}, untilInterrupted); err == nil || !strings.HasSuffix(err.Error(), want) {
				t.Errorf("%s: err = %v, want %q", filepath.Base(tc.file), err, want)
			}
		}
	}
}

// oneLine undoes the line breaks that fit a text into the terminal.
func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// stepRE finds the steps in what is said about a file.
var stepRE = regexp.MustCompile(`\n  (GET|POST) \S+`)

func zipped(t *testing.T, data []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// TestReadSourceTellsFilesApart: one argument takes whatever the user has. The name
// must not matter: logs are called access.log.1 or www-2026-03-02, and come zipped.
func TestReadSourceTellsFilesApart(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		kind string
	}{
		{"access.log", demo.AccessLog, kindLog},
		{"www-2026-03-02", demo.AccessLog, kindLog},
		{"access.log.2.gz", zipped(t, demo.AccessLog), kindLog},
		{"api.yaml", []byte(smallOpenAPI), kindOpenAPI},
		{"session.har", []byte(smallHAR), kindHAR},
		{"scenario.yaml", []byte(smallFlow), kindScenario},
		{"scenario.json", []byte(`{"target":"http://svc.test","flow":[{"id":"a","request":"GET /a"}]}`), kindScenario},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), c.name)
			if err := os.WriteFile(file, c.data, 0o600); err != nil {
				t.Fatal(err)
			}
			src, err := readSource(file, importer.AccessLogOptions{}, english)
			if err != nil {
				t.Fatal(err)
			}
			if src.kind != c.kind {
				t.Errorf("kind = %q, want %q", src.kind, c.kind)
			}
			if len(src.sc.Flow) == 0 && src.sc.Graph == nil {
				t.Error("no journey was read")
			}
			if (src.log != nil) != (c.kind == kindLog) {
				t.Errorf("log stats = %v, want them for logs only", src.log)
			}
		})
	}
}

// TestReadSourceErrors: what can go wrong with a file name is said in one plain
// sentence, never as a parser's complaint about line 1.
func TestReadSourceErrors(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	secret := write("secret.log", "x")
	if err := os.Chmod(secret, 0); err != nil {
		t.Fatal(err)
	}
	wants := map[string][2]string{
		filepath.Join(dir, "nope.log"): {"there is no file", "파일이 없어요"},
		dir:                            {"is a folder", "폴더"},
		secret:                         {"Make a copy for yourself: sudo cat " + secret, "사본을 만드세요: sudo cat " + secret},
		write("empty.log", " \n"):      {"is empty", "비어 있어요"},
		write("notes.txt", "buy milk\ncall mum\n"):  {`It begins with "buy milk"`, `첫 줄은 "buy milk"`},
		write("app.log", "INFO started\nINFO ok\n"): {`It begins with "INFO started"`, `첫 줄은 "INFO started"`},
		write("list.yaml", "- one\n- two\n"):        {"nothing tmula can read", "읽을 수 없는 형식"},
		write("other.yaml", "name: app\nport: 1\n"): {"nothing tmula can read", "읽을 수 없는 형식"},
	}
	if _, err := os.ReadFile(secret); err == nil {
		delete(wants, secret) // root may read everything
	}
	for file, want := range wants {
		for i, l := range []lang{english, korean} {
			if _, err := readSource(file, importer.AccessLogOptions{}, l); err == nil || !strings.Contains(err.Error(), want[i]) {
				t.Errorf("%s %s: err = %v, want it to say %q", l, filepath.Base(file), err, want[i])
			}
		}
	}

	// Our own file with a slip in it: the parser knows better what is wrong.
	broken := write("mine.yaml", "target: http://svc.test\nflow:\n  - id: a\n   request: GET /a\n")
	if _, err := readSource(broken, importer.AccessLogOptions{}, english); err == nil || strings.Contains(err.Error(), "nothing tmula can read") {
		t.Errorf("broken scenario: err = %v, want the parser's explanation", err)
	}
}

// TestReadSourceTellsWhenItTakesLong: a log of a gigabyte keeps the terminal silent for
// a quarter of a minute, and silence looks like a crash.
func TestReadSourceTellsWhenItTakesLong(t *testing.T) {
	for size, want := range map[int64]string{1 << 10: "", 64 << 20: "Reading access.log (64 MB)."} {
		t.Chdir(t.TempDir())
		if err := os.WriteFile("access.log", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate("access.log", size); err != nil {
			t.Fatal(err)
		}
		said, err := captureStderr(t, func() error {
			_, err := readSource("access.log", importer.AccessLogOptions{}, english)
			return err
		})
		if err == nil {
			t.Fatal("a file of zeros was read as a log")
		}
		if (want == "") != (said == "") || !strings.Contains(said, want) {
			t.Errorf("%d bytes: said %q, want %q", size, said, want)
		}
	}
}
