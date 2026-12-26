package runspec

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
)

// accounts are the ways in which visitors get a login.
func accounts() map[string]func(*RunSpec) {
	kim, lee := domain.Credential{Subject: "kim", Secret: "t-kim"}, domain.Credential{Subject: "lee", Secret: "t-lee"}
	login := func(path string) *LoginFlowSpec {
		return &LoginFlowSpec{
			Graph:     domain.ScenarioGraph{Nodes: []domain.Node{{ID: "in", APITemplateID: "in"}}},
			Templates: map[domain.ID]domain.APITemplate{"in": {Method: "POST", Path: path, PayloadTemplate: `{"user":"{{.username}}","password":"{{.password}}"}`}},
			Start:     "in",
		}
	}
	pool := func(entries ...domain.Credential) func(*RunSpec) {
		return func(r *RunSpec) {
			r.CredentialPool = &domain.CredentialPool{Strategy: domain.CredPool, Entries: entries}
		}
	}
	signIn := func(path string, scope domain.LoginScope) func(*RunSpec) {
		return func(r *RunSpec) {
			r.LoginFlow = login(path)
			r.CredentialPool = &domain.CredentialPool{Strategy: domain.CredLogin, LoginScope: scope, Entries: []domain.Credential{kim, lee}}
		}
	}
	return map[string]func(*RunSpec){
		"none":       func(*RunSpec) {},
		"tokens":     pool(domain.Credential{Secret: "t-kim"}, domain.Credential{Secret: "t-lee"}),
		"one token":  pool(kim),
		"named":      pool(kim, lee),
		"names only": pool(domain.Credential{Subject: "kim"}, domain.Credential{Subject: "lee"}),
		"a file": func(r *RunSpec) {
			r.CredentialPool = &domain.CredentialPool{Strategy: domain.CredPool, Source: &domain.CredentialSourceRef{Env: "T"}}
		},
		"mint":         func(r *RunSpec) { r.CredentialPool = &domain.CredentialPool{Strategy: domain.CredMint} },
		"login":        signIn("/login", ""),
		"shared login": signIn("/login", domain.LoginShared),
		"enter":        signIn("/v1/enter", ""),
		"nickname": func(r *RunSpec) {
			signIn("/play", "")(r)
			r.LoginFlow.Graph = domain.ScenarioGraph{
				Nodes: []domain.Node{{ID: "begin"}, {ID: "page", APITemplateID: "page"}, {ID: "in", APITemplateID: "in"}, {ID: "room", APITemplateID: "room"}},
				Edges: []domain.Edge{{From: "begin", To: "page", Weight: 1}, {From: "page", To: "in", Weight: 1}, {From: "in", To: "room", Weight: 1}},
			}
			r.LoginFlow.Start = "begin"
			r.LoginFlow.Templates = map[domain.ID]domain.APITemplate{
				"page": {Method: "GET", Path: "/play"},
				"in":   {Method: "POST", Path: "/play", PayloadTemplate: `{"nickname":"{{.username}}"}`},
				"room": {Method: "POST", Path: "/rooms", PayloadTemplate: `{"room":{{.userIndex}}}`},
			}
		},
		"sign-up": func(r *RunSpec) {
			r.CredentialPool = &domain.CredentialPool{Strategy: domain.CredBootstrapSignup, KeepAccounts: true, SignupFlow: &domain.SignupFlow{
				Steps: []domain.SignupStep{
					{ID: "new", Method: "POST", Path: "/users", Body: `{"email":"{{.visitor}}@corp.example"}`},
					{ID: "in", Method: "POST", Path: "/v2/enter", Body: `{"email":"{{.visitor}}@corp.example","password":"pw-1"}`},
					{ID: "home", Method: "POST", Path: "/addresses", Body: `{"name":"{{.visitor}}","city":"Seoul"}`},
				},
			}}
		},
	}
}

