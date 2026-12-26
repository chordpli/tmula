package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// recorded is a HAR of the given entries.
func recorded(entries ...string) []byte {
	return []byte(`{"log":{"entries":[` + strings.Join(entries, ",") + `]}}`)
}

// entry is one of them. sent and answered are members of the request and the response.
func entry(method, url, sent, answered string) string {
	if sent != "" {
		sent = "," + sent
	}
	return fmt.Sprintf(`{"request":{"method":%q,"url":%q%s},"response":{%s}}`, method, url, sent, answered)
}

const (
	loginBody = `"postData":{"mimeType":"application/json","text":"{\"user\":\"kim\",\"password\":\"pw\"}"}`
	withToken = `"headers":[{"name":"Authorization","value":"Bearer abc.def"},{"name":"User-Agent","value":"Mozilla/5.0"}]`
)

func fromHAR(t *testing.T, entries ...string) scenariofile.Scenario {
	t.Helper()
	s, err := FromHAR(recorded(entries...), "")
	if err != nil {
		t.Fatal(err)
	}
	if s.Auth != nil {
		t.Errorf("a recorded login is a part of the journey, got %+v", s.Auth)
	}
	if _, err := scenariofile.Expand(s); err != nil {
		t.Errorf("the scenario cannot be played: %v", err)
	}
	return s
}

func requestsOf(s scenariofile.Scenario) string {
	var out []string
	for _, step := range s.Flow {
		out = append(out, step.Request)
	}
	return strings.Join(out, ", ")
}

// A recorded login is repeated by every visitor, and the token each of them gets is what
// they go on with.
func TestARecordedLoginIsRepeated(t *testing.T) {
	s := fromHAR(t,
		entry("GET", "http://app.test/", "", `"content":{"text":"<html>"}`),
		entry("POST", "http://app.test/api/session", loginBody, `"status":200,"content":{"text":"{\"user\":{\"name\":\"kim\"},\"auth\":{\"tokens\":[\"abc.def\"]}}"}`),
		entry("GET", "http://app.test/api/me", withToken, `"status":200`),
		entry("GET", "http://app.test/api/orders", withToken, `"status":200`),
	)
	if got := requestsOf(s); got != "GET /, POST /api/session, GET /api/me, GET /api/orders" {
		t.Fatalf("steps: %s", got)
	}
	if got := s.Flow[1]; got.Extract["token"] != "auth.tokens.0" || !strings.Contains(string(got.Body), "password") {
		t.Errorf("the login %+v does not keep the token", got)
	}
	for _, step := range s.Flow[2:] {
		if len(step.Headers) != 1 || step.Headers["Authorization"] != "Bearer {{.token}}" {
			t.Errorf("%s sends %v, want the visitor's own token and nothing else of the browser", step.Request, step.Headers)
		}
	}
}

// A visitor can get two tokens, in one answer or in two. Whoever kept only the last one sent
// the wrong one to the first of the two services.
func TestTwoTokens(t *testing.T) {
	with := func(token string) string {
		return `"headers":[{"name":"Authorization","value":"Bearer ` + token + `"}]`
	}
	orders := entry("GET", "http://app.test/orders", with("abc.def"), `"status":200`)
	chat := entry("GET", "http://app.test/chat", with("ghi.jkl"), `"status":200`)
	again := entry("GET", "http://app.test/orders/7", with("abc.def"), `"status":200`)
	for name, c := range map[string]struct {
		recorded []string
		keeps    []string // each step, from its answer
		sends    []string // each step, as its login
	}{
		"in one answer": {
			[]string{entry("POST", "http://app.test/login", loginBody, `"status":200,"content":{"text":"{\"shop\":\"abc.def\",\"chat\":\"ghi.jkl\"}"}`), orders, chat, again},
			[]string{"map[token:shop token2:chat]", "map[]", "map[]", "map[]"},
			[]string{"", "Bearer {{.token}}", "Bearer {{.token2}}", "Bearer {{.token}}"},
		},
		"in two": {
			[]string{entry("POST", "http://app.test/login", loginBody, `"status":200,"content":{"text":"{\"token\":\"abc.def\"}"}`), orders,
				entry("POST", "http://app.test/chat/token", with("abc.def"), `"status":200,"content":{"text":"{\"token\":\"ghi.jkl\"}"}`), chat, again},
			[]string{"map[token:token]", "map[]", "map[token2:token]", "map[]", "map[]"},
			[]string{"", "Bearer {{.token}}", "Bearer {{.token}}", "Bearer {{.token2}}", "Bearer {{.token}}"},
		},
	} {
		for i, step := range fromHAR(t, c.recorded...).Flow {
			if got := fmt.Sprint(step.Extract); got != c.keeps[i] {
				t.Errorf("%s: %s keeps %s, want %s", name, step.Request, got, c.keeps[i])
			}
			if got := step.Headers["Authorization"]; got != c.sends[i] {
				t.Errorf("%s: %s sends %q, want %q", name, step.Request, got, c.sends[i])
			}
		}
	}
}

