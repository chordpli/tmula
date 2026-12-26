package load

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

// site is a server with accounts. Those of the admin, me and kim were there before the run, and
// whatever a teardown sends, nobody may delete them.
type site struct {
	first  string // by what it knows people before anything else: "token", "cookie" or "key"
	tells  string // what GET /me answers: "who" it is, only their "id", only that all is "ok", or "nothing": 404
	keeps  bool   // whoever logs in keeps the cookie they had before
	obeys  bool   // a search finds whom it was asked for, and not everybody
	people map[string]string
	inside map[string]string // whose session a cookie is of. "?kim" has only said who they are
	asked  []string          // what it was asked to delete, and whom that hit
	heard  []string          // all requests
}

const theAdmin, theOther = "1", "2"

func newSite(first, tells string, keeps, obeys bool) *site {
	return &site{first: first, tells: tells, keeps: keeps, obeys: obeys,
		people: map[string]string{theAdmin: "admin@corp.example", theOther: "me@corp.example", "3": "kim@corp.example"}, inside: map[string]string{}}
}

// sender is who sends a request, as this server sees it.
func (s *site) sender(r *http.Request) string {
	is := map[string]string{}
	for _, token := range []string{r.Header.Get("Authorization"), r.Header.Get("X-Auth-Token"), r.URL.Query().Get("access_token")} {
		if id := strings.TrimPrefix(strings.TrimPrefix(token, "Bearer "), "t-"); s.people[id] != "" {
			is["token"] = id
		}
	}
	for _, name := range []string{"SESSION", "sid"} {
		if ck, err := r.Cookie(name); err == nil && s.people[s.inside[ck.Value]] != "" {
			is["cookie"] = s.inside[ck.Value]
		}
	}
	if r.Header.Get("X-Api-Key") == "k-1" || strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
		is["key"] = theAdmin
	}
	for _, by := range []string{s.first, "token", "cookie", "key"} {
		if is[by] != "" {
			return is[by]
		}
	}
	return ""
}

func (s *site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.heard = append(s.heard, r.Method+" "+r.URL.Path)
	short := strings.HasPrefix(r.URL.Path, "/v2/") // it says no more than it has to
	r.URL.Path = strings.TrimPrefix(r.URL.Path, "/v2")
	if method := r.URL.Query().Get("_method"); method != "" {
		r.Method = method
	}
	in := map[string]any{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		_ = json.NewDecoder(r.Body).Decode(&in)
	} else if r.ParseForm() == nil {
		for name := range r.Form {
			in[name] = r.Form.Get(name)
		}
	}
	for name := range r.URL.Query() {
		in[name] = r.URL.Query().Get(name)
	}
	says := func(names ...string) string {
		for _, name := range names {
			if text := fmt.Sprint(in[name]); in[name] != nil && text != "" {
				return text
			}
		}
		return ""
	}
	find := func(name string) string {
		for id, is := range s.people {
			if name != "" && (is == name || strings.HasPrefix(is, name+"@")) {
				return id
			}
		}
		return ""
	}
	cookie := ""
	if ck, err := r.Cookie("SESSION"); err == nil {
		cookie = ck.Value
	}
	enter := func(id string) {
		if cookie == "" || !s.keeps {
			cookie = "s-" + strconv.Itoa(len(s.inside)+1)
			http.SetCookie(w, &http.Cookie{Name: "SESSION", Value: cookie, Path: "/"})
		}
		s.inside[cookie] = id
	}
	answer := func(status int, value any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(value)
	}
	person := func(id string) map[string]any {
		who := map[string]any{"id": json.Number(id), "email": s.people[id], "token": "t-" + id, "access": "t-" + id, "phone": "", "manager": map[string]any{"id": json.Number(theAdmin)}}
		if short {
			delete(who, "email")
		}
		return who
	}
	newest := func() string {
		return slices.MaxFunc(slices.Collect(maps.Keys(s.people)), func(a, b string) int {
			return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b)) // 103 came after 3
		})
	}
	leave := func(id string) {
		s.asked = append(s.asked, r.Method+" "+r.URL.Path+": "+s.people[id])
		if s.people[id] == "" {
			answer(http.StatusNotFound, nil)
			return
		}
		delete(s.people, id)
		answer(http.StatusOK, map[string]any{"ok": true})
	}

	sender, path := s.sender(r), r.URL.Path
	asAdmin := strings.HasPrefix(path, "/admin/")
	last := path[strings.LastIndex(path, "/")+1:]
	name := says("email", "username", "kakaoId", "accessToken", "user")
	switch what := r.Method + " " + strings.TrimPrefix(path, "/admin"); {
	case r.Method == http.MethodGet && (last == "csrf" || last == "form" || last == "login"):
		if cookie == "" {
			enter("")
		}
		answer(http.StatusOK, map[string]any{"csrf": "c-1", "token": "c-1"})
	case what == "POST /users", what == "POST /customers", what == "POST /signup/guest", what == "POST /v1/accounts:signUp":
		if id := find(name); id != "" {
			answer(http.StatusConflict, nil)
			return
		}
		id := strconv.Itoa(100 + len(s.people))
		if s.people[id] = name; name == "" {
			s.people[id] = "guest" + id
		}
		if !asAdmin && (sender == "" || s.people[sender] != "" && sender != theAdmin && sender != theOther) {
			enter(id)
		}
		answer(http.StatusCreated, person(id))
	case strings.HasPrefix(what, "POST /auth/kakao"):
		id := find(name)
		if id == "" {
			id = strconv.Itoa(100 + len(s.people))
			s.people[id] = name
		}
		enter(id)
		answer(http.StatusOK, person(id))
	case what == "POST /me/check", what == "POST /password/verify", what == "POST /me/profile", what == "POST /me/login":
		answer(http.StatusOK, map[string]any{"ticket": "k-7", "token": "t-" + sender})
	case path == "/v1/pass": // the token of somebody, and no cookie
		answer(http.StatusOK, person(theOther))
	case last == "approve", last == "agree", last == "gate", path == "/email/verify":
		answer(http.StatusOK, nil)
	case last == "token" && says("secret", "apiKey") == "k-1": // whoever the key belongs to, whatever else it says
		enter(theOther)
		answer(http.StatusOK, person(theOther))
	case last == "login" || last == "id" || last == "password" || last == "verify" || last == "otp" || last == "enter" || last == "start" ||
		last == "reissue" || last == "refresh" || last == "token" || strings.HasPrefix(path, "/dev/"):
		id := find(name)
		switch pending := strings.TrimPrefix(s.inside[cookie], "?"); {
		case id != "" && says("password") == "" && r.Method == http.MethodPost: // the first of two steps
			enter("?" + id)
			answer(http.StatusOK, map[string]any{"next": "password"})
			return
		case id != "":
		case name != "": // nobody is called that
			answer(http.StatusUnauthorized, nil)
			return
		case pending != s.inside[cookie]:
			id = pending
		case last == "otp":
			id = sender
		case strings.HasPrefix(says("refresh", "refreshToken"), "t-"):
			id = strings.TrimPrefix(says("refresh", "refreshToken"), "t-")
		case says("password", "payload") != "":
			id = theAdmin
		default: // a key, a device, a refresh token, a page for tests
			id = theOther
		}
		enter(id)
		answer(http.StatusOK, person(id))
	case (what == "POST /auth/logout" || what == "DELETE /auth/session") && sender == "":
		answer(http.StatusUnauthorized, nil)
	case what == "POST /auth/logout", what == "DELETE /auth/session":
		delete(s.inside, cookie)
		answer(http.StatusOK, nil)
	case says("act", "leave") != "":
		leave(sender)
	case what == "GET /status":
		answer(http.StatusOK, map[string]any{"user": person(newest())})
	case what == "GET /ranking":
		answer(http.StatusOK, map[string]any{"user": person("3")})
	case what == "GET /user" && s.obeys && find(name) != "":
		answer(http.StatusOK, person(find(name)))
	case r.Method == http.MethodGet && (path == "/me" || path == "/user" || path == "/users/me" || path == "/auth/session" || path == "/userinfo"):
		switch {
		case s.tells == "nothing":
			answer(http.StatusNotFound, nil)
		case s.tells == "ok" || sender == "":
			answer(http.StatusOK, map[string]any{"ok": sender != ""})
		case s.tells == "id":
			answer(http.StatusOK, map[string]any{"data": map[string]any{"user": map[string]any{"id": json.Number(sender)}}})
		default:
			who := person(sender)
			delete(who, "token")
			who["friends"] = []any{map[string]any{"id": json.Number(theOther)}}
			if sender == theAdmin { // the admin sees who came last
				who["lastUser"], who["members"] = s.people[newest()], []any{map[string]any{"email": s.people[newest()]}}
			}
			answer(http.StatusOK, map[string]any{"data": map[string]any{"user": who}})
		}
	case last == "reasons", last == "codes":
		answer(http.StatusOK, map[string]any{"list": []any{map[string]any{"code": "R01"}}})
	case path == "/user/workspaces":
		answer(http.StatusOK, map[string]any{"workspaces": []any{map[string]any{"id": 9000 + len(sender)}}})
	case strings.HasPrefix(what, "DELETE /workspaces/"), last == "dashboard", last == "home", last == "confirm":
		answer(http.StatusOK, nil)
	case what == "GET /users/lookup", what == "GET /users/latest", what == "POST /users/find":
		id := find(name)
		if !s.obeys && r.Method == http.MethodGet {
			id = theOther
		}
		answer(http.StatusOK, map[string]any{"q": name, "id": json.Number(id), "email": s.people[id]})
	case what == "GET /users", what == "GET /member/list":
		all := []any{}
		for _, id := range slices.Sorted(maps.Keys(s.people)) {
			if want := says("q", "email"); !s.obeys || want == "" || s.people[id] == want {
				all = append(all, map[string]any{"id": json.Number(id), "email": s.people[id]})
			}
		}
		answer(http.StatusOK, map[string]any{"users": all})
	case last == "switch":
		enter(says("to"))
		answer(http.StatusOK, nil)
	case strings.HasPrefix(what, "POST /users/") && last == "x7":
		leave(strings.Split(what, "/")[2])
	case asAdmin && last == "withdraw", path == "/admin/x7":
		leave(find(name))
	case strings.HasPrefix(what, "POST /members/") && last == "leave":
		leave(strings.Split(what, "/")[2])
	case last == "x7", last == "leave", last == "close", last == "withdraw", last == "bye", last == "unregister", what == "DELETE /me", what == "DELETE /user", what == "DELETE /users/me",
		what == "POST /account/delete", what == "POST /deleteAccount", what == "POST /account/terminate", what == "DELETE /users", what == "DELETE /account", what == "POST /users/delete" && says("password") != "":
		leave(sender)
	case what == "POST /users/delete" && !asAdmin && says("email") != "": // only to be sure
		leave(sender)
	case what == "POST /users/delete", path == "/test/users/delete", what == "POST /v1/accounts:delete":
		id := says("id", "idx")
		if id == "" {
			id = find(name)
		}
		if ids, ok := in["ids"].([]any); ok {
			id = fmt.Sprint(ids[0])
		}
		if token := says("idToken"); token != "" {
			id = strings.TrimPrefix(token, "t-")
		}
		leave(id)
	case r.Method == http.MethodDelete:
		id := last
		if id = strings.TrimPrefix(plain(id), "t-"); s.people[id] == "" {
			id = find(id)
		}
		leave(id)
	default:
		answer(http.StatusNotFound, map[string]any{"error": what})
	}
}