// steps is a journey from one step to the next. In every line: the request, its body, its
// headers and what it takes from the answer.
func steps(lines ...[4]string) RunSpec {
	r := RunSpec{TargetEnv: domain.TargetEnv{BaseURL: "http://localhost:3000"}, Start: "s1", Templates: make(map[domain.ID]domain.APITemplate)}
	for i, line := range lines {
		id := domain.ID(fmt.Sprintf("s%d", i+1))
		method, path, _ := strings.Cut(line[0], " ")
		t := domain.APITemplate{ID: id, Protocol: domain.ProtocolREST, Method: method, Path: path, PayloadTemplate: line[1]}
		if name, value, ok := strings.Cut(line[2], ": "); ok {
			t.Headers = map[string]string{name: value, "Accept": "x/y"}
		}
		if line[3] != "" {
			t.Extract = map[string]string{line[3]: "data." + line[3]}
		}
		r.Templates[id] = t
		r.Graph.Nodes = append(r.Graph.Nodes, domain.Node{ID: id, APITemplateID: id})
		if i > 0 {
			r.Graph.Edges = append(r.Graph.Edges, domain.Edge{From: domain.ID(fmt.Sprintf("s%d", i)), To: id, Weight: 1})
		}
	}
	return r
}

const (
	fixedLogin = `{"email":"me@corp.example","password":"pw-1"}`
	ownLogin   = `{"email":"user-{{.visitor}}@corp.example","password":"pw-1"}`
)

// TestWhereTheTokenGoes: into every step, in the form that the server wants, unless some step
// says itself where it belongs. The login of somebody else goes without.
func TestWhereTheTokenGoes(t *testing.T) {
	for name, c := range map[string]struct {
		with   string
		spec   RunSpec
		want   string // the Authorization header for whoever has a token, one a step
		header string // what is left of the one that was written in the last step
	}{
		"nothing written":      {"tokens", steps([4]string{"GET /a"}, [4]string{"GET /b"}), "Bearer {{.token}}|Bearer {{.token}}", ""},
		"from a file":          {"a file", steps([4]string{"GET /a"}), "Bearer {{.token}}", ""},
		"made on the way":      {"mint", steps([4]string{"GET /a"}), "Bearer {{.token}}", ""},
		"one for all":          {"one token", steps([4]string{"GET /a", "", "Authorization: Bearer t-me"}), "Bearer {{.token}}", "Bearer t-me"},
		"in place of another":  {"login", steps([4]string{"GET /a"}, [4]string{"GET /b", "", "authorization: Bearer t-me"}), "Bearer {{.token}}|Bearer {{.token}}", "Bearer t-me"},
		"as the server has it": {"sign-up", steps([4]string{"GET /a", "", "Authorization: Token t-me"}), "Token {{.token}}", "Token t-me"},
		"JWT":                  {"tokens", steps([4]string{"GET /a", "", "Authorization: jwt t-me"}), "jwt {{.token}}", "jwt t-me"},
		"without a scheme":     {"tokens", steps([4]string{"GET /a", "", "Authorization: t-me"}), "{{.token}}", "t-me"},
		"a name and a password": {"named", steps([4]string{"GET /a", "", "Authorization: Basic bWU6cHc="}),
			"Basic {{basicAuth .subject .token}}", "Basic bWU6cHc="},
		"the password of the site":  {"login", steps([4]string{"GET /a", "", "Authorization: Basic bWU6cHc="}), "", "Basic bWU6cHc="},
		"no name for it":            {"tokens", steps([4]string{"GET /a", "", "Authorization: Basic bWU6cHc="}), "", "Basic bWU6cHc="},
		"nobody knows how":          {"tokens", steps([4]string{"GET /a", "", "Authorization: Digest username=me, uri=/"}), "", "Digest username=me, uri=/"},
		"it says where":             {"tokens", steps([4]string{"GET /a", "", "Authorization: Bearer t-me"}, [4]string{"GET /b", "", "X-Session: {{.token}}"}), "|", ""},
		"in a body":                 {"named", steps([4]string{"POST /login", `{"user":"{{.subject}}","password":"{{ .token }}"}`}, [4]string{"GET /b"}), "|", ""},
		"in the address":            {"tokens", steps([4]string{"GET /a?key={{.token}}"}), "", ""},
		"from the login of one":     {"tokens", steps([4]string{"POST /login", fixedLogin, "", "access"}, [4]string{"GET /b", "", "Authorization: Bearer {{.access}}"}), "|Bearer {{.token}}", ""},
		"from that, on its own":     {"tokens", steps([4]string{"POST /login", fixedLogin, "", " access "}, [4]string{"GET /b", "", "Authorization: {{ .access }}"}), "|{{.token}}", ""},
		"from a login of their own": {"tokens", steps([4]string{"POST /login", ownLogin, "", "access"}, [4]string{"GET /b", "", "Authorization: Bearer {{.access}}"}), "Bearer {{.token}}|", "Bearer {{.access}}"},
		"from one or the other": {"tokens", steps([4]string{"POST /login", fixedLogin, "", "access"}, [4]string{"POST /guest", "", "", "access"}, [4]string{"GET /b", "", "Authorization: Bearer {{.access}}"}),
			"|Bearer {{.token}}|", "Bearer {{.access}}"},
		"from a login nobody knows":  {"tokens", steps([4]string{"POST /v1/enter", fixedLogin, "", "access"}, [4]string{"GET /b", "", "Authorization: Bearer {{.access}}"}), "|Bearer {{.token}}", ""},
		"from something with a name": {"tokens", steps([4]string{"POST /v1/enter", `{"userId":"kim"}`, "", "access"}, [4]string{"GET /b", "", "Authorization: Bearer {{.access}}"}), "Bearer {{.token}}|", "Bearer {{.access}}"},
		"nobody has one":             {"none", steps([4]string{"GET /a", "", "Authorization: Bearer t-me"}), "", "Bearer t-me"},
		"nobody has any":             {"names only", steps([4]string{"GET /a", "", "Authorization: Bearer t-me"}), "", "Bearer t-me"},
		"on several hosts":           {"a file", steps([4]string{"GET /a", "", "Authorization: Bearer t-me"}), "Bearer {{.token}}", "Bearer t-me"},
	} {
		accounts()[c.with](&c.spec)
		asked := fmt.Sprintf("%+v", c.spec.Templates)
		got, err := c.spec.Ready()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var own []string
		last := ""
		for i := range c.spec.Graph.Nodes {
			step := got.Templates[domain.ID(fmt.Sprintf("s%d", i+1))]
			own = append(own, header(domain.APITemplate{Headers: step.OwnLogin}, "Authorization"))
			last = header(step, "Authorization")
		}
		if strings.Join(own, "|") != c.want || last != c.header {
			t.Errorf("%s: %q with %q left, want %q with %q", name, own, last, c.want, c.header)
		}
		if asked != fmt.Sprintf("%+v", c.spec.Templates) {
			t.Errorf("%s: the spec as it was asked for changed", name)
		}
	}
}

