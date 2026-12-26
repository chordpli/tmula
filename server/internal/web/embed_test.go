package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestHandlerServesTheConsole(t *testing.T) {
	srv := httptest.NewServer(Handler())
	defer srv.Close()
	get := func(path string) string {
		t.Helper()
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-cache" {
			t.Errorf("GET %s: %d, Cache-Control %q", path, resp.StatusCode, resp.Header.Get("Cache-Control"))
		}
		return string(body)
	}
	// Whatever the page asks for has to be there, also after a build that names its
	// files differently.
	assets := regexp.MustCompile(`(?:src|href)="(/[^"]+)"`).FindAllStringSubmatch(get("/"), -1)
	if len(assets) < 2 {
		t.Fatalf("the page loads %v, want a script and a style sheet", assets)
	}
	for _, a := range assets {
		get(a[1])
	}
}

func TestSavedPageStandsAlone(t *testing.T) {
	report := map[string]string{"answer": `</script><script>alert(1)</script><!-- & "quoted"`}
	page, err := SavedPage(report)
	if err != nil {
		t.Fatal(err)
	}
	text := string(page)
	if strings.Contains(text, "/assets/") {
		t.Error("the page still loads files")
	}
	// Were there more, a piece of the result or of the script would be taken for a tag.
	if n := strings.Count(text, "</script"); n != 2 {
		t.Errorf("%d scripts end, want 2", n)
	}
	if strings.Contains(text, "<!--") {
		t.Error("a comment begins inside of a script")
	}
	_, rest, _ := strings.Cut(text, `id="tmula-report">`)
	data, _, _ := strings.Cut(rest, "</script>")
	var got map[string]string
	if err := json.Unmarshal([]byte(data), &got); err != nil || got["answer"] != report["answer"] {
		t.Errorf("the result reads %v (%v), want %v", got, err, report)
	}
}

func TestSavedPageReportsWhatCannotBeWritten(t *testing.T) {
	if _, err := SavedPage(func() {}); err == nil {
		t.Error("a function is no result")
	}
}