// stepsOf reads the steps of a flow: "POST /login {"password":"pw"} | X-Api-Key: k-1 -> token adm=access".
func stepsOf(lines []string) (g domain.ScenarioGraph, steps map[domain.ID]domain.APITemplate) {
	steps = make(map[domain.ID]domain.APITemplate)
	for i, line := range lines {
		id := domain.ID(fmt.Sprintf("s%d", i))
		request, brings, _ := strings.Cut(line, " -> ")
		parts := strings.Split(request, " | ")
		first := strings.SplitN(parts[0]+" ", " ", 3)
		step := domain.APITemplate{ID: id, Method: first[0], Path: first[1], PayloadTemplate: strings.TrimSpace(first[2]), Headers: map[string]string{"Accept": "*/*"}, Extract: map[string]string{}}
		for _, h := range parts[1:] {
			name, value, _ := strings.Cut(h, ": ")
			step.Headers[name] = value
		}
		for _, what := range strings.Fields(brings) {
			name, path, other := strings.Cut(what, "=")
			if !other {
				path = name
			}
			step.Extract[name] = path
		}
		steps[id] = step
		if g.Nodes = append(g.Nodes, domain.Node{ID: id, APITemplateID: id}); i > 0 {
			g.Edges = append(g.Edges, domain.Edge{From: g.Nodes[i-1].ID, To: id, Weight: 1})
		}
	}
	return g, steps
}

// errNotIn is the error of a visitor who couldn't sign up in the first place.
var errNotIn = errors.New("signing up")

// tornDown signs somebody up at a server, deletes the account again, and returns why that was not
// done, if it wasn't.
func tornDown(t *testing.T, server string, adapter Adapter, up, down []string) error {
	t.Helper()
	r := NewRunner(adapter, server, nil, WithCorrelationIDs("run-1", ""))
	graph, steps := stepsOf(up)
	flow := SignupFlow{Graph: graph, Templates: steps, Start: "s0"}
	for _, step := range steps {
		if step.Extract["token"] != "" {
			flow.TokenVar = "token"
		}
		if step.Extract["id"] != "" {
			flow.SubjectVar = "id"
		}
	}
	signUp, err := NewSignupRunner(NewRunner(adapter, server, steps, WithCorrelationIDs("run-1", "")), flow, 1)
	if err != nil {
		t.Fatal(err)
	}
	cred, err := signUp(context.Background(), 0)
	var anyway madeAnyway
	if errors.As(err, &anyway) {
		cred = anyway.MadeAccount() // nobody can use it, but it has to go as well
	} else if err != nil {
		return fmt.Errorf("%w: %w", errNotIn, err)
	}
	graph, steps = stepsOf(down)
	if !cred.Made {
		return domain.Tell("not made by the run", "")
	}
	user := VirtualUser{ID: "teardown-0", Cred: cred, Vars: map[string]string{"userIndex": "0", "subject": cred.Subject, VisitorVar: cred.Visitor}}
	return r.Teardown(context.Background(), graph, steps, "s0", len(down), user, 1)
}

// The parts of the flows that follow.
const (
	joins    = `POST /users {"email":"{{.visitor}}@example.com","password":"pw","name":"Kim","agree":true} -> id token`
	joinsIn  = `POST /users {"email":"{{.visitor}}@example.com","password":"pw","name":"Kim","agree":true} -> id` // a cookie is all they have then
	kakao    = `POST /auth/kakao/login {"kakaoId":"{{.visitor}}"} -> id token`
	logsIn   = `POST /login {"email":"{{.visitor}}@example.com","password":"pw"} -> token`
	adminIn  = `POST /admin/login {"username":"admin","password":"pw"}`
	adminPw  = `POST /admin/login {"password":"pw"}`
	bossIn   = `POST /login {"email":"me@corp.example","password":"pw"}`
	made     = `POST /admin/users {"email":"{{.visitor}}@example.com","password":"pw"} -> id`
	form     = `GET /csrf -> csrf`
	gate     = `POST /gate {"password":"staging"}` // it opens the site, and doesn't ask who comes
	bye      = `DELETE /me | Authorization: Bearer {{.token}}`
	byeThere = `DELETE /me`
	withKey  = `DELETE /admin/users/{{.subject}} | X-Api-Key: k-1`
	withIt   = ` | Authorization: Bearer {{.token}}`
)

const (
	always  = "token cookie key" // whichever of these the server goes by first
	never   = ""
	unasked = always + " unasked" // the server need not say who it is
	// With " id" at the end, it is enough to hear the number of the account.
)