// TestInPlaceOfAnother: whatever holds the token of somebody by its name gets the visitor's.
// Nobody can tell what the others are for, so they stay as they are.
func TestInPlaceOfAnother(t *testing.T) {
	const token, bearer = "t-kim", "Bearer t-kim"
	for written, want := range map[string]string{
		"Authorization: Bearer t-me":           bearer,
		"X-Auth-Token: t-me":                   token,
		"x-access-token: Bearer t-me":          bearer,
		"token: t-me":                          token,
		"accesstoken: t-me":                    token,
		"X-JWT: t-me":                          token,
		"X-ACCESS-TOKEN: t-me":                 token,
		"X-Id-Token: {{.access}}":              token,
		"X-Auth-Token: Basic bWU6cHc=":         "Basic bWU6cHc=",
		"X-Refresh-Token: t-me":                "t-me",
		"X-CSRF-Token: t-me":                   "t-me",
		"X-Api-Token: t-me":                    "t-me",
		"X-Guest-Token: t-me":                  "t-me",
		"X-Storefront-Access-Token: t-me":      "t-me",
		"X-Token-Type: t-me":                   "t-me",
		"X-Auth-Token: ":                       "",
		"Cookie: accessToken=t-me":             "accessToken=t-kim",
		"cookie: lang=ko; access_token=t-me":   "lang=ko; access_token=t-kim",
		"Cookie: token=t-me; lang=ko; sid=s-1": "token=t-kim; lang=ko; sid=s-1",
		"Cookie: jwt={{.access}}; cart=c-1":    "jwt=t-kim; cart=c-1",
		"Cookie: refreshToken=t-me; cartToken=c-1; csrftoken=x; auth=a": "refreshToken=t-me; cartToken=c-1; csrftoken=x; auth=a",
		`Cookie: access_token="Bearer t-me"; lang=ko`:                   `access_token="Bearer t-kim"; lang=ko`,
		`Cookie: access_token="t-me"`:                                   `access_token="t-kim"`,
		"Cookie: jwt=bearer%20t-me":                                     "jwt=bearer%20t-kim",
		"Cookie: accessToken=":                                          "accessToken=",
		"Cookie: accessToken={{.guest}}":                                "accessToken=g-1",
	} {
		r := steps([4]string{"POST /guest", "", "", "guest"}, [4]string{"POST /login", fixedLogin, "", "access"}, [4]string{"GET /me", "", written})
		r.Probe = &domain.Probe{}
		accounts()["login"](&r)
		got, err := r.Ready()
		if err != nil {
			t.Errorf("%s: %v", written, err)
			continue
		}
		name, _, _ := strings.Cut(written, ": ")
		req, err := load.Render(got.Templates["s3"], "http://t", domain.Credential{Subject: "kim", Secret: token}, map[string]string{"guest": "g-1"})
		if err != nil {
			t.Errorf("%s: %v", written, err)
			continue
		}
		if req.Headers[name] != want || req.Headers["Accept"] != "x/y" {
			t.Errorf("%s: %q, want %q", written, req.Headers, want)
		}
		// Whoever has written a script against such an API often has both, and the token is
		// the visitor's in either place.
		if req.Headers["Authorization"] != bearer {
			t.Errorf("%s: %q goes with it", written, req.Headers["Authorization"])
		}
		if h := r.Templates["s3"].Headers[name]; name+": "+h != written {
			t.Errorf("%s: the spec as it was asked for has %q now", written, h)
		}
	}
}

