package load

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

// TestWhoComesIn: after which requests the server may take the visitor for somebody else, and
// what in them people are told of.
func TestWhoComesIn(t *testing.T) {
	const nobody, somebody = "nobody", "" // or where the login of somebody else stands
	no, token, cookie := brought{}, brought{token: true}, brought{cookie: true}
	for _, c := range []struct {
		line string
		got  brought
		want string
	}{
		{"GET /me", no, nobody},
		{"GET /orders", cookie, nobody},
		{"POST /admin/impersonate", no, somebody},

		// A login that isn't the visitor's.
		{"GET /me | X-Api-Key: k-1", no, "X-Api-Key"},
		{"GET /me | Cookie: lang=ko; sid=abc", no, "Cookie sid"},
		{"GET /me?access_token=t-2", no, "?access_token"},
		{`POST /start {"sessionId":"abc"}`, no, "sessionId"},
		{"GET /me | X-User: {{.found}}", no, "X-User"},
		{"GET /me | X-User: {{.visitor}}-{{.found}}", no, "X-User"},
		{"GET /me | X-User: {{.visitor}}-{{.userIndex}}", no, "X-User"},
		{"GET /me | X-User: {{.theirs}}", no, nobody},
		{"GET /me | Authorization: Bearer {{.token}}", no, nobody},

		// What has nothing to do with who asks.
		{"GET /me | Sec-Fetch-User: ?1", no, nobody},
		{"GET /me | X-CSRF-Token: abc", no, nobody},
		{"GET /me | X-Tenant-Id: 7", no, nobody},
		{"GET /me | Cookie: ajs_user_id=7; lang=ko", no, nobody},

		// Whoever says who they are stays the same, unless they log in as somebody else.
		{`POST /login {"email":"{{.visitor}}@example.com","password":"pw"}`, token, nobody},
		{`POST /v1/enter {"secret":"k-1","email":"{{.visitor}}@example.com"}`, no, "secret"},
		{`POST /v1/enter {"api_key":"k-1","email":"{{.visitor}}@example.com"}`, token, "api_key"},
		{`POST /v1/enter {"adminPassword":"pw","email":"{{.visitor}}@example.com"}`, token, "adminPassword"},
		{`POST /v1/enter {"adminPassword":"pw","adminEmail":"{{.visitor}}@example.com"}`, token, nobody}, // of their own company
		{`POST /v1/enter {"master_password":"pw","email":"{{.visitor}}@example.com"}`, token, "master_password"},
		{`POST /v1/enter {"userPassword":"pw","email":"{{.visitor}}@example.com"}`, token, nobody},
		{`POST /v1/enter {"grant":"5f0c4d0e9a517d3c","email":"{{.visitor}}@example.com"}`, no, "grant"},
		{`POST /v1/enter {"with":"abc","email":"{{.visitor}}@example.com"}`, token, nobody},
		{`POST /v1/enter {"since":"2026-12-26","email":"{{.visitor}}@example.com"}`, token, nobody},
		{`POST /v1/enter {"joined":"2026-12-26","email":"{{.visitor}}@example.com"}`, token, nobody},
		{`POST /v1/enter {"grant":"client_credentials","email":"{{.visitor}}@example.com"}`, token, nobody},
		{`POST /v1/enter {"productCode":"ab12cd34","email":"{{.visitor}}@example.com"}`, token, nobody},
		{`POST /v1/enter {"idempotencyKey":"5f0c4d0e9a517d3c","email":"{{.visitor}}@example.com"}`, token, nobody},
		{`POST /v1/enter {"captchaToken":"5f0c4d0e9a517d3c","email":"{{.visitor}}@example.com"}`, no, nobody},
		{`POST /v1/enter {"phone":"01012345678","email":"{{.visitor}}@example.com"}`, no, nobody},
		{`POST /v1/enter {"client_id":"5f0c4d0e9a517d3c","email":"{{.visitor}}@example.com"}`, token, nobody},
		{`POST /v1/enter {"csrf":"5f0c4d0e9a517d3c","email":"{{.visitor}}@example.com"}`, token, nobody},
		{`POST /v1/enter {"secret":"{{.found}}","email":"{{.visitor}}@example.com"}`, token, nobody},
		{`POST /v1/enter {"secret":"k-1","email":"{{.visitor}}@example.com","password":"pw"}`, token, nobody},
		{`POST /v1/enter {"secret":"k-1","email":"{{.visitor}}@example.com","otp":"{{.found}}"}`, token, nobody},
		{`POST /v1/enter {"secret":"k-1","idToken":"{{.token}}"}`, token, nobody},
		{`POST /signup {"secret":"k-1","email":"{{.visitor}}@example.com"}`, token, nobody},
		{"POST /v1/enter | Authorization: Bearer {{.token}}", token, nobody},
		{`POST /v1/enter {"refreshToken":"{{.token}}"}`, token, nobody},
		{"POST /v1/enter", token, somebody},
		{`POST /login {"email":"kim@corp.example","password":"pw"} | Authorization: Bearer {{.token}}`, no, somebody},
		{`POST /v1/find {"email":"kim@corp.example"} | Authorization: Bearer {{.token}}`, no, nobody},
		{`POST /v1/find {"email":"kim@corp.example"} | Authorization: Bearer {{.token}}`, token, somebody},

		// The doors of those who run the site, and those for tests.
		{"GET /admin/jwt", no, somebody},
		{"GET /dev/jwt", no, somebody},
		{"GET /admin/me/session", no, nobody},
		{"GET /admin/me/session", token, somebody},
		{"GET /admin/orders", no, nobody},
		{"DELETE /admin/sessions/7", no, nobody},
		{"POST /admin/auth/logout", no, nobody},

		// Who is named in it.
		{"POST /login", no, somebody},
		{"POST /me/login", no, nobody},
		{`POST /me/login {"pin":"1234"}`, no, somebody},
		{"GET /login/as/kim", no, somebody},
		{`POST /admin/check {"password":"pw"}`, no, somebody},
		{`POST /password/check {"password":"pw"}`, no, nobody},
		{`POST /me/profile {"email":"kim@corp.example"}`, cookie, nobody},
		{`POST /users {"email":"kim@corp.example","password":"pw"}`, no, somebody},
		{`POST /users {"email":"{{.found}}","password":"pw"}`, no, nobody},
		{`POST /users {"email":"{{.found}}","password":"pw"}`, cookie, somebody},
		{`POST /users {"password":"pw"}`, cookie, nobody},
		{"GET /token", token, nobody},
		{"GET /auth/token/refresh", token, nobody},
		{"GET /token/kim", token, somebody},
		{"GET /token/kim", no, nobody},

		// A password, a code or a key is enough, too.
		{`POST /start {"password":"pw"}`, no, somebody},
		{`POST /password/verify {"password":"pw"}`, no, nobody},
		{`POST /start {"smsCode":"123456"}`, no, somebody},
		{`POST /start {"smsCode":"{{.found}}"}`, no, nobody},
		{`POST /start {"smsCode":"{{.found}}"}`, cookie, somebody},
		{`POST /password/verify {"smsCode":"{{.found}}"}`, cookie, nobody},
		{`POST /start {"with":"abc"}`, no, nobody},
		{`POST /start {"with":"abc"}`, cookie, somebody},
		{`POST /start {"with":"U2FsdGVkX1+vupppZksvRf5pq5g5XjFRlipRkwB0K1Y="}`, no, somebody},
		{`POST /start {"refresh":"0b8e6c1e-5f0c-4d0e-9a51-7d3c3c8a1b2f"}`, no, somebody},
		{`POST /start {"refresh":true}`, no, nobody},
		{`POST /start {"nickname":"kim"}`, cookie, nobody},
		{`POST /start {"shopId":"7"}`, cookie, nobody},
		{`POST /start {"scope":"all"}`, cookie, nobody},
		{`POST /start {"name":"Kim","type":"b"}`, cookie, nobody},
	} {
		_, steps := stepsOf([]string{c.line})
		where, may := letsIn(steps["s0"], map[string]bool{"token": true, "theirs": true, "found": false}, false, c.got)
		if !may {
			where = nobody
		}
		if where != c.want {
			t.Errorf("%s, %+v: %q, want %q", c.line, c.got, where, c.want)
		}
	}

	_, steps := stepsOf([]string{"GET /me | X-Api-Key: k-1"})
	if where, may := letsIn(steps["s0"], nil, true, no); may {
		t.Errorf("%s: the server has just shown the visitor with that", where)
	}
}

// TestCookiesThatAreNews: a server may send its cookies with every answer, and it takes them away by
// sending them once more.
func TestCookiesThatAreNews(t *testing.T) {
	at, _ := url.Parse("http://127.0.0.1/")
	first := domain.SetCookies{From: at, Set: []*http.Cookie{{Name: "sid", Value: "one"}}}
	for set, want := range map[string]bool{
		"sid=two": true, "SESSION=one": true, "lang=ko; sid=two": true,
		"sid=one": false, "lang=ko": false, "XSRF-TOKEN=x": false, "sid=": false, "sid=gone; -": false,
	} {
		answer := domain.SetCookies{From: at}
		for _, one := range strings.Split(set, "; ") {
			if one == "-" { // the browser forgets it
				answer.Set[len(answer.Set)-1].MaxAge = -1
				continue
			}
			name, value, _ := strings.Cut(one, "=")
			answer.Set = append(answer.Set, &http.Cookie{Name: name, Value: value})
		}
		c := newLoginCookies([]domain.SetCookies{first, answer})
		if got := c.news(1); got != want {
			t.Errorf("%s: %v", set, got)
		}
	}
}