// teardowns are what visitors sign up with, and what is to delete them again.
var teardowns = map[string]struct {
	up, down []string
	gone     string // where the account is gone after it. Anywhere else it is left, and that is told
	says     string // why it is left
}{
	// Nobody else is in sight.
	"their token":                {[]string{joins}, []string{bye}, unasked, ""},
	"their cookie":               {[]string{joinsIn}, []string{byeThere}, unasked, ""},
	"by Kakao":                   {[]string{kakao}, []string{bye}, unasked, ""},
	"after a login":              {[]string{joinsIn, logsIn}, []string{bye}, unasked, ""},
	"after another login":        {[]string{joins}, []string{logsIn, bye}, unasked, ""},
	"with a form":                {[]string{form, strings.Replace(joinsIn, `"agree"`, `"_csrf":"{{.csrf}}","agree"`, 1)}, []string{form, `POST /member/withdraw {"reason":"R01","_csrf":"{{.csrf}}"}`}, unasked, ""},
	"after some more about them": {[]string{joinsIn, `POST /me/profile {"nickname":"x","bio":"hi"}`}, []string{byeThere}, unasked, ""},
	"with a reason":              {[]string{joins}, []string{"GET /member/withdraw/reasons | Authorization: Bearer {{.token}} -> code=list.0.code", `POST /member/withdraw {"reason":"{{.code}}","password":"pw"} | Authorization: Bearer {{.token}}`}, unasked, ""},
	"their password with it":     {[]string{joinsIn}, []string{`POST /member/withdraw {"password":"pw","reason":"R01"}`}, unasked, ""},
	"their password, in a form":  {[]string{joinsIn}, []string{"POST /users/me/leave password=pw&reason=R01"}, unasked, ""},
	"their phone at last":        {[]string{joinsIn, `POST /me/profile {"phone":"01012345678"}`}, []string{`POST /member/withdraw {"reason":"R01"}`}, unasked, ""},
	"terms, and a code":          {[]string{`POST /terms/7/agree {"marketing":true}`, `POST /email/verify {"email":"{{.visitor}}@example.com","code":"000000"}`, joinsIn}, []string{`POST /member/withdraw {"reason":"R01"}`}, unasked, ""},
	"by the query of a page":     {[]string{joinsIn}, []string{"GET /me?act=leave"}, unasked, ""},
	"and they log out at last":   {[]string{joins}, []string{bye, "POST /auth/logout" + withIt}, unasked, ""},
	"a token for their cookie":   {[]string{joinsIn}, []string{`POST /me/check {"password":"pw"} -> token`, bye}, unasked, ""},
	"a new token, and no more":   {[]string{joins}, []string{`POST /v2/auth/refresh {"refreshToken":"{{.token}}"} -> token`, bye}, unasked, ""},
	"and already at the sign-up": {[]string{`POST /v2/users {"email":"{{.visitor}}@example.com","password":"pw"} -> id first=token`, `POST /v2/auth/refresh {"refreshToken":"{{.first}}"} -> token`}, []string{bye}, unasked, ""},
	"the id that a login brings": {[]string{strings.Replace(joins, "id token", "token", 1)}, []string{`POST /v2/login {"email":"{{.visitor}}@example.com","password":"pw"} -> who=id`, "DELETE /users/{{.who}} | X-Api-Key: k-1"}, unasked, ""},
	"and log out for good":       {[]string{joinsIn}, []string{"POST /me/x7", "POST /auth/logout"}, unasked, ""},
	"and more is done after it":  {[]string{joins}, []string{bye, `POST /terms/7/agree {"marketing":false}`, "GET /me/nowhere"}, unasked, ""},
	"a new form at the end":      {[]string{strings.Replace(joins, "id token", "id", 1), "GET /csrf -> csrf"}, []string{`POST /auth/refresh {"refreshToken":"{{.token}}"} -> token`, byeThere}, unasked, ""},
	"in an app that is tested":   {[]string{"GET /test/form -> csrf", joinsIn, `POST /me/profile {"bio":"x","_csrf":"{{.csrf}}"}`}, []string{`POST /test/member/withdraw {"reason":"R01"}`}, unasked, ""},
	"what they have goes first":  {[]string{joins}, []string{"GET /user/workspaces | Authorization: Bearer {{.token}} -> ws=workspaces.0.id", "DELETE /workspaces/{{.ws}} | Authorization: Bearer {{.token}}", "DELETE /user | Authorization: Bearer {{.token}}"}, unasked, ""},
	"their password once more":   {[]string{joinsIn}, []string{`POST /password/verify {"password":"pw"}`, `POST /me/check {"password":"pw"} -> ticket`, "DELETE /me?ticket={{.ticket}}"}, unasked, ""},
	"what a program sends":       {[]string{joins + ""}, []string{bye + " | Accept-Language: ko | X-App-Version: 3.1 | X-Request-Id: {{uuid}} | X-CSRF-Token: c-1 | Referer: http://localhost/me | Cookie: lang=ko; theme=dark"}, unasked, ""},
	"a guest":                    {[]string{`POST /signup/guest {"clientKey":"web"} -> id token`}, []string{bye}, unasked, ""},
	"Firebase":                   {[]string{`POST /v1/accounts:signUp?key=AIzaSyA1b2C3d4E5f6G7h8 {"returnSecureToken":true} -> id token`}, []string{`POST /v1/accounts:delete?key=AIzaSyA1b2C3d4E5f6G7h8 {"idToken":"{{.token}}"}`}, unasked, ""},
	"a new token for the old":    {[]string{joins}, []string{`POST /auth/refresh {"refreshToken":"{{.token}}"} -> token`, bye}, unasked, ""},
	"or already at the sign-up":  {[]string{joinsIn + " refresh=token", `POST /reissue {"refresh":"{{.refresh}}"} -> token=access`}, []string{bye}, unasked, ""},

	// The request says whose account it is. Then it doesn't matter who sends it.
	"the id, with a key":          {[]string{joins}, []string{withKey}, unasked, ""},
	"the id, with a copied token": {[]string{joins}, []string{"DELETE /users/{{.subject}} | Authorization: Bearer t-1"}, unasked, ""},
	"the id, after an admin":      {[]string{joins}, []string{adminIn, "GET /admin/dashboard", "DELETE /admin/users/{{.subject}}", "GET /admin/home"}, unasked, ""},
	"the id, after a password":    {[]string{kakao}, []string{adminPw + " -> adm=token", "DELETE /admin/users/{{.subject}} | Authorization: Bearer {{.adm}}"}, unasked, ""},
	"the id, after two steps":     {[]string{form, joinsIn}, []string{"GET /admin/login -> csrf", adminIn, `POST /admin/login/otp {"code":"000000","_csrf":"{{.csrf}}"}`, "DELETE /admin/users/{{.subject}} | X-CSRF-Token: {{.csrf}}"}, unasked, ""},
	"the id, made by an admin":    {[]string{adminIn, made}, []string{"DELETE /admin/users/{{.subject}}"}, unasked, ""},
	"the id in the body":          {[]string{joins}, []string{`POST /users/delete {"id":{{.subject}}} | X-Api-Key: k-1`}, unasked, ""},
	"the name":                    {[]string{joins}, []string{"DELETE /admin/users/{{.visitor}}@example.com | X-Api-Key: k-1"}, unasked, ""},
	"the id, for a new state":     {[]string{joins}, []string{adminIn, "GET /admin/codes -> code=list.0.code", `POST /admin/users/{{.subject}}/x7 {"why":"{{.code}}"}`}, unasked, ""},
	"the id, and a code":          {[]string{joins}, []string{adminIn, "GET /admin/codes -> code=list.0.code", `DELETE /admin/users/{{.subject}} {"why":"{{.code}}"}`}, unasked, ""},
	"the id, by another name":     {[]string{joins}, []string{`POST /users/delete {"idx":{{.subject}}} | X-Api-Key: k-1`}, unasked, ""},
	"the id, and a look after it": {[]string{joins}, []string{"POST /admin/users/{{.subject}}/x7 | X-Api-Key: k-1", "GET /admin/users/{{.subject}} | X-Api-Key: k-1"}, unasked, ""},
	"the id, where people leave":  {[]string{joins}, []string{"POST /members/{{.subject}}/leave | X-Api-Key: k-1"}, unasked, ""},
	"the name, after a page":      {[]string{joins}, []string{adminIn, "GET /admin/home", `POST /admin/x7 {"email":"{{.visitor}}@example.com"}`}, unasked, ""},
	"the name, for an admin":      {[]string{joins}, []string{`POST /admin/members/withdraw {"email":"{{.visitor}}@example.com"} | X-Api-Key: k-1`}, unasked, ""},
	"the name, for a test":        {[]string{joins}, []string{`POST /admin/users/delete {"email":"{{.visitor}}@example.com"} | X-Api-Key: k-1`}, unasked, ""},
	"the name, in a test":         {[]string{joins}, []string{`POST /test/users/delete {"email":"{{.visitor}}@example.com"} | X-Api-Key: k-1`}, unasked, ""},
	"and a logout after it":       {[]string{joins}, []string{`POST /account/terminate {"email":"{{.visitor}}@example.com"}` + withIt, "POST /auth/logout" + withIt}, unasked, ""},
	"a key and a password":        {[]string{joins}, []string{`POST /auth/token {"client_secret":"k-1","email":"{{.visitor}}@example.com","password":"pw"} -> token`, bye}, unasked, ""},

	// Somebody else may be in sight, so the server is asked who it is.
	"every request has a key":          {[]string{joins + ""}, []string{bye + " | X-Api-Key: k-1"}, "token cookie", "because of X-Api-Key"},
	"their name, to be sure":           {[]string{joins}, []string{`DELETE /user {"email":"{{.visitor}}@example.com"} | X-Api-Key: k-1`}, "token cookie", "because of X-Api-Key"},
	"a key at the sign-up":             {[]string{strings.Replace(joins, " -> ", " | X-Api-Key: k-1 -> ", 1)}, []string{bye}, always, ""},
	"the password of the site":         {[]string{strings.Replace(joinsIn, " -> ", " | Authorization: Basic c2l0ZTpwdw== -> ", 1)}, []string{"DELETE /me | Authorization: Basic c2l0ZTpwdw=="}, never, ""},
	"an admin made them":               {[]string{bossIn + " -> token", strings.Replace(made, " -> ", " | Authorization: Bearer {{.token}} -> ", 1)}, []string{logsIn, bye}, always, ""},
	"an admin made them, and left":     {[]string{adminIn, made, logsIn}, []string{bye}, always, ""},
	"and they came in":                 {[]string{adminIn, made, logsIn}, []string{byeThere}, always, ""},
	"their first login made them":      {[]string{adminIn, kakao}, []string{byeThere}, always, ""},
	"somebody else came in between":    {[]string{joinsIn, bossIn, logsIn}, []string{bye}, always, ""},
	"or with whatever they get":        {[]string{joinsIn, bossIn, strings.TrimSuffix(logsIn, " -> token")}, []string{bye}, always, ""},
	"an admin came after them":         {[]string{joinsIn, logsIn, adminIn}, []string{bye}, "token key", "because of POST /admin/login"},
	"the gate of the site":             {[]string{joinsIn}, []string{gate, byeThere}, always, ""},
	"and before the sign-up":           {[]string{gate, joinsIn}, []string{byeThere}, always, ""},
	"an admin, and their own token":    {[]string{joins}, []string{adminPw + " -> admin=token", "GET /admin/dashboard | Authorization: Bearer {{.admin}}", bye}, "token key", "because of POST /admin/login"},
	"a login in two steps":             {[]string{joinsIn, `POST /login {"username":"{{.visitor}}@example.com"}`, `POST /login {"password":"pw"} -> token`}, []string{bye}, always, ""},
	"a login in two steps, by cookies": {[]string{joinsIn}, []string{`POST /login/id {"username":"{{.visitor}}@example.com"}`, `POST /login/password {"password":"pw"}`, byeThere}, always, ""},
	"and a detail of the site's":       {[]string{adminIn, made, logsIn}, []string{"GET /shop/codes -> code=list.0.code", `DELETE /me {"type":"{{.code}}"}` + withIt}, always, ""},
	"and what they have found":         {[]string{adminIn, made, logsIn}, []string{"GET /me" + withIt, "GET /shop/codes" + withIt + " -> code=list.0.code", `POST /me/leave {"reason":"{{.code}}"}` + withIt}, always, "because of POST /admin/login"},
	"and what may be somebody else's":  {[]string{adminIn, made, logsIn}, []string{"GET /shop/codes" + withIt + " -> code=list.0.code", "GET /me" + withIt, `POST /me/leave {"reason":"{{.code}}"}` + withIt}, never, "GET /shop/codes: the server may take the visitor for somebody else because of POST /admin/login"},
	"and a code":                       {[]string{adminIn, made, logsIn}, []string{"GET /shop/codes -> code=list.0.code", `DELETE /me {"otp":"{{.code}}"}` + withIt}, always, ""},
	"and a form":                       {[]string{adminIn, made, logsIn}, []string{form, `DELETE /me {"_csrf":"{{.csrf}}"}` + withIt}, always, ""},
	"and their session goes, too":      {[]string{adminIn, made, logsIn}, []string{bye, "DELETE /auth/session" + withIt}, always, ""},
	"a look at their session":          {[]string{adminIn, made, logsIn}, []string{"GET /auth/session" + withIt, "POST /me/leave" + withIt}, always, "because of POST /admin/login"},
	"or an admin's, but not first":     {[]string{joins}, []string{adminIn, "GET /me?access_token={{.token}}", "POST /me/leave?access_token={{.token}}"}, "token key", "because of POST /admin/login"},
	"with their token in the address":  {[]string{adminIn, made, logsIn}, []string{"GET /me?access_token={{.token}}", "POST /me/leave?access_token={{.token}}"}, always, "because of POST /admin/login"},
	"or at who they are":               {[]string{adminIn, made, logsIn}, []string{"GET /userinfo" + withIt, "POST /me/leave" + withIt}, always, "because of POST /admin/login"},
	"the id of whoever asks, as them":  {[]string{strings.Replace(joins, "id token", "token", 1)}, []string{"GET /me" + withIt + " -> who=data.user.id", "DELETE /users/{{.who}} | X-Api-Key: k-1"}, always + " id", ""},
	"and it isn't the first they find": {[]string{joins}, []string{"GET /users/latest | X-Api-Key: k-1 -> who=id", "GET /me" + withIt + " -> who=data.user.id", "DELETE /users/{{.who}} | X-Api-Key: k-1"}, always + " id", ""},
	"a look comes first":               {[]string{joins}, []string{adminPw, "GET /me | Authorization: Bearer {{.token}}", "POST /me/leave | Authorization: Bearer {{.token}}"}, "token key", "because of POST /admin/login"},
	"and it is somebody else's":        {[]string{joins}, []string{"GET /me | Authorization: Bearer {{.token}}", adminPw, "POST /me/leave | Authorization: Bearer {{.token}}"}, never, "because of POST /admin/login"},
	"a look with another login":        {[]string{joins}, []string{adminPw + " -> admin=token", "GET /me | Authorization: Bearer {{.token}}", "POST /me/leave | Authorization: Bearer {{.admin}}"}, never, ""},

	// It is somebody else, or nobody can tell.
	"an admin logs in":                  {[]string{joins}, []string{`POST /admin/login {"id":"admin","password":"pw"} -> token`, bye}, never, "because of POST /admin/login"},
	"with nothing but a password":       {[]string{kakao}, []string{adminPw + " -> token", bye}, never, "because of POST /admin/login"},
	"and by a cookie":                   {[]string{joinsIn}, []string{adminPw, byeThere}, never, "because of POST /admin/login"},
	"after a code":                      {[]string{joinsIn, `POST /login/id {"username":"{{.visitor}}@example.com"}`, `POST /login/verify {"code":"000000"} -> token`}, []string{adminPw + " -> token", bye}, never, ""},
	"after two steps":                   {[]string{joinsIn, `POST /login/id {"username":"{{.visitor}}@example.com"}`, `POST /login/password {"password":"pw"} -> token`}, []string{adminPw + " -> token", bye}, never, ""},
	"by its token":                      {[]string{joins}, []string{adminIn + " -> admin=token", "DELETE /me | Authorization: Bearer {{.admin}}"}, never, "because of POST /admin/login"},
	"as a program":                      {[]string{joins}, []string{"POST /oauth/token grant_type=client_credentials&client_id=web&client_secret=s-1 -> admin=token", "DELETE /me | Authorization: Bearer {{.admin}}"}, never, "because of POST /oauth/token"},
	"a token after that":                {[]string{joinsIn}, []string{adminIn, `POST /me/check {"password":"pw"} -> token`, "DELETE /accounts/{{.token}}"}, never, "POST /me/check: the visitor's e-mail address or login isn't next to"},
	"a ticket after that":               {[]string{joinsIn}, []string{adminIn, `POST /me/check {"password":"pw"} -> ticket`, "DELETE /me?ticket={{.ticket}}"}, never, "because of POST /admin/login"},
	"their name in a header":            {[]string{joinsIn}, []string{adminIn, "DELETE /me | User-Agent: test-{{.visitor}}"}, never, "because of POST /admin/login"},
	"the site's, and then an admin":     {[]string{joinsIn}, []string{gate, adminIn, byeThere}, never, "because of POST /gate"},
	"with a PIN next to it":             {[]string{joinsIn}, []string{`POST /login {"pin":"1234","password":"pw"}`, byeThere}, never, "because of POST /login"},
	"whoever unregisters":               {[]string{joinsIn}, []string{adminIn, `POST /auth/unregister {"email":"{{.visitor}}@example.com","password":"pw"}`, byeThere}, never, "because of POST /admin/login"},
	"one of the staff":                  {[]string{joinsIn}, []string{bossIn + " -> token", bye}, never, "because of POST /login"},
	"in two steps":                      {[]string{joinsIn}, []string{`POST /login/id {"username":"me"}`, `POST /login/password {"password":"pw"}`, byeThere}, never, "because of POST /login/id"},
	"at an address of its own":          {[]string{joinsIn}, []string{`POST /v1/enter {"email":"me@corp.example","password":"pw"} -> token`, "POST /me/close | X-Auth-Token: {{.token}}"}, never, "because of POST /v1/enter"},
	"and what that brings":              {[]string{joinsIn}, []string{`POST /v1/enter {"email":"me@corp.example","password":"pw"} -> who=id`, "DELETE /me?by={{.who}}"}, never, "POST /v1/enter"},
	"one of them, after the sign-up":    {[]string{joinsIn, bossIn + " -> token"}, []string{bye}, never, "because of POST /login"},
	"with whatever that brings":         {[]string{joinsIn, bossIn}, []string{bye}, never, "because of POST /login"},
	"a password, after the sign-up":     {[]string{joinsIn, `POST /gate/login {"password":"staging"}`}, []string{byeThere}, never, "because of POST /gate/login"},
	"with a token of the form":          {[]string{joins}, []string{"GET /admin/login -> csrf", `POST /admin/login {"password":"pw","_csrf":"{{.csrf}}"} -> token`, bye + " | X-CSRF-Token: {{.csrf}}"}, never, "because of POST /admin/login"},
	"the form says it, too":             {[]string{form, joinsIn}, []string{"GET /admin/login -> csrf", `POST /admin/login {"username":"admin","password":"pw","_csrf":"{{.csrf}}"}`, `POST /member/withdraw {"reason":"R01","_csrf":"{{.csrf}}"}`}, never, "because of POST /admin/login"},
	"an admin at no such address":       {[]string{joinsIn}, []string{`POST /v1/enter {"password":"pw"}`, byeThere}, never, "because of POST /v1/enter"},
	"an admin made them, by a password": {[]string{adminPw, made}, []string{byeThere}, never, "because of POST /admin/login"},
	"an admin made them, by a token":    {[]string{bossIn + " -> token", strings.Replace(made, " -> ", " | Authorization: Bearer {{.token}} -> ", 1)}, []string{byeThere}, never, "because of POST /login"},
	"an admin made customers":           {[]string{bossIn + " -> token", `POST /admin/customers {"email":"{{.visitor}}@example.com"} | Authorization: Bearer {{.token}} -> id`}, []string{bye}, never, "because of POST /login"},
	"an admin released them":            {[]string{joinsIn, adminIn, "POST /admin/users/{{.id}}/approve"}, []string{byeThere}, never, "because of POST /admin/login"},
	"and with a key":                    {[]string{strings.Replace(joinsIn, " -> ", " | X-Api-Key: k-1 -> ", 1)}, []string{"DELETE /me | X-Api-Key: k-1"}, never, ""},
	"their mail, to be sure":            {[]string{joinsIn}, []string{adminIn, `POST /member/withdraw {"email":"{{.visitor}}@example.com"}`}, never, "because of POST /admin/login"},
	"a refresh token of one":            {[]string{joins}, []string{`POST /api/token/refresh {"refresh":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2ln"} -> token=access`, bye}, never, "because of POST /api/token/refresh"},
	"by another name":                   {[]string{joins}, []string{`POST /reissue {"refresh":"0b8e6c1e-5f0c-4d0e-9a51-7d3c3c8a1b2f"} -> fresh=access`, "DELETE /me | Authorization: Bearer {{.fresh}}"}, never, "because of POST /reissue"},
	"for a new cookie":                  {[]string{joinsIn}, []string{`POST /reissue {"refresh":"0b8e6c1e-5f0c-4d0e-9a51-7d3c3c8a1b2f"}`, byeThere}, never, "because of POST /reissue"},
	"in the address":                    {[]string{joins}, []string{"GET /reissue?refresh_token=r-1 -> token", bye}, never, "because of GET /reissue"},
	"after the sign-up":                 {[]string{joinsIn, `POST /reissue {"refresh":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2ln"} -> token=access`}, []string{bye}, never, "because of POST /reissue"},
	"in a cookie":                       {[]string{joinsIn, "POST /auth/refresh | Cookie: refreshToken=r-1 -> token"}, []string{bye}, never, "because of POST /auth/refresh (Cookie refreshToken)"},
	"in a header":                       {[]string{joinsIn, "POST /auth/refresh | X-Refresh-Token: r-1 -> token"}, []string{bye}, never, "because of POST /auth/refresh (X-Refresh-Token)"},
	"in the usual header":               {[]string{joinsIn, "POST /auth/refresh | Authorization: Bearer r-1 -> token"}, []string{bye}, never, "because of POST /auth/refresh (Authorization)"},
	"the token of a page for tests":     {[]string{joins}, []string{"GET /dev/token/2 -> token", bye}, never, "because of GET /dev/token/2"},
	"by a name":                         {[]string{joins}, []string{"GET /dev/token/me -> token", bye}, never, "because of GET /dev/token/me"},
	"by a question":                     {[]string{joins}, []string{"GET /test/token?user=me -> token", bye}, never, "because of GET /test/token"},
	"the token for a key":               {[]string{joins}, []string{`POST /start {"apiKey":"k-1"} -> token`, bye}, never, "because of POST /start"},
	"with one for the form":             {[]string{joinsIn}, []string{form, `POST /auth/token {"apiKey":"k-1","csrf":"{{.csrf}}"} -> token`, bye}, never, "because of POST /auth/token"},
	"and in a header":                   {[]string{joinsIn}, []string{form, `POST /auth/token {"apiKey":"k-1"} | X-CSRF-Token: {{.csrf}} -> token`, bye}, never, "because of POST /auth/token"},
	"a key, after the sign-up":          {[]string{joinsIn, `POST /auth/token {"apiKey":"k-1"} -> token`}, []string{bye}, never, "because of POST /auth/token"},
	"a page for tests, after it":        {[]string{joinsIn, "GET /dev/token/1 -> token"}, []string{bye}, never, "because of GET /dev/token/1"},
	"or before the next form":           {[]string{strings.Replace(joins, "id token", "id", 1), "POST /v1/pass", "GET /csrf -> csrf"}, []string{bye}, "cookie", "because of POST /v1/pass"},
	"what a phone company says":         {[]string{joins}, []string{`POST /start {"ci":"ci-1"} -> token`, bye}, never, "because of POST /start"},
	"and for a device":                  {[]string{joins}, []string{`POST /start {"deviceId":"d-1"} -> token`, bye}, never, "because of POST /start"},
	"by what nobody knows":              {[]string{joinsIn}, []string{`POST /start {"with":"U2FsdGVkX1+vupppZksvRf5pq5g5XjFRlipRkwB0K1Y="}`, byeThere}, never, "because of POST /start"},
	"a login that nobody can read":      {[]string{joinsIn}, []string{`POST /login {"payload":"U2FsdGVkX19abcdef0123456789"}`, byeThere}, never, "because of POST /login"},
	"a cookie of somebody":              {[]string{joinsIn}, []string{"DELETE /me | Cookie: _platform_session=s-me"}, "token cookie key", ""},
	"a page that says goodbye":          {[]string{joinsIn}, []string{adminIn, "GET /me/bye"}, never, "because of POST /admin/login"},
	"and one after it":                  {[]string{adminPw, made}, []string{"GET /me/bye", "GET /admin/home"}, never, "because of POST /admin/login"},
	"and a look at them after it":       {[]string{adminPw, made}, []string{"GET /me/bye", "GET /admin/users/{{.subject}}"}, never, "because of POST /admin/login"},
	"and more after it":                 {[]string{adminPw, made}, []string{"GET /me/bye", logsIn, gate, "GET /admin/home"}, never, "because of POST /admin/login"},
	"what nobody knows, and a page":     {[]string{adminPw, made}, []string{"POST /me/x7 -> ok", "GET /admin/home?ok={{.ok}}"}, never, "because of POST /admin/login"},
	"after a token of somebody":         {[]string{joinsIn}, []string{`POST /reissue {"refresh":"0b8e6c1e-5f0c-4d0e-9a51-7d3c3c8a1b2f"}`, "GET /me/bye"}, never, "because of POST /reissue"},
	"or a page for tests":               {[]string{joins}, []string{"GET /dev/token/2 -> token", "GET /me/bye"}, never, "because of GET /dev/token/2"},
	"by the query, as an admin":         {[]string{adminPw, made}, []string{"GET /me?act=leave"}, never, "because of POST /admin/login"},
	"by a name in the query":            {[]string{adminPw, made}, []string{"GET /me?leave=1"}, never, "because of POST /admin/login"},
	"and by their id after that":        {[]string{adminPw, made}, []string{"GET /me?leave=1", "DELETE /users/{{.subject}}"}, never, "because of POST /admin/login"},
	"a page that shows the newest":      {[]string{adminPw, made}, []string{"GET /status", "POST /me/leave"}, never, "because of POST /admin/login"},
	"a search for them":                 {[]string{adminPw, made}, []string{"GET /user?email={{.visitor}}@example.com", "POST /me/leave"}, never, "because of POST /admin/login"},
	"and by a key in between":           {[]string{joins}, []string{"GET /me" + withIt, `POST /start {"apiKey":"k-1"}`, "POST /me/leave" + withIt}, never, "because of POST /start"},
	"and they log out in between":       {[]string{joinsIn}, []string{"GET /me | X-Api-Key: k-1", "POST /auth/logout | X-Api-Key: k-1", "POST /me/leave | X-Api-Key: k-1"}, never, "(X-Api-Key)"},
	"their manager":                     {[]string{joins}, []string{"GET /me" + withIt + " -> boss=data.user.manager.id", "DELETE /users/{{.boss}} | X-Api-Key: k-1"}, never, "GET /me: the visitor's e-mail address or login isn't next to"},
	"and as they log in":                {[]string{joins}, []string{`POST /v2/login {"email":"{{.visitor}}@example.com","password":"pw"} -> boss=manager.id`, "DELETE /users/{{.boss}} | X-Api-Key: k-1"}, never, "POST /v2/login: the visitor's e-mail address or login isn't next to"},
	"what is empty":                     {[]string{joins}, []string{"GET /me" + withIt + " -> who=data.user.phone", "DELETE /users/{{.who}} | X-Api-Key: k-1"}, never, "GET /me: {{.who}} is empty"},
	"and then all records may be":       {[]string{joins}, []string{"GET /me" + withIt + " -> it=data.user.phone", "DELETE /records/{{.it}}" + withIt}, never, "DELETE /records/{it} may be about all"},
	"whoever is called by a number":     {[]string{joins}, []string{"GET /ranking -> who=user.id", `POST /users/delete {"idx":{{.who}}}`}, never, "GET /ranking: the visitor's e-mail address or login isn't next to"},
	"and if that is written out":        {[]string{joins}, []string{`POST /users/delete {"idx":3} | X-Api-Key: k-1`}, never, "because of X-Api-Key"},
	"one of all, as a record":           {[]string{joins}, []string{"GET /users" + withIt + " -> found=users.0.id", "DELETE /records/{{.found}}" + withIt}, never, "GET /users: the visitor's e-mail address or login isn't next to"},
	"one of a list, as a record":        {[]string{joins}, []string{"GET /member/list" + withIt + " -> found=users.0.id", "DELETE /records/{{.found}}" + withIt}, never, "GET /member/list: the visitor's e-mail address or login isn't next to"},
	"and what only an admin sees":       {[]string{joins}, []string{"GET /admin/codes" + withIt + " -> code=list.0.code", "DELETE /records/{{.code}}" + withIt}, never, "GET /admin/codes: the visitor's e-mail address or login isn't next to"},
	"a friend of theirs":                {[]string{joins}, []string{"GET /me" + withIt + " -> friend=data.user.friends.0.id", "DELETE /users/{{.friend}} | X-Api-Key: k-1"}, never, "GET /me: the visitor's e-mail address or login isn't next to"},
	"by a query that nobody knows":      {[]string{adminPw, made}, []string{"GET /me?act=x7"}, never, "because of POST /admin/login"},
	"by the query, with DELETE":         {[]string{adminPw, made}, []string{"DELETE /me?act=leave"}, never, "because of POST /admin/login"},
	"by a method in the query":          {[]string{adminPw, made}, []string{"PUT /me?_method=DELETE"}, never, "because of POST /admin/login"},
	"their mail next to a key":          {[]string{joins}, []string{`POST /users/delete {"email":"{{.visitor}}@example.com"} | X-Api-Key: k-1`}, never, "because of X-Api-Key"},
	"their mail once more":              {[]string{joins}, []string{`POST /account/delete {"email":"{{.visitor}}@example.com"} | X-Api-Key: k-1`}, never, "or take out X-Api-Key if you don't need it"},
	"and in one word":                   {[]string{joins}, []string{`POST /deleteAccount {"email":"{{.visitor}}@example.com"} | Authorization: Bearer t-2`}, never, "Write {{.token}} there instead, or {{.subject}} into the address"},
	"their id, at /me":                  {[]string{joins}, []string{`DELETE /me {"id":{{.subject}}} | X-Api-Key: k-1`}, "token cookie", "X-Api-Key"},
	"their id, to be sure":              {[]string{joins}, []string{`POST /withdraw {"id":{{.subject}}} | X-Api-Key: k-1`}, never, "because of X-Api-Key"},
	"and that somebody unregisters":     {[]string{joins}, []string{`POST /auth/unregister {"id":{{.subject}}} | X-Api-Key: k-1`}, never, "because of X-Api-Key"},
	"the account of an admin":           {[]string{joins}, []string{`DELETE /admin/account {"email":"{{.visitor}}@example.com"} | X-Api-Key: k-1`}, never, "because of X-Api-Key"},
	"next to their token":               {[]string{joins}, []string{"POST /me/leave | Authorization: Bearer t-2 | X-Auth-Token: {{.token}}"}, never, "or take out Authorization if you don't need it"},
	"the id of whoever has the key":     {[]string{joinsIn, `POST /auth/token {"secret":"k-1","email":"{{.visitor}}@example.com"} -> id token`}, []string{withKey}, never, "not made by the run"},
	"and their id":                      {[]string{joins}, []string{`POST /account/terminate {"userId":{{.subject}}} | X-Api-Key: k-1`}, never, "because of X-Api-Key"},
	"with DELETE":                       {[]string{joins}, []string{`DELETE /users {"email":"{{.visitor}}@example.com"} | X-Api-Key: k-1`}, never, "because of X-Api-Key"},
	"their id and a password":           {[]string{joins}, []string{`POST /users/delete {"id":{{.subject}},"password":"pw"} | X-Api-Key: k-1`}, never, "because of X-Api-Key"},
	"a key next to their name":          {[]string{joins}, []string{`POST /auth/token {"secret":"k-1","email":"{{.visitor}}@example.com"} -> token`, bye}, never, "because of POST /auth/token (secret)"},
	"and what it brings":                {[]string{joins}, []string{`POST /auth/token {"secret":"k-1","email":"{{.visitor}}@example.com"} -> adm=token`, "DELETE /me | Authorization: Bearer {{.adm}}"}, never, "because of POST /auth/token (secret)"},
	"and whom it shows":                 {[]string{joins}, []string{`POST /auth/token {"apiKey":"k-1","email":"{{.visitor}}@example.com"} -> who=id`, "DELETE /users/{{.who}}"}, never, "POST /auth/token: the visitor's e-mail address or login isn't next to"},
	"and as they sign up":               {[]string{joins, `POST /auth/token {"secret":"k-1","email":"{{.visitor}}@example.com"} -> token`}, []string{bye}, never, "because of POST /auth/token (secret)"},
	"their mail, at /me":                {[]string{adminPw, made}, []string{`DELETE /me {"email":"{{.visitor}}@example.com"}`}, never, "because of POST /admin/login"},
	"in two requests":                   {[]string{adminPw, made}, []string{`POST /member/withdraw {"reason":"R01"} -> ok`, `POST /member/withdraw/confirm {"ok":"{{.ok}}"}`}, never, "because of POST /admin/login"},
	"no such page":                      {[]string{joins}, []string{"GET /me/nowhere" + withIt}, never, "GET /me/nowhere answered 404"},
	"no such page in between":           {[]string{joins}, []string{"DELETE /workspaces/7" + withIt, "GET /me/nowhere" + withIt, "DELETE /user" + withIt}, never, "GET /me/nowhere answered 404"},
	"everybody is on the list":          {[]string{joins}, []string{"GET /admin/users?q={{.visitor}}@example.com | X-Api-Key: k-1 -> found=users.0.id", "DELETE /admin/users/{{.found}} | X-Api-Key: k-1"}, "obeys", "GET /admin/users: the visitor's e-mail address or login isn't next to what it has found"},
	"the first of them all":             {[]string{joins}, []string{"GET /admin/users | X-Api-Key: k-1 -> found=users.0.id", "DELETE /admin/users/{{.found}} | X-Api-Key: k-1"}, never, "GET /admin/users: the visitor's e-mail address or login isn't next to"},
	"somebody is found":                 {[]string{joins}, []string{"GET /admin/users/lookup?user={{.visitor}} | X-Api-Key: k-1 -> found=id", "DELETE /admin/users/{{.found}} | X-Api-Key: k-1"}, "obeys", "GET /admin/users/lookup: the visitor's e-mail address or login isn't next to what it has found"},
	"the last one":                      {[]string{joins}, []string{"GET /admin/users/latest | X-Api-Key: k-1 -> found=id", "DELETE /admin/users/{{.found}} | X-Api-Key: k-1"}, never, "GET /admin/users/latest: the visitor's e-mail address or login isn't next to"},
	"by the query, after an admin":      {[]string{joinsIn}, []string{adminIn, "GET /me?act=leave"}, never, "because of POST /admin/login"},
	"all that were found":               {[]string{joins}, []string{"GET /users?q={{.visitor}}@example.com -> found=users.0.id", `POST /users/delete {"ids":["{{.found}}"]}`}, "obeys", "GET /users: the visitor's e-mail address or login isn't next to"},
	"the id of whoever asks":            {[]string{joins}, []string{"GET /me | Authorization: Bearer t-2 -> who=data.user.id", "DELETE /users/{{.who}} | Authorization: Bearer t-1"}, "cookie id", "GET /me: the visitor's e-mail address or login isn't next to"},
	"the id for a name":                 {[]string{joins}, []string{`POST /users/find {"email":"me@corp.example"} -> who=id`, `POST /users/delete {"id":{{.who}}} | X-Api-Key: k-1`}, never, "POST /users/find: the visitor's e-mail address or login isn't next to"},
	"a token in the body":               {[]string{joinsIn}, []string{"GET /test/token?user=me -> token", `POST /me/close {"refresh":"{{.token}}"}`}, never, "because of GET /test/token"},
	"and next to the visitor":           {[]string{joins}, []string{"GET /users -> found=users.0.id", `DELETE /admin/users/{{.found}} {"for":"{{.subject}}"} | X-Api-Key: k-1`}, never, "GET /users: the visitor's e-mail address or login isn't next to"},
	"another account":                   {[]string{joinsIn, `POST /me/switch {"to":2} | X-Reason: x`}, []string{byeThere}, never, "because of POST /me/switch"},
	"one that is written down":          {[]string{joinsIn}, []string{`POST /member/withdraw {"email":"me@corp.example"}`}, never, "because of POST /member/withdraw"},
	"whoever that is":                   {[]string{joins}, []string{adminIn, "GET /users/me -> who=data.user.id", "DELETE /users/{{.who}}"}, never, "GET /users/me: the visitor's e-mail address or login isn't next to"},
}

