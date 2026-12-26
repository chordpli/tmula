package importer

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/scenariofile"
)

func TestCleanTarget(t *testing.T) {
	for target, want := range map[string]string{
		"/a/b?x=1&y=2":                      "/a/b?x=1&y=2",
		"/a#top":                            "/a",
		"http://shop.example/a?x=1":         "/a?x=1",
		"https://shop.example:443":          "/",
		"https://shop.example?x=1":          "/?x=1",
		"//double//slash":                   "/double/slash",
		"/search?q=rain jacket":             "/search?q=rain%20jacket",
		"/search?q=%EC%9A%B0%EC%82%B0":      "/search?q=%EC%9A%B0%EC%82%B0",
		"/caf\xc3\xa9":                      "/caf%C3%A9",
		"/100%":                             "/100%25",
		"/login?next=https://shop.example/": "/login?next=https%3A//shop.example/",
		// Virtual visitors fill in templates, so what looks like one must not be one.
		"/{{.token}}/x":               "/%7B%7B.token%7D%7D/x",
		"/cart;jsessionid=8F3A/pay":   "/cart/pay",
		"/cart;v=2;JSESSIONID=8F3A;x": "/cart;v=2;x",

		"/a?token=abc&x=1":                       "/a?x=1",
		"/a?x=1;token=abc;y=2&z=3":               "/a?x=1;y=2&z=3",
		"/a?token=abc;y=2":                       "/a?y=2",
		"/sso?ticket=ST-1-aB3&x=1":               "/sso?x=1",
		"/seats?ticket=57&ticketId=9":            "/seats?ticket=57&ticketId=9",
		"/a?X-Amz-Signature=f00d&X-Amz-Date=1":   "/a?X-Amz-Date=1",
		"/a?access_token=1":                      "/a",
		"/a?gclid=Cj0KCQ&x=1&fbclid=IwAR":        "/a?x=1",
		"/a?u=" + strings.Repeat("gH3kL5", 8):    "/a",
		"/a?mail=ann%40example.com&page=2":       "/a?page=2",
		"/a?id=" + strings.Repeat("0123abcd", 8): "/a?id=" + strings.Repeat("0123abcd", 8),
		// A long word looks like a token as long as it is encoded: this one says 데이터베이스.
		"/books?q=%EB%8D%B0%EC%9D%B4%ED%84%B0%EB%B2%A0%EC%9D%B4%EC%8A%A4": "/books?q=%EB%8D%B0%EC%9D%B4%ED%84%B0%EB%B2%A0%EC%9D%B4%EC%8A%A4",
		"/books?q=how+to+build+a+house+in+a+very+cold+place+(2nd+ed.)":    "/books?q=how+to+build+a+house+in+a+very+cold+place+(2nd+ed.)",

		// Nothing says that it has a name.
		"/unsubscribe?kim%40corp.example&all":                "/unsubscribe?all",
		"/unsubscribe?ann@example.com=":                      "/unsubscribe",
		"/open?" + strings.Repeat("gH3kL5", 8) + "=&lang=ko": "/open?lang=ko",
		"/logout?now": "/logout?now",
	} {
		got, queryAt, ok := cleanTarget(target)
		if !ok || got != want {
			t.Errorf("cleanTarget(%q) = %q, %v; want %q", target, got, ok, want)
		}
		if path, _, _ := strings.Cut(want, "?"); ok && got[:queryAt] != path {
			t.Errorf("cleanTarget(%q): the query begins at %d, want %d", target, queryAt, len(path))
		}
		if _, err := http.NewRequest("GET", "http://svc.test"+got, nil); err != nil {
			t.Errorf("%q cannot be asked for: %v", got, err)
		}
	}
	for _, target := range []string{"*", "", "shop.example:443", "about"} {
		if got, _, ok := cleanTarget(target); ok {
			t.Errorf("cleanTarget(%q) = %q, want it refused", target, got)
		}
	}
}