// Whoever records while signed in has a token and cookies that nobody hands out again.
// Guessing a login there made the run fail: the request before the first token is any.
func TestARecordingMadeWhileSignedIn(t *testing.T) {
	s := fromHAR(t,
		entry("GET", "http://app.test/", "", `"content":{"text":"<html>"}`),
		entry("GET", "http://app.test/api/session", withToken, `"content":{"text":"{\"name\":\"kim\"}"}`),
		entry("GET", "http://app.test/cart", `"headers":[{"name":"cookie","value":"theme=dark; sid=old"},{"name":"X-Tenant","value":"7"}]`, `"headers":[{"name":"Set-Cookie","value":"sid=new; Path=/"}]`),
		entry("POST", "http://app.test/pay", `"headers":[{"name":"cookie","value":"theme=dark; sid=new"}],"postData":{"mimeType":"application/x-www-form-urlencoded","text":"a=1&tpl={{x}}"}`, `"status":200`),
	)
	if got := s.Flow[1].Headers["Authorization"]; got != "Bearer abc.def" {
		t.Errorf("Authorization = %q, want it as recorded", got)
	}
	if got := s.Flow[2].Headers; got["Cookie"] != "theme=dark; sid=old" || got["X-Tenant"] != "7" {
		t.Errorf("headers = %v, want those of the browser that matter to the server", got)
	}
	pay := s.Flow[3]
	if pay.Headers["Cookie"] != "theme=dark" {
		t.Errorf("Cookie = %q; sid was handed out during the recording, so every visitor gets their own", pay.Headers["Cookie"])
	}
	if pay.Headers["Content-Type"] != "application/x-www-form-urlencoded" || !strings.Contains(string(pay.Body), "{{`{{`}}x}}") {
		t.Errorf("body %q as %q, want the recorded text, not a template", pay.Body, pay.Headers["Content-Type"])
	}
}

// A page brings its images and scripts along, other sites count along, and a redirect is
// followed at once. None of that is a step.
func TestOnlyWhatTheVisitorDidIsAStep(t *testing.T) {
	s := fromHAR(t,
		entry("GET", "https://cdn.test/app.js", "", `"status":200`),
		entry("GET", "http://app.test/shop", "", `"status":301,"redirectURL":"/shop/"`),
		entry("GET", "http://app.test/shop/", "", `"status":200`),
		entry("GET", "http://app.test/logo.png?v=3", "", `"status":200`),
		entry("OPTIONS", "http://app.test/cart", "", `"status":204`),
		entry("POST", "https://stats.test/collect", "", `"status":204`),
		entry("GET", "http://app.test/search?q=a%20b&access_token=s3cret", "", `"status":200`),
		entry("GET", "http://app.test/shop/", "", `"status":200`),
		entry("GET", "://nonsense", "", `"status":0`),
		entry("DELETE", "http://app.test/cart/7", "", `"status":204`),
		entry("POST", "http://app.test/account/delete", "", `"status":200`),
		entry("POST", "http://app.test/me/withdraw?by=web", "", `"status":200`),
	)
	if s.Target != "http://app.test" {
		t.Errorf("target = %q", s.Target)
	}
	if got := requestsOf(s); got != "GET /shop, GET /search?q=a%20b, GET /shop/, DELETE /cart/7, POST /account/delete, POST /me/withdraw?by=web" {
		t.Errorf("steps: %s", got)
	}
	if fmt.Sprint(s.Skip) != "[delete_cart_7 post_account_delete post_me_withdraw_by_web]" {
		t.Errorf("left out: %v, want what deletes something", s.Skip)
	}
}