// TestNobodyElseIsDeleted: a teardown deletes the account of the visitor and no other, however
// the server finds out who asks.
func TestNobodyElseIsDeleted(t *testing.T) {
	for name, c := range teardowns {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var s *site
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.ServeHTTP(w, r) }))
			defer srv.Close()
			adapter := NewRESTAdapter(5 * time.Second)
			for i := range 3 * 4 * 2 * 2 {
				first, tells := strings.Fields(always)[i%3], []string{"who", "id", "ok", "nothing"}[i/3%4]
				keeps, obeys := i/12%2 == 1, i/24 == 1
				s = newSite(first, tells, keeps, obeys)
				where := fmt.Sprintf("%s first, GET /me tells %s, keeps %v, obeys %v", first, tells, keeps, obeys)
				err := tornDown(t, srv.URL, adapter, c.up, c.down)
				for _, id := range []string{theAdmin, theOther, "3"} {
					if s.people[id] == "" {
						t.Errorf("%s: the account %s is gone, which was there before: %v", where, id, s.asked)
					}
				}
				shown := tells == "who" || tells == "id" && strings.HasSuffix(c.gone, "id")
				want := strings.Contains(c.gone, "unasked") || shown && slices.Contains(strings.Fields(c.gone), first) || c.gone == "obeys" && obeys
				if gone := len(s.people) == 3; gone != want || gone == (err != nil) || errors.Is(err, errNotIn) {
					t.Errorf("%s: gone %v, want %v: %v, %v", where, gone, want, err, s.asked)
				}
				if err == nil {
					continue
				}
				said := domain.InWords(err)
				if tells != "who" && (strings.Contains(said["en"], " answered 404") || strings.Contains(said["en"], ": the answer has no")) {
					continue // it is a step of the flow that has gone wrong
				}
				if !strings.Contains(said["en"], c.says) || said["ko"] == said["en"] {
					t.Errorf("%s: %v", where, err)
				}
			}
		})
	}
}