// Nobody whose requests are in a log is asked for by name.
func TestPeopleAreLeftOut(t *testing.T) {
	for target, want := range map[string]string{
		"/users/kim31@corp.example/orders?page=2": "/users/someone@example.com/orders?page=2",
		"/users/kim31%40corp.example":             "/users/someone@example.com",
		"/callers/010-1234-5678":                  "/callers/010-0000-0000",
		"/items/57":                               "/items/57",
		"/@kim":                                   "/@kim",
	} {
		if got := withoutPeople(target); got != want {
			t.Errorf("withoutPeople(%q) = %q, want %q", target, got, want)
		}
	}
	if got, _, _ := cleanTarget("/search?q=kim+010-1234-1002&page=1"); got != "/search?page=1" {
		t.Errorf("a phone number in a search is left: %q", got)
	}
	// The console looks for these two to say so.
	page, err := os.ReadFile("../../../web/src/plan.ts")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), "['"+Somebody+"', '"+SomebodysPhone+"']") {
		t.Error("web/src/plan.ts knows other made-up people")
	}
}

// A scenario file is shared and committed. Nothing in a log may get in there that
// opens a door, whatever way it was sent.
func TestNoSecretReachesTheScenario(t *testing.T) {
	const jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiI0MiJ9.Zm9vYmFyYmF6cXV4c2VjcmV0"
	secrets := []string{"s3cr3t", jwt, "ST-31-xK9", "s3mi", "tk_live_9f8e7d", "ann@example.com", "8F3A9C2B7D", "Zx81-reset-5c9e4f2a7b1d", "bob@corp.example"}
	got, stats := learnFrom(t, journeyOf(somebody{"198.18.0.1", safari}, 0,
		"GET /items?page=1&api_key=s3cr3t",
		"GET /items?page=2&token="+jwt,
		"GET /items?page=2&x="+jwt,
		"GET /share?sig=tk_live_9f8e7d",
		"GET /items?page=2&ticket=ST-31-xK9",
		"GET /items?page=2;token=s3mi",
		"GET /unsubscribe?email=ann@example.com",
		"GET /unsubscribe?ann%40example.com",
		"GET /cart;jsessionid=8F3A9C2B7D",
		"GET /reset-password/Zx81-reset-5c9e4f2a7b1d",
		"GET /magic/"+jwt,
		"GET /users/bob@corp.example/orders",
		"GET /done"))
	doc, err := Marshal(got.Scenario)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if strings.Contains(string(doc), secret) || strings.Contains(string(doc), url.QueryEscape(secret)) {
			t.Errorf("%q is in the scenario:\n%s", secret, doc)
		}
	}
	if !strings.Contains(string(doc), "/items?page=2") {
		t.Errorf("the harmless parameters are gone:\n%s", doc)
	}
	// Links that work a single time are no step: nobody can follow them again.
	if stats.Requests != 11 || stats.Skipped != 2 {
		t.Errorf("stats = %+v, want the two one-time links left out", stats)
	}
}

// Whatever people and scanners type, what was learned must be a scenario that runs.
func TestEveryLearnedScenarioRuns(t *testing.T) {
	got, _ := learnFrom(t, journeyOf(somebody{"198.18.0.1", safari}, 0,
		"GET /a%zz", "GET /{{.x}}", "GET //evil.example/x", "GET /a|b", "GET /%0d%0aHost:x", "GET /x?u=http://y/", "GET /한글",
		"GET /exit", "GET /visit", "POST /visit", "GET /"+strings.Repeat("long/", 60), "GET /"+strings.Repeat("x", 9000)))
	got.Target = "http://svc.test"
	spec, err := scenariofile.Expand(got.Scenario)
	if err != nil {
		t.Fatalf("%v\n%s", err, labels(got.Scenario))
	}
	for _, tpl := range spec.Templates {
		if _, err := http.NewRequest(tpl.Method, "http://svc.test"+tpl.Path, nil); err != nil {
			t.Errorf("%s: %v", tpl.Path, err)
		}
	}
}