// The pages of an app and its API are at two addresses more often than not. Only one can be
// tested at a time, and whoever recorded both has to hear about the other.
func TestTheSitesOfARecording(t *testing.T) {
	const ok, moved = `"status":200`, `"status":301,"redirectURL":"https://www.shop.test/"`
	entries := []string{
		entry("GET", "https://cdn.test/app.js", "", ok),
		entry("GET", "http://shop.test/", "", moved),
		entry("GET", "https://www.shop.test/", "", ok),
		entry("POST", "https://stats.test/collect", "", ok),
		entry("GET", "https://www.shop.test:443/items", "", ok),
		entry("GET", "https://api.shop.test:8443/v1/me", "", ok),
		entry("POST", "https://api.shop.test:8443/v1/cart", "", ok),
		entry("GET", "https://www.shop.test/cart", "", ok),
	}
	for _, tc := range []struct{ site, target, steps, sites string }{
		{"", "https://www.shop.test", "GET /, GET /items, GET /cart", "[{shop.test 4} {api.shop.test:8443 2} {stats.test 1}]"},
		{"www.shop.test", "https://www.shop.test", "GET /, GET /items, GET /cart", "[{shop.test 4} {api.shop.test:8443 2} {stats.test 1}]"},
		{"https://api.shop.test:8443/", "https://api.shop.test:8443", "GET /v1/me, POST /v1/cart", "[{api.shop.test:8443 2} {shop.test 4} {stats.test 1}]"},
	} {
		s, err := FromHAR(recorded(entries...), tc.site)
		if err != nil {
			t.Fatal(err)
		}
		if s.Target != tc.target || requestsOf(s) != tc.steps || fmt.Sprint(s.Sites) != tc.sites {
			t.Errorf("site %q: %s of %s, sites %v; want %s of %s, sites %s", tc.site, requestsOf(s), s.Target, s.Sites, tc.steps, tc.target, tc.sites)
		}
	}
	_, err := FromHAR(recorded(entries...), "pay.test")
	if words := domain.InWords(err); words[domain.English] != `nothing in this recording went to "pay.test". The sites in it: shop.test, stats.test, api.shop.test:8443` ||
		words[domain.Korean] != `이 기록에는 "pay.test" 사이트로 간 요청이 없어요. 기록에 있는 사이트: shop.test, stats.test, api.shop.test:8443` {
		t.Errorf("error = %v", words)
	}

	// One site has no others, whatever its images come from.
	if s := fromHAR(t, entries[:3]...); s.Sites != nil || s.Target != "https://www.shop.test" || requestsOf(s) != "GET /" {
		t.Errorf("%s of %s, sites %v", requestsOf(s), s.Target, s.Sites)
	}
	// An old name leads to the new one.
	s := fromHAR(t, entry("GET", "http://old.test/", "", `"status":301,"redirectURL":"https://shop.test/"`), entry("GET", "https://shop.test/", "", ok))
	if s.Target != "https://shop.test" || requestsOf(s) != "GET /" {
		t.Errorf("%s of %s", requestsOf(s), s.Target)
	}
	// Not every tool says where a redirect leads.
	if s := fromHAR(t, entry("GET", "http://shop.test/", "", `"status":301`), entry("GET", "https://shop.test/", "", ok), entry("GET", "https://shop.test/", "", ok)); requestsOf(s) != "GET /, GET /" {
		t.Errorf("steps: %s, want the redirect to be no step of its own", requestsOf(s))
	}
	// The browser had the page already, which makes it no redirect.
	s = fromHAR(t, entry("GET", "https://shop.test/", "", `"status":304`), entry("GET", "https://stats.test/collect", "", ok), entry("GET", "https://shop.test/", "", `"status":304`))
	if s.Target != "https://shop.test" || requestsOf(s) != "GET /, GET /" {
		t.Errorf("%s of %s", requestsOf(s), s.Target)
	}
	// A server that only ever redirects is tested all the same.
	if s := fromHAR(t, entries[1]); s.Target != "http://shop.test" || requestsOf(s) != "GET /" {
		t.Errorf("%s of %s", requestsOf(s), s.Target)
	}
}