// TestAnyMix: the same with parts of all these put together at random, because nobody thinks of
// everything.
func TestAnyMix(t *testing.T) {
	names := slices.Sorted(maps.Keys(teardowns))
	var ups, downs []string
	for _, name := range names {
		c := teardowns[name]
		ups = append(ups, c.up...)
		downs = append(downs, c.down[:len(c.down)-1]...)
	}
	downs = slices.DeleteFunc(downs, func(step string) bool {
		_, is := stepsOf([]string{step})
		return saysDelete(is["s0"]) || is["s0"].Path == "/me/bye" // which is taken for a page if something is done after it
	})
	var gone atomic.Int32
	t.Run("all", func(t *testing.T) {
		for worker := range uint64(8) {
			t.Run(strconv.FormatUint(worker, 10), func(t *testing.T) {
				t.Parallel()
				r := rand.New(rand.NewPCG(worker, 7))
				var s *site
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.ServeHTTP(w, r) }))
				defer srv.Close()
				adapter := NewRESTAdapter(5 * time.Second)
				with := func(steps []string, more int, parts []string) []string {
					steps = slices.Clone(steps)
					for range more {
						steps = slices.Insert(steps, r.IntN(len(steps)), parts[r.IntN(len(parts))])
					}
					return steps
				}
				for range 400 {
					up := with(teardowns[names[r.IntN(len(names))]].up, r.IntN(2), ups)
					down := with(teardowns[names[r.IntN(len(names))]].down, r.IntN(3), downs)
					s = newSite([]string{"token", "cookie", "key"}[r.IntN(3)], []string{"who", "id", "ok", "nothing"}[r.IntN(4)], r.IntN(2) == 0, r.IntN(2) == 0)
					err := tornDown(t, srv.URL, adapter, up, down)
					if s.people[theAdmin] == "" || s.people[theOther] == "" || s.people["3"] == "" {
						t.Errorf("%s first, GET /me tells %s, keeps %v, obeys %v: %v after %s\nand then %s", s.first, s.tells, s.keeps, s.obeys, s.asked, strings.Join(up, "\n"), strings.Join(down, "\n"))
					}
					if err == nil && len(s.asked) > 0 {
						gone.Add(1)
					}
				}
			})
		}
	})
	if n := gone.Load(); n < 300 {
		t.Errorf("only %d accounts were deleted, so this has not tried much", n)
	}
}