// TestAnOldTokenInTheirLogin: a login that was copied out of a browser comes with the token of
// whoever was signed in there, just like the steps. A login that was moved out of the journey
// has the same names in it. Either way the steps get the visitor's own.
func TestAnOldTokenInTheirLogin(t *testing.T) {
	for _, old := range []string{"Bearer t-me", "Bearer {{.access}}"} {
		r := steps([4]string{"POST /login", fixedLogin, "", "access"}, [4]string{"GET /a", "", "Authorization: " + old})
		accounts()["login"](&r)
		in := r.LoginFlow.Templates["in"]
		in.Headers = map[string]string{"Authorization": old}
		r.LoginFlow.Templates["in"] = in
		got, err := r.Ready()
		if err != nil {
			t.Fatal(err)
		}
		if own := got.Templates["s2"].OwnLogin["Authorization"]; own != "Bearer {{.token}}" {
			t.Errorf("%q in place of %q", own, old)
		}
		if gave := got.GaveWay(r); !slices.Equal(gave, []string{"Authorization"}) {
			t.Errorf("%q gave way to it, want the header", gave)
		}
	}
}

// TestWhatComesFromOne: the answer to the login of one person is that person's, whoever goes on
// with it.
func TestWhatComesFromOne(t *testing.T) {
	login := [4]string{"POST /login", fixedLogin, "", " access "}
	for name, c := range map[string]struct {
		with  string
		spec  RunSpec
		value string
		step  string
	}{
		"its id is in an address": {"login", steps(login, [4]string{"GET /users/{{ .access }}"}), "access", "POST /login"},
		"nobody needs it":         {"tokens", steps(login, [4]string{"GET /me"}), "", ""},
		"its token was replaced":  {"tokens", steps(login, [4]string{"GET /me", "", "Authorization: Bearer {{.access}}"}), "", ""},
		"it is called token":      {"tokens", steps([4]string{"POST /login", fixedLogin, "", "token"}, [4]string{"GET /me", "", "Authorization: Bearer {{.token}}"}), "", ""},
		"it is called subject":    {"named", steps([4]string{"POST /login", fixedLogin, "", "subject"}, [4]string{"GET /users/{{.subject}}"}), "", ""},
		"everybody has one":       {"tokens", steps([4]string{"POST /login", ownLogin, "", "access"}, [4]string{"GET /users/{{.access}}"}), "", ""},
		"all are the same anyway": {"one token", steps(login, [4]string{"GET /users/{{.access}}"}), "", ""},
	} {
		accounts()[c.with](&c.spec)
		c.spec.Probe = &domain.Probe{}
		got, err := c.spec.Ready()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if values, step := got.OfOne(); strings.Join(values, " ") != c.value || step != c.step {
			t.Errorf("%s: %q from %q, want %q from %q", name, values, step, c.value, c.step)
		}
	}
}