// TestOnceTheAccountIsGone: what else there is to do must not hit anybody either.
func TestOnceTheAccountIsGone(t *testing.T) {
	const out = "POST /auth/logout"
	for last, fine := range map[string]bool{
		"GET /admin/home":            true,
		out:                          true,
		"POST /me/close":             false,
		"GET /me/leave":              false,
		"DELETE /users/{{.subject}}": true, // to be sure
		`POST /member/withdraw {"password":"pw"}`: false,
		"DELETE /me": false,
		`POST /users/delete {"id":"1"} | X-Why: test`: false,
	} {
		s := newSite("cookie", "who", false, false)
		srv := httptest.NewServer(s)
		err := tornDown(t, srv.URL, NewRESTAdapter(5*time.Second), []string{joins}, []string{adminIn, "DELETE /admin/users/{{.subject}}", last})
		srv.Close()
		var no Refusal
		if errors.As(err, &no) && no.Status == http.StatusNotFound {
			err = nil // it isn't there any more
		}
		if len(s.people) != 3 || s.people[theAdmin] == "" || (err == nil) != fine || last == out && !slices.Contains(s.heard, out) {
			t.Errorf("%s: %v, %v are there after %v", last, err, s.people, s.heard)
		}
	}
}

// TestLoggedOutOnceTheAccountIsGone: the body has said whose it is, and a logout may fail after that.
func TestLoggedOutOnceTheAccountIsGone(t *testing.T) {
	for first, fine := range map[string]bool{`POST /account/terminate {"email":"{{.visitor}}@example.com"}`: true, `POST /account/terminate {"reason":"R01"}`: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/admin/home" {
				w.WriteHeader(http.StatusUnauthorized)
			}
		}))
		graph, steps := stepsOf([]string{first, "GET /admin/home"})
		user := VirtualUser{Cred: domain.Credential{Secret: "t-7"}, Vars: map[string]string{VisitorVar: "run-1-7-signup"}}
		err := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil).Teardown(context.Background(), graph, steps, "s0", 2, user, 1)
		srv.Close()
		if (err == nil) != fine {
			t.Errorf("%s: %v", first, err)
		}
	}
}

// TestStoppedOnceTheAccountIsGone: then there is nothing left to do that anybody has to hear of.
func TestStoppedOnceTheAccountIsGone(t *testing.T) {
	for last, fine := range map[string]bool{"POST /auth/logout": true, "GET /admin/home": true, `POST /terms/7/agree {"marketing":false}`: false} {
		ctx, stop := context.WithCancel(context.Background())
		var heard []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if heard = append(heard, r.Method); r.Method == http.MethodDelete {
				stop()
			}
		}))
		graph, steps := stepsOf([]string{"DELETE /users/{{.subject}}", last})
		adapter := answersFirst{NewRESTAdapter(5 * time.Second)}
		err := NewRunner(adapter, srv.URL, nil).Teardown(ctx, graph, steps, "s0", 2, VirtualUser{Cred: domain.Credential{Subject: "7"}}, 1)
		srv.Close()
		if (err == nil) != fine || !fine && !errors.Is(err, context.Canceled) || !slices.Equal(heard, []string{http.MethodDelete}) {
			t.Errorf("%s: %v after %v", last, err, heard)
		}
	}
}

// answersFirst is an adapter whose requests are seen through, whatever happens meanwhile.
type answersFirst struct{ Adapter }

func (a answersFirst) Send(ctx context.Context, req RenderedRequest) (Response, error) {
	return a.Adapter.Send(context.WithoutCancel(ctx), req)
}

// TestAnotherCookie: a request says nothing about a login, but the server answers it with a new
// session, and that is somebody else's.
func TestAnotherCookie(t *testing.T) {
	s := newSite("cookie", "ok", false, false)
	srv := httptest.NewServer(s)
	defer srv.Close()
	err := tornDown(t, srv.URL, NewRESTAdapter(5*time.Second), []string{joinsIn}, []string{`POST /start {"with":"abc"}`, byeThere})
	if err == nil || !strings.Contains(err.Error(), "because of POST /start") || len(s.people) != 4 {
		t.Errorf("%v, %v are there after %v", err, s.people, s.heard)
	}
}

// TestDeletingTwice: their token is worth nothing once the account is gone, and then the server goes
// by the cookie, which is that of the admin.
func TestDeletingTwice(t *testing.T) {
	for _, down := range [][]string{
		{bye, bye},
		{"GET /me" + withIt, bye, bye},
		{"GET /me" + withIt, "POST /me/leave" + withIt, "POST /me/leave" + withIt},
		{"GET /me" + withIt, "GET /me/bye" + withIt, "GET /me/bye" + withIt},
	} {
		s := newSite("token", "who", false, false)
		srv := httptest.NewServer(s)
		err := tornDown(t, srv.URL, NewRESTAdapter(5*time.Second), []string{adminIn, made + " token"}, down)
		srv.Close()
		if err == nil || len(s.people) != 3 || s.people[theAdmin] == "" {
			t.Errorf("%v: %v, %v are there after %v", down, err, s.people, s.heard)
		}
	}
}

// TestTheQuestion: the server is asked who the visitor is just as they would look at the page, and
// nothing but a clear yes lets the deleting request go out.
func TestTheQuestion(t *testing.T) {
	for name, c := range map[string]struct {
		answers func(w http.ResponseWriter, who string)
		says    string
	}{
		"it is down":  {func(w http.ResponseWriter, _ string) { w.WriteHeader(http.StatusServiceUnavailable) }, "GET /me answered 503"},
		"it is busy":  {func(w http.ResponseWriter, _ string) { w.WriteHeader(http.StatusTooManyRequests) }, "GET /me answered 429"},
		"it hangs up": {func(http.ResponseWriter, string) { panic(http.ErrAbortHandler) }, "GET /me: "},
		"it wants a login": {func(w http.ResponseWriter, _ string) {
			w.Header().Set("Location", "/login?next=/me")
			w.WriteHeader(http.StatusFound)
		}, "tmula asked with GET /me, but couldn't find"},
		"it only talks of them": {func(w http.ResponseWriter, who string) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprintf(w, `{"user":%q}`, who)
		}, "tmula asked with GET /me, but couldn't find"},
	} {
		s := newSite("token", "who", false, false)
		var asked *http.Request
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/me" {
				asked = r
				c.answers(w, s.people["103"])
				return
			}
			s.ServeHTTP(w, r)
		}))
		err := tornDown(t, srv.URL, NewRESTAdapter(5*time.Second), []string{adminIn, made, logsIn},
			[]string{`DELETE /me {"reason":"R01"}` + withIt + " | Content-Type: application/json | X-HTTP-Method-Override: DELETE | Cache-Control: max-age=60"})
		srv.Close()
		if err == nil || !strings.HasPrefix(err.Error(), c.says) && !strings.Contains(err.Error(), c.says) || len(s.people) != 4 {
			t.Errorf("%s: %v, %v are there", name, err, s.people)
		}
		if h := asked.Header; h.Get("Authorization") != "Bearer t-103" || h.Get("Content-Type") != "" || h.Get("X-Http-Method-Override") != "" || h.Get("Cache-Control") != "no-cache" || asked.ContentLength != 0 {
			t.Errorf("%s: it was asked with %v", name, h)
		}
	}
}

// TestWhereItAsks: a look at an address tells who is meant there, unless it may do something by itself,
// or anybody may turn up.
func TestWhereItAsks(t *testing.T) {
	for step, asks := range map[string]bool{
		"DELETE /me": true, `PATCH /api/v1/users/me {"status":"withdrawn"}`: true, "DELETE /auth/account?reason=R01": true,
		"DELETE /users/latest": false, "POST /me/leave": false, "DELETE /me?act=leave": false,
		"GET /me?act=x7": false, "POST /me?act=x7": false, // the question would do it
	} {
		var heard []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			heard = append(heard, r.Method)
			_, _ = fmt.Fprint(w, `{"user":{"email":"kim-7@example.com"}}`)
		}))
		graph, steps := stepsOf([]string{step + " | X-Api-Key: k-1"})
		user := VirtualUser{Vars: map[string]string{VisitorVar: "kim-7"}}
		err := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil).Teardown(context.Background(), graph, steps, "s0", 1, user, 1)
		srv.Close()
		method, _, _ := strings.Cut(step, " ")
		want := []string{http.MethodGet, method}
		if !asks {
			want = nil
		}
		if (err == nil) != asks || !slices.Equal(heard, want) {
			t.Errorf("%s: %v after %v", step, err, heard)
		}
	}
}

// TestTheLoginInTheAddress: it goes along with every request that has none of its own.
func TestTheLoginInTheAddress(t *testing.T) {
	for _, tells := range []string{"who", "ok"} {
		for up, says := range map[string]string{
			kakao: "because of POST /auth/kakao/login (Authorization)",
			strings.Replace(joinsIn, " -> ", " | authorization: Bearer {{.visitor}} -> ", 1): "because of Authorization",
		} {
			s := newSite("key", tells, false, false)
			srv := httptest.NewServer(s)
			err := tornDown(t, strings.Replace(srv.URL, "http://", "http://admin:pw@", 1), NewRESTAdapter(5*time.Second), []string{up}, []string{byeThere})
			srv.Close()
			if err == nil || !strings.Contains(err.Error(), says) || strings.Contains(err.Error(), "admin") || len(s.people) != 4 {
				t.Errorf("%s, GET /me tells %s: %v, %v", up, tells, err, s.asked)
			}
		}
	}
}

// TestWhoIsShown: an answer is about the visitor if a field that says who somebody is has their name,
// or an id that is long enough. An admin may see the visitor in other places.
func TestWhoIsShown(t *testing.T) {
	for _, c := range []struct {
		subject, answer string
		want            bool
	}{
		{"7", `{"email":"run-1-1-signup@example.com"}`, true},
		{"7", `{"loginId":"RUN-1-1-SIGNUP"}`, true}, // some servers know capitals only
		{"7", `{"data":{"user":{"fullName":"run-1-1-signup"}}}`, true},
		{"7", `{"result":{"account":{"handle":"run-1-1-signup"}}}`, true},
		{"184467", `{"id":184467}`, true},
		{"184467", `{"id":18446744}`, false},
		{"7", `{"id":7}`, false}, // so may an admin be called
		{"", `{"id":""}`, false},
		{"7", `{"lastUser":"run-1-1-signup"}`, false},
		{"7", `{"newest":{"email":"run-1-1-signup@example.com"}}`, false},
		{"7", `{"user":{"id":1,"members":[{"email":"run-1-1-signup@example.com"}]}}`, false},
		{"7", `{"message":"run-1-1-signup has just joined"}`, false},
		{"7", `{"email":"kim@corp.example"}`, false},
		{"7", `["run-1-1-signup"]`, false},
		{"7", `<b>run-1-1-signup</b>`, false},
	} {
		by := sender{visitor: "run-1-1-signup", subject: c.subject}
		if got := by.whoIs(jsonOf([]byte(c.answer))) == newcomer; got != c.want {
			t.Errorf("%s, called %s: %v", c.answer, c.subject, got)
		}
		by.visitor = ""
		if by.whoIs(jsonOf([]byte(c.answer))) == newcomer && c.subject != "184467" {
			t.Errorf("%s is about nobody", c.answer)
		}
	}
}

// TestSomebodyElseIsShown: it is somebody else if a field has another name in it than the visitor has
// signed up with there. All other fields may differ for many reasons.
func TestSomebodyElseIsShown(t *testing.T) {
	for answer, want := range map[string]called{
		`{"email":"kim@corp.example"}`:                                            somebody,
		`{"data":{"user":{"id":7,"loginId":"kim"}}}`:                              somebody,
		`{"email":"kim@corp.example","id":"RUN-k3x9q0ab-1-signup"}`:               newcomer, // that proves more
		`{"email":"run-k3x9q0ab-1-signup@example.com"}`:                           newcomer,
		`{"email":"runk3x9q0ab1@example.com"}`:                                    nobody, // it doesn't take hyphens
		`{"email":"k**@corp.example"}`:                                            nobody,
		`{"email":""}`:                                                            nobody,
		`{"email":null}`:                                                          nobody,
		`{"mail":"kim@corp.example"}`:                                             somebody,
		`{"data":{"attributes":{"email":"kim@corp.example"}}}`:                    somebody,
		`{"current_user":{"email":"KIM@corp.example"}}`:                           somebody,
		`{"props":{"auth":{"user":{"userEmail":"kim@corp.example"}}}}`:            somebody,
		`{"memberDto":{"email":"kim@corp.example"},"by":"run-k3x9q0ab-1-signup"}`: nobody,
		`{"supportEmail":"kim@corp.example"}`:                                     nobody,
		`{"dto":{"bio":"write to kim@corp.example"}}`:                             nobody,
		`{"memberDto":{"email":"kim○○@corp.example"}}`:                            nobody,
		`{"nickname":"kim"}`:                                                      nobody,
		`{"id":1}`:                                                                nobody,
		`{"manager":{"email":"kim@corp.example"}}`:                                nobody,
		`{"members":[{"email":"kim@corp.example"}]}`:                              nobody,
		`[{"email":"kim@corp.example"}]`:                                          nobody,
		`<b>kim@corp.example</b>`:                                                 nobody,
	} {
		by := sender{visitor: "run-k3x9q0ab-1-signup", fields: []string{"email", "loginId"}}
		if got := by.whoAsks(jsonOf([]byte(answer))); got != want {
			t.Errorf("%s: %v, want %v", answer, got, want)
		}
	}
	if got := (&sender{visitor: "run-k3x9q0ab-1-signup", fields: []string{"loginId"}}).whoAsks(jsonOf([]byte(`{"dto":{"email":"kim@corp.example"}}`))); got != nobody {
		t.Errorf("they have signed up without an address, and it is %v", got)
	}
	_, steps := stepsOf([]string{
		`POST /signup?email={{.visitor}} {"user":{"email":"{{.visitor}}@example.com","login":"{{.visitor}}","nickname":"{{.visitor}}","name":"{{.visitor}}","bossEmail":"boss@corp.example","deviceId":"{{.visitor}}","password":"{{.visitor}}","team":"blue"}}`,
	})
	fields := signedUpAs(steps)
	if slices.Sort(fields); !slices.Equal(slices.Compact(fields), []string{"email", "login"}) {
		t.Errorf("signed up as %v", fields)
	}
}

// TestTheFirstOneAsks: nothing in the file says that the server takes the visitors for somebody else,
// so nobody thinks of it before the first of them asks. If that goes well, the others needn't.
func TestTheFirstOneAsks(t *testing.T) {
	for shows, want := range map[string]struct {
		heard string // of three visitors, one after the other
		says  string
	}{
		`{"email":"{{.visitor}}@example.com"}`: {"GET DELETE DELETE DELETE", ""},
		`{"id":1}`:                             {"GET DELETE DELETE DELETE", ""},
		`{"email":"kim@corp.example"}`: {"GET GET GET", "DELETE /me: the answer to GET /me shows somebody else, and it is their account that would be gone. " +
			"Write {{.subject}} into the address, as in DELETE /users/{{.subject}}, or check that the sign-up gets a token or a cookie of the visitor's own"},
	} {
		var heard []string
		visitor := ""
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			heard = append(heard, r.Method)
			_, _ = fmt.Fprint(w, strings.ReplaceAll(shows, "{{.visitor}}", visitor))
		}))
		r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil)
		graph, steps := stepsOf([]string{bye})
		for i := range 3 {
			visitor = fmt.Sprintf("run-1-%d-signup", i)
			user := VirtualUser{Cred: domain.Credential{Secret: "t-1", Names: []string{"email"}}, Vars: map[string]string{VisitorVar: visitor}}
			err := r.Teardown(context.Background(), graph, steps, "s0", 1, user, 1)
			if said := domain.InWords(err); said["en"] != want.says || want.says != "" && !strings.HasPrefix(said["ko"], "DELETE /me: GET /me 답에 방문자가 아닌 다른 사람이 나왔어요. 이대로면 그 사람의 계정이 지워져요. ") {
				t.Errorf("%s: %q", shows, said)
			}
		}
		srv.Close()
		if got := strings.Join(heard, " "); got != want.heard {
			t.Errorf("%s: %s, want %s", shows, got, want.heard)
		}
	}
}

// TestOneStrangerIsEnough: once the server has shown somebody else, every other visitor asks as well.
func TestOneStrangerIsEnough(t *testing.T) {
	var heard []string
	who := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		heard = append(heard, r.Method)
		_, _ = fmt.Fprintf(w, `{"email":%q}`, who)
	}))
	defer srv.Close()
	r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil)
	graph, steps := stepsOf([]string{bye})
	for _, who = range []string{"kim@corp.example", "run-1-7-signup@example.com", "run-1-7-signup@example.com"} {
		user := VirtualUser{Cred: domain.Credential{Secret: "t-1", Names: []string{"email"}}, Vars: map[string]string{VisitorVar: "run-1-7-signup"}}
		if err := r.Teardown(context.Background(), graph, steps, "s0", 1, user, 1); (err == nil) == strings.HasPrefix(who, "kim") {
			t.Errorf("%s: %v", who, err)
		}
	}
	if got := strings.Join(heard, " "); got != "GET GET DELETE GET DELETE" {
		t.Error(got)
	}
}

// TestEverySessionAsks: whoever has logged in on the journey may have the session of a visitor, and that
// of the visitor before says nothing about it.
func TestEverySessionAsks(t *testing.T) {
	var heard []string
	who := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		heard = append(heard, r.Method)
		_, _ = fmt.Fprintf(w, `{"email":%q}`, who)
	}))
	defer srv.Close()
	r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil)
	graph, steps := stepsOf([]string{byeThere})
	at, _ := url.Parse(srv.URL)
	cookies := []domain.SetCookies{{From: at, Set: []*http.Cookie{{Name: "sid", Value: "s-1"}}}}
	for _, who = range []string{"run-1-7-signup@example.com", "kim@corp.example", "run-1-7-signup@example.com"} {
		user := VirtualUser{Cred: domain.Credential{Cookies: cookies, Names: []string{"email"}}, Vars: map[string]string{VisitorVar: "run-1-7-signup"}}
		if err := r.Teardown(context.Background(), graph, steps, "s0", 1, user, 1); (err == nil) == strings.HasPrefix(who, "kim") {
			t.Errorf("%s: %v", who, err)
		}
	}
	if got := strings.Join(heard, " "); got != "GET DELETE GET GET DELETE" {
		t.Error(got)
	}
}