// TestNobodyBecomesSomebodyElse: a login in the journey that is the same for all gives way to
// those that the visitors have.
func TestNobodyBecomesSomebodyElse(t *testing.T) {
	home, me := [4]string{"GET /"}, [4]string{"GET /me"}
	login := [4]string{"POST /login", fixedLogin, "", "access"}
	const left, apart, stays = "left out", "for the load", "stays"
	for name, c := range map[string]struct {
		with     string
		spec     RunSpec
		probe    bool
		want     string // what becomes of the second step
		gaveWay  string
		stillSay string
	}{
		"they have signed in already":  {"login", steps(home, login, me), true, left, "POST /login", ""},
		"they have signed up already":  {"sign-up", steps(home, login, me), true, left, "POST /login", ""},
		"before the run":               {"login", steps(home, login, me), false, apart, "", ""},
		"they bring tokens":            {"tokens", steps(home, login, me), true, apart, "", ""},
		"they get tokens":              {"mint", steps(home, login, me), true, apart, "", ""},
		"on every machine":             {"a file", steps(home, login, me), false, apart, "", ""},
		"one token for all":            {"one token", steps(home, login, me), true, stays, "", ""},
		"one login for all":            {"shared login", steps(home, login, me), true, stays, "", ""},
		"no login at all":              {"none", steps(home, login, me), true, stays, "", ""},
		"a login of their own":         {"login", steps(home, [4]string{"POST /login", ownLogin}, me), true, stays, "", ""},
		"as they do it themselves":     {"enter", steps(home, [4]string{"POST /v1/enter", fixedLogin}, me), true, left, "POST /v1/enter", ""},
		"after they have signed up":    {"sign-up", steps(home, [4]string{"POST /v2/enter", fixedLogin}, me), true, left, "POST /v2/enter", ""},
		"what they do after it":        {"sign-up", steps(home, [4]string{"POST /addresses", `{"name":"Kim","city":"Seoul"}`}, me), true, stays, "", ""},
		"the same out of a log":        {"sign-up", steps(home, [4]string{"POST /addresses"}, me), true, stays, "", ""},
		"a new account out of a log":   {"sign-up", steps(home, [4]string{"POST /users"}, me), true, left, "POST /users", ""},
		"only a name and in a log":     {"nickname", steps(home, [4]string{"POST /play"}, me), true, left, "POST /play", ""},
		"only a name":                  {"nickname", steps(home, [4]string{"POST /play", `{"nickname":"kim"}`}, me), true, left, "POST /play", ""},
		"the first thing they do then": {"nickname", steps(home, [4]string{"POST /rooms", `{"room":7}`}, me), true, stays, "", ""},
		"nobody knows it is a login":   {"login", steps(home, [4]string{"POST /v1/enter", fixedLogin}, me), true, stays, "", ""},
		"an order with a password":     {"login", steps(home, [4]string{"POST /orders", `{"name":"Kim","phone":"01012345678","password":"1234"}`}, me), true, stays, "", ""},
		"the door of the whole site":   {"login", steps(home, [4]string{"POST /gate/login", `{"password":"staging"}`}, me), true, stays, "", ""},
		"with a cookie of its own":     {"tokens", steps(home, [4]string{"POST /login", fixedLogin, "Cookie: sid=s-me"}, me), true, apart, "", ""},
		"with a token of its own":      {"tokens", steps(home, [4]string{"POST /login", fixedLogin, "Authorization: Bearer t-me"}, me), true, apart, "", ""},
		"with the visitor's cookie":    {"tokens", steps(home, [4]string{"POST /login", fixedLogin, "Cookie: sid={{.token}}"}, me), true, apart, "", ""},
		"with the visitor's name":      {"named", steps(home, [4]string{"POST /login", fixedLogin, "X-User: {{ .subject }}"}, me), true, apart, "", ""},
		"another step needs its user":  {"login", steps(home, login, [4]string{"GET /users/{{.access}}"}), true, apart, "", ""},
		"another step has its token":   {"login", steps(home, login, [4]string{"GET /me", "", "Authorization: Bearer {{.access}}"}), true, left, "Authorization + POST /login", ""},
		"it brings their login":        {"tokens", steps(home, [4]string{"POST /v1/enter", fixedLogin, "", "access"}, [4]string{"GET /me", "", "Cookie: sid={{.access}}"}), true, apart, "", "Cookie (sid)"},
		"it brings something else":     {"tokens", steps(home, [4]string{"POST /v1/enter", fixedLogin, "", "access"}, [4]string{"GET /me", "", "Referer: {{.access}}"}), true, stays, "", ""},
		"it says who is there":         {"login", steps(home, [4]string{"POST /login", "", "", "access"}, [4]string{"GET /users/{{.access}}"}), true, stays, "", ""},
		"nobody needs to know":         {"login", steps(home, [4]string{"POST /login", "", "", "access"}, me), true, left, "POST /login", ""},
		"it is called token":           {"login", steps(home, [4]string{"POST /login", fixedLogin, "", "token"}, [4]string{"GET /me", "", "Authorization: Bearer {{.token}}"}), true, left, "POST /login", ""},
		"copied into every step":       {"tokens", steps(home, me, [4]string{"GET /b", "", "Authorization: Bearer t-me"}), true, stays, "Authorization", ""},
		"an old cookie":                {"tokens", steps(home, me, [4]string{"GET /b", "", "Cookie: lang=ko; sid=s-me"}), true, stays, "", "Cookie (sid)"},
		"an old cookie of Java":        {"mint", steps(home, me, [4]string{"GET /b", "", "Cookie: JSESSIONID=s-me; theme=dark; PHPSESSID=s-me"}), true, stays, "", "Cookie (JSESSIONID) Cookie (PHPSESSID)"},
		"an old cookie twice":          {"tokens", steps(home, [4]string{"GET /a", "", "Cookie: sid=s-me"}, [4]string{"GET /b", "", "Cookie: sid=s-me"}), true, stays, "", "Cookie (sid)"},
		"the login brings another":     {"login", steps(home, me, [4]string{"GET /b", "", "Cookie: lang=ko; JSESSIONID=s-me; sid=s-me"}), true, stays, "", "Cookie (JSESSIONID)"},
		"the sign-up brings another":   {"sign-up", steps(home, me, [4]string{"GET /b", "", "Cookie: ASP.NET_SessionId=s-me; sid=s-me"}), true, stays, "", "Cookie (ASP.NET_SessionId)"},
		"the login brings a new one":   {"login", steps(home, me, [4]string{"GET /b", "", "Cookie: lang=ko; sid=s-me"}), true, stays, "", ""},
		"a cookie about something":     {"tokens", steps(home, me, [4]string{"GET /b", "", "Cookie: lang=ko; csrftoken=c1"}), true, stays, "", ""},
		"another header":               {"login", steps(home, me, [4]string{"GET /b", "", "X-Auth-Token: t-me"}), true, stays, "X-Auth-Token", ""},
		"another header everywhere":    {"login", steps(home, [4]string{"GET /a", "", "X-Auth-Token: t-me"}, [4]string{"GET /b", "", "X-Auth-Token: t-me"}), true, stays, "X-Auth-Token", ""},
		"another header, empty":        {"tokens", steps(home, me, [4]string{"GET /b", "", "X-Auth-Token: "}), true, stays, "", ""},
		"another header from one":      {"tokens", steps(home, login, [4]string{"GET /b", "", "X-Auth: {{.access}}"}), true, apart, "", "X-Auth"},
		"a header of their own":        {"tokens", steps(home, me, [4]string{"GET /b", "", "X-Auth: {{.token}}"}), true, stays, "", ""},
		"the header of one":            {"one token", steps(home, me, [4]string{"GET /b", "", "X-Auth-Token: t-me"}), true, stays, "X-Auth-Token", ""},
		"the header of a shop":         {"login", steps(home, me, [4]string{"GET /b", "", "X-Shop-Access-Token: t-1"}), true, stays, "", "X-Shop-Access-Token"},
		"the token in a cookie":        {"tokens", steps(home, me, [4]string{"GET /b", "", "Cookie: lang=ko; accessToken=t-me"}), true, stays, "Cookie", ""},
		"and one that says no more":    {"tokens", steps(home, me, [4]string{"GET /b", "", "Cookie: accessToken=t-me; sid=s-me"}), true, stays, "Cookie", "Cookie (sid)"},
		"a cookie of their own":        {"tokens", steps(home, [4]string{"GET /a", "", "Cookie: sid={{.token}}"}, [4]string{"GET /b", "", "Cookie: lang=ko; sid={{.token}}"}), true, stays, "", ""},
		"in several places":            {"login", steps(login, [4]string{"GET /a", "", "X-Auth-Token: t-me"}, [4]string{"GET /b", "", "Authorization: Bearer t-me"}), true, stays, "Authorization + X-Auth-Token + POST /login", ""},
		"the key of the program":       {"login", steps(home, me, [4]string{"GET /b", "", "X-Api-Token: a1"}), true, stays, "", ""},
		"the password of the site":     {"login", steps(home, me, [4]string{"GET /b", "", "Authorization: Basic bWU6cHc="}), true, stays, "", "Authorization"},
		"a token in the address":       {"login", steps(home, me, [4]string{"GET /b?access_token=t-me&page=2"}), true, stays, "", "?access_token"},
		"a session in the address":     {"tokens", steps(home, me, [4]string{"GET /b.php?PHPSESSID=s-me&no=7"}), true, stays, "", "?PHPSESSID"},
		"a token in the body":          {"login", steps(home, me, [4]string{"POST /b", `{"item":7,"auth":{"accessToken": "t-me"}}`}), true, stays, "", "accessToken"},
		"a session in a form":          {"login", steps(home, me, [4]string{"POST /b", `sessionId=s-me&item=7`}), true, stays, "", "sessionId"},
		"the token of a card":          {"login", steps(home, me, [4]string{"POST /pay", `{"token":"tok_visa","cardToken":"c-1","userId":7}`}), true, stays, "", ""},
		"their own in the address":     {"tokens", steps(home, [4]string{"GET /a?token={{.token}}"}, [4]string{"POST /b?token={{ .token }}", `{"accessToken":"{{.token}}"}`}), true, stays, "", ""},
		"it is all there is":           {"login", steps(login), true, "", "", ""},
		"nothing but a way out":        {"login", steps(login, [4]string{}), true, "", "", ""},
		"left out by the user already": {"login", func() RunSpec { r := steps(home, login, me); r.Skip = []domain.ID{"s2"}; return r }(), true, left, "", ""},
	} {
		accounts()[c.with](&c.spec)
		if c.probe {
			c.spec.Probe = &domain.Probe{}
		} else {
			c.spec.UserCount = 5
		}
		if name == "nothing but a way out" {
			delete(c.spec.Templates, "s2")
			c.spec.Graph.Nodes[1].APITemplateID = ""
		}
		asked, written := fmt.Sprintf("%+v", c.spec.Templates), maps.Clone(c.spec.Templates["s2"].Headers)
		got, err := c.spec.Ready()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if asked != fmt.Sprintf("%+v", c.spec.Templates) {
			t.Errorf("%s: the spec as it was asked for changed", name)
		}
		ids := make(map[domain.ID]bool)
		for _, n := range got.Graph.Nodes {
			ids[n.ID] = true
		}
		became := stays
		switch step := got.Templates["s2"]; {
		case len(c.spec.Graph.Nodes) < 3:
			if !got.Templates["s1"].SomebodyElse || !ids["s1"] {
				t.Errorf("%s: %+v", name, got.Templates["s1"])
			}
			continue
		case !ids["s2"]:
			became = left
		case step.SomebodyElse:
			became = apart
			maps.DeleteFunc(written, func(_, value string) bool { return strings.Contains(value, "{{") }) // the visitor's
			if len(step.OwnLogin) > 0 || !maps.Equal(step.Headers, written) {
				t.Errorf("%s: it goes with %q and %v, want %v", name, step.OwnLogin, step.Headers, written)
			}
		}
		if became != c.want || ids["s1"] == (name == "in several places") || !ids["s3"] {
			t.Errorf("%s: %s, want %s (%v)", name, became, c.want, slices.Collect(maps.Keys(ids)))
		}
		if gave := strings.Join(got.GaveWay(c.spec), " + "); gave != c.gaveWay {
			t.Errorf("%s: %q gave way, want %q", name, gave, c.gaveWay)
		}
		var brought []domain.SetCookies
		if got.LogsIn() {
			brought = []domain.SetCookies{{Set: []*http.Cookie{{Name: "lang", Value: "ko"}}}, {Set: []*http.Cookie{{Name: "sid", Value: "s-1"}}}}
		}
		if still := strings.Join(got.StillShared(brought), " "); still != c.stillSay {
			t.Errorf("%s: still shared %q, want %q", name, still, c.stillSay)
		}
		perhaps := map[string]string{"nobody knows it is a login": "POST /v1/enter", "it brings something else": "POST /v1/enter", "an order with a password": "POST /orders"}[name]
		if may := strings.Join(got.PerhapsLogins(), " "); may != perhaps {
			t.Errorf("%s: %q may be logins, want %q", name, may, perhaps)
		}
	}
}