// TestWhoCameInMeanwhile: a teardown that has failed says who may have logged in by then, so that the
// next try doesn't take their session for the visitor's.
func TestWhoCameInMeanwhile(t *testing.T) {
	const purge = "DELETE /admin/users/{{.subject}}"
	for name, c := range map[string]struct {
		down   []string
		at     string // the address that goes wrong
		status int    // or 0 if no answer comes
		want   string
	}{
		"after an admin":           {[]string{adminIn, purge}, "/admin/users/7", 503, "POST /admin/login"},
		"nobody has":               {[]string{purge}, "/admin/users/7", 503, ""},
		"the admin may be in":      {[]string{adminIn, purge}, "/admin/login", 503, "POST /admin/login"},
		"and without an answer":    {[]string{adminIn, purge}, "/admin/login", 0, "POST /admin/login"},
		"the admin isn't in":       {[]string{adminIn, purge}, "/admin/login", 401, ""},
		"a session of an admin":    {[]string{"GET /admin/me/session", purge}, "/admin/me/session", 503, "GET /admin/me/session"},
		"the visitor may be in":    {[]string{logsIn, purge}, "/login", 503, ""},
		"a key goes with one step": {[]string{withKey}, "/admin/users/7", 503, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path != c.at:
				_, _ = fmt.Fprint(w, `{"token":"t-7"}`)
			case c.status == 0:
				panic(http.ErrAbortHandler)
			default:
				w.WriteHeader(c.status)
			}
		}))
		graph, steps := stepsOf(c.down)
		user := VirtualUser{Cred: domain.Credential{Subject: "7"}, Vars: map[string]string{"subject": "7", VisitorVar: "run-1-7-signup"}}
		err := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil).Teardown(context.Background(), graph, steps, "s0", 2, user, 1)
		srv.Close()
		var in letIn
		if is := errors.As(err, &in); err == nil || is != (c.want != "") || is && in.LetIn() != c.want {
			t.Errorf("%s: %q let in, %v", name, in.others, err)
		}
		var no Refusal
		if c.status > 0 && (!errors.As(err, &no) || no.Status != c.status) {
			t.Errorf("%s: %v is no refusal any more", name, err)
		}
	}
}

// TestGoneAlready: on some sites an admin deletes for good whoever has left, and on others nobody is
// there any more by then.
func TestGoneAlready(t *testing.T) {
	const purge = "DELETE /admin/users/{{.subject}} | X-Api-Key: k-1"
	for name, c := range map[string]struct {
		down   []string
		status int
		fine   bool
	}{
		"gone":                       {[]string{bye, purge}, 404, true},
		"gone for good":              {[]string{bye, purge}, 410, true},
		"the admin may not":          {[]string{bye, purge}, 403, false},
		"nobody has deleted it":      {[]string{"GET /me" + withIt, purge}, 404, false},
		"only this one deletes":      {[]string{purge}, 404, false},
		"something else isn't there": {[]string{bye, `POST /admin/mails {"all":true} | X-Api-Key: k-1`}, 404, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/admin/") {
				w.WriteHeader(c.status)
			}
			_, _ = fmt.Fprint(w, `{"email":"run-1-7-signup@example.com"}`)
		}))
		graph, steps := stepsOf(c.down)
		user := VirtualUser{Cred: domain.Credential{Subject: "7", Secret: "t-7"}, Vars: map[string]string{"subject": "7", VisitorVar: "run-1-7-signup"}}
		err := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil).Teardown(context.Background(), graph, steps, "s0", 2, user, 1)
		srv.Close()
		if (err == nil) != c.fine {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestLetsSomebodyIn: the steps of a journey after which a session may be somebody else's.
func TestLetsSomebodyIn(t *testing.T) {
	for line, want := range map[string]bool{
		`POST /login/id {"username":"kim"}`:                                true,
		`POST /login {"email":"kim@corp.example","password":"pw"}`:         true,
		`POST /v1/enter {"email":"kim@corp.example","password":"pw"}`:      true,
		`POST /auth/sms/verify {"phone":"01012345678","code":"000000"}`:    true,
		`POST /login/id {"username":"{{.visitor}}"}`:                       false,
		`POST /login {"email":"{{.visitor}}@example.com","password":"pw"}`: false,
		"POST /login | Authorization: Bearer {{.token}}":                   true, // the cookie goes along anyway
		`POST /login {"refreshToken":"{{.token}}"}`:                        false,
		"GET /me | X-Api-Key: k-1":                                         false,
		"GET /items":                                                       false,
		`POST /orders {"phone":"01012345678","itemId":7}`:                  false,
		`POST /coupons/check {"code":"SPRING"}`:                            false,
	} {
		_, steps := stepsOf([]string{line})
		step := steps["s0"]
		if got := LetsSomebodyIn(step); got != want {
			t.Errorf("%s: %v", line, got)
		}
		if step.SomebodyElse = true; LetsSomebodyIn(step) {
			t.Errorf("%s: it has a session of its own", line)
		}
	}
}

// TestSaysDelete: a form can only send GET and POST, so a field says what to do.
func TestSaysDelete(t *testing.T) {
	for line, want := range map[string]bool{
		"POST /profile _method=delete&password=pw": true,
		"POST /member.php mode=leave&password=pw":  true,
		`POST /member {"action":"withdraw"}`:       true,
		"GET /member.php?act=leave":                true,
		"POST /profile _method=put&password=pw":    false,
		`POST /posts {"title":"leave"}`:            false,
		`POST /me/profile {"nickname":"delete"}`:   false,
	} {
		_, steps := stepsOf([]string{line})
		if got := saysDelete(steps["s0"]); got != want {
			t.Errorf("%s: %v", line, got)
		}
	}
}

// TestTheIDInTheBody: an admin deletes whomever the body names, whatever they call the field.
func TestTheIDInTheBody(t *testing.T) {
	by := NewRunner(nil, "http://localhost", nil).newSender("run-1-7-signup", "token", nil)
	by.own["subject"] = true
	for field, want := range map[string]bool{"id": true, "ids": true, "userIds": true, "user_ids": true, "memberIds": true, "customerIds": true, "userNos": true, "userSeqs": true, "users": true, "reason": false, "teamName": false} {
		_, steps := stepsOf([]string{`POST /admin/users/bulk-delete {"` + field + `":["{{.subject}}"]}`})
		if sure, _ := by.names(steps["s0"]); sure != want {
			t.Errorf("%s: %v", field, sure)
		}
	}
}

// TestTheNameInTheQuery: that picks one of all, unless it is an address of whoever asks.
func TestTheNameInTheQuery(t *testing.T) {
	by := NewRunner(nil, "http://localhost", nil).newSender("run-1-7-signup", "token", nil)
	by.own["subject"] = true
	for line, want := range map[string]bool{
		"DELETE /users?id=eq.{{.subject}}":                 true,
		"DELETE /users?user={{.subject}}":                  true,
		"DELETE /users?id=7&email={{.visitor}}@a.example":  false, // it is about 7
		"DELETE /users?user_id=eq.{{.subject}}":            true,  // PostgREST
		"POST /users/remove?email={{.visitor}}@a.example":  false,
		"DELETE /users?email={{.visitor}}@example.com":     true,
		"DELETE /account?email={{.visitor}}@a.example":     false,
		"DELETE /me?id={{.subject}}":                       false,
		"DELETE /users?reason={{.visitor}}x":               false,
		"POST /users/leave?id={{.subject}}":                false,
		`DELETE /users {"email":"{{.visitor}}@a.example"}`: false,
	} {
		_, steps := stepsOf([]string{line})
		if sure, _ := by.names(steps["s0"]); sure != want {
			t.Errorf("%s: %v", line, sure)
		}
	}
}

// TestAPageThatShowsSomebodyElse: a step that can't be asked about goes by the look in front of it.
func TestAPageThatShowsSomebodyElse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/me/leave" {
			t.Error("the account of somebody else is gone")
		}
		_, _ = fmt.Fprint(w, `{"email":"kim@corp.example"}`)
	}))
	defer srv.Close()
	for first, says := range map[string]string{"GET /me" + withIt: "check that the sign-up gets", adminPw: "That may be because of POST /admin/login. Write"} {
		graph, steps := stepsOf(slices.Compact([]string{first, "GET /me" + withIt, "POST /me/leave" + withIt}))
		user := VirtualUser{Cred: domain.Credential{Secret: "t-1", Names: []string{"email"}}, Vars: map[string]string{VisitorVar: "run-1-7-signup"}}
		err := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil).Teardown(context.Background(), graph, steps, "s0", 3, user, 1)
		if err == nil || !strings.HasPrefix(err.Error(), "POST /me/leave: the answer to GET /me shows somebody else") || !strings.Contains(err.Error(), says) {
			t.Errorf("after %s: %v", first, err)
		}
	}
}

// TestWhoAsks: these addresses show whoever asks, and those may show anybody.
func TestWhoAsks(t *testing.T) {
	for path, want := range map[string]bool{
		"/me": true, "/api/v1/users/me": true, "/user/me/info": true, "/account": true, "/auth/session": true, "/oauth/userinfo": true, "/member/profile.do": true, "/mypage": true,
		"/": false, "/status": false, "/api/v1/info": false, "/users": false, "/users/latest": false, "/admin/users/latest": false, "/users/{{.subject}}": false,
		"/me/orders": false, "/me/friends/first": false,
	} {
		if got := ofWhoAsks(path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}

// TestOfThem: what stands next to the name in an answer is the visitor's, and what belongs to a
// friend of theirs isn't.
func TestOfThem(t *testing.T) {
	for path, want := range map[string]bool{
		"id": true, "$.id": true, "data.id": true, "data.user.id": true, "result.memberInfo.memberNo": true, "tokens.refresh": true,
		"data.user.manager.id": false, "invitedBy.id": false, "friends.0.id": false, "0.id": false, "lastUser.id": false,
	} {
		if got := ofThem(path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}

// TestVisitorNames: many a search finds all that have the text somewhere, and one for visitor 1
// must not find 10 to 19.
func TestVisitorNames(t *testing.T) {
	r := NewRunner(NewRESTAdapter(time.Second), "http://localhost", nil, WithCorrelationIDs("run-mf3k2a9x", ""))
	for _, kind := range []string{"user-", "signup-", "u"} {
		var names []string
		for _, number := range []string{"1", "2", "11", "12", "21", "111", "211"} {
			name := r.visitorName(kind + number)
			if !strings.HasPrefix(name, "run-mf3k2a9x-") {
				t.Errorf("%s%s: %s", kind, number, name) // the guide tells people to look for it
			}
			for _, other := range names {
				if strings.Contains(name, other) || strings.Contains(other, name) {
					t.Errorf("a search for %s and one for %s find the same", name, other)
				}
			}
			names = append(names, name)
		}
	}
}

// TestSiteItself: without anybody who takes care, the accounts of others are gone. A test that
// can't fail proves nothing.
func TestSiteItself(t *testing.T) {
	for _, first := range []string{"token", "cookie"} {
		s := newSite(first, "who", false, false)
		srv := httptest.NewServer(s)
		jar := newLoginCookies(nil)
		client := &http.Client{Jar: jar}
		resp, err := client.PostForm(srv.URL+"/admin/login", url.Values{"password": {"pw"}})
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/me", nil)
		if resp, err = client.Do(req); err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		srv.Close()
		if s.people[theAdmin] != "" {
			t.Errorf("%s first: %v", first, s.people)
		}
	}
}
