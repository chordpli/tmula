package api

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/runspec"
)

// guests lets everybody book once. It tells people apart by a cookie that it sets or by a
// token, and writes down who came. Whoever logs in with a cookie keeps it: the session is that
// of the new person from then on, as with express-session.
type guests struct {
	*httptest.Server
	mu       sync.Mutex
	sessions map[string]string // whose a cookie is, if it isn't that of who it is named after
	booked   map[string]int
	logins   map[string]int
	both     int // requests that show a cookie and a token
}

// by is where it looks for who somebody is: "sid", or else a header or a cookie for the token.
// key is what the token is called in the answer to a login.
func newGuests(t *testing.T, by, key string) *guests {
	t.Helper()
	g := &guests{sessions: make(map[string]string), booked: make(map[string]int), logins: make(map[string]int)}
	byCookie := by == "sid"
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(10 * time.Millisecond)
		g.mu.Lock()
		defer g.mu.Unlock()
		who, sid := strings.TrimPrefix(r.Header.Get(by), "Token "), ""
		if c, err := r.Cookie(by); err == nil {
			who = c.Value
		}
		if byCookie && who != "" {
			who, sid = cmp.Or(g.sessions[who], who), who
		}
		switch r.URL.Path {
		case "/login", "/users":
			var asked struct{ User string }
			_ = json.NewDecoder(r.Body).Decode(&asked)
			g.logins[asked.User]++
			if sid != "" {
				g.sessions[sid] = asked.User
			} else {
				http.SetCookie(w, &http.Cookie{Name: "sid", Value: asked.User, Path: "/", HttpOnly: true})
			}
			w.WriteHeader(map[bool]int{true: 201, false: 200}[r.URL.Path == "/users"])
			if !byCookie {
				_, _ = fmt.Fprintf(w, `{%q:%q}`, key, asked.User)
			} else {
				_, _ = io.WriteString(w, `{"ok":true}`)
			}
		case "/book":
			if byCookie && r.Header.Get("Authorization") != "" {
				g.both++
			}
			if g.booked[who]++; who == "" {
				w.WriteHeader(http.StatusUnauthorized)
			} else if g.booked[who] > 1 {
				w.WriteHeader(http.StatusConflict)
			}
		}
	}))
	t.Cleanup(g.Close)
	return g
}

// TestAnOldSessionNextToAToken: a server that knows people by a session as well as by a token
// may look at the session first. If one is written in the steps, and the login brings a token
// only, everybody is whoever copied it, and nobody was told.
func TestAnOldSessionNextToAToken(t *testing.T) {
	const cookies = "Cookie: lang=ko; sid=s-me; JSESSIONID=s-me"
	for name, c := range map[string]struct {
		brings string // the cookies that come with a login
		signUp bool
		header string
		want   string
	}{
		"a login with a token":     {"", false, cookies, "the same login here: Cookie (JSESSIONID), Cookie (sid). If"},
		"a login with one of them": {"sid", false, cookies, "the same login here: Cookie (JSESSIONID). If"},
		"a login with both":        {"sid JSESSIONID", false, cookies, ""},
		"a login, and another one": {"token", false, cookies, "the same login here: Cookie (JSESSIONID), Cookie (sid). If"},
		"a login, and no old one":  {"", false, "Cookie: lang=ko", ""},
		"a sign-up with a token":   {"", true, cookies, "the same login here: Cookie (JSESSIONID), Cookie (sid). If"},
		"a sign-up with both":      {"JSESSIONID sid", true, cookies, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/enter" {
					return
				}
				for _, name := range strings.Fields(c.brings) {
					http.SetCookie(w, &http.Cookie{Name: name, Value: "s-1", Path: "/"})
				}
				_, _ = io.WriteString(w, `{"token":"t-1"}`)
			}))
			defer srv.Close()
			asked := specAuth(srv.URL, 4, nil)
			asked.Templates = maps.Clone(asked.Templates)
			name, value, _ := strings.Cut(c.header, ": ")
			for id, tmpl := range asked.Templates {
				tmpl.Headers = map[string]string{name: value}
				asked.Templates[id] = tmpl
			}
			if c.signUp {
				asked.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredBootstrapSignup, KeepAccounts: true, SignupFlow: &domain.SignupFlow{
					Steps: []domain.SignupStep{{ID: "in", Method: "POST", Path: "/enter"}}}}
			} else {
				asked.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredLogin, LoginFlowID: idp("in")}
				asked.LoginFlow = &runspec.LoginFlowSpec{Graph: domain.ScenarioGraph{ID: "in", Nodes: []domain.Node{{ID: "in", APITemplateID: "in"}}}, Start: "in",
					Templates: map[domain.ID]domain.APITemplate{"in": {ID: "in", Method: "POST", Path: "/enter"}}}
			}
			rep := runInProcess(t, asked, 20*time.Second)
			if rep.Run.Status != domain.RunCompleted {
				t.Fatalf("%s: %s", rep.Run.Status, rep.Run.KillReason)
			}
			var said []string
			for _, n := range rep.Notes {
				if strings.Contains(n["en"], "the same login") {
					said = append(said, n["en"])
				}
			}
			if got := strings.Join(said, " "); c.want == "" && got != "" || !strings.Contains(got, c.want) || len(said) > 1 {
				t.Errorf("notes: %q, want %q", said, c.want)
			}
		})
	}
}

// TestEverybodyComesAsThemselves: the steps hold the login of whoever made the file, as they
// copied it from a browser, and there is a login among them. The accounts are under auth. In
// whatever way they are given there, and the server tells people apart, every visitor is
// somebody else.
func TestEverybodyComesAsThemselves(t *testing.T) {
	accounts := make([]domain.Credential, 3000)
	for i := range accounts {
		accounts[i] = domain.Credential{Subject: fmt.Sprintf("kim%d", i), Secret: fmt.Sprintf("kim%d", i)}
	}
	loginOf := func(user string) domain.APITemplate {
		return domain.APITemplate{ID: "login", Protocol: domain.ProtocolREST, Method: "POST", Path: "/login", PayloadTemplate: `{"user":"` + user + `","password":"pw-1"}`}
	}
	for name, c := range map[string]struct {
		by     string // where the server looks
		header string // in every step
		give   func(*RunSpec)
		logins bool // the journey's own is still sent
		said   string
	}{
		"tokens": {"Authorization", "Authorization: Token me", func(s *RunSpec) {
			s.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredPool, Entries: accounts}
		}, true, "not the one that is written in the steps"},
		"tokens in another header": {"X-Auth-Token", "X-Auth-Token: me", func(s *RunSpec) {
			s.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredPool, Entries: accounts}
		}, true, "written in the steps (X-Auth-Token)"},
		"logins whose token a script keeps in a cookie": {"accessToken", "Cookie: lang=ko; accessToken=me", func(s *RunSpec) {
			s.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredLogin, LoginFlowID: idp("in"), Entries: accounts}
			s.LoginFlow = &runspec.LoginFlowSpec{Graph: domain.ScenarioGraph{ID: "in", Nodes: []domain.Node{{ID: "in", APITemplateID: "login"}}}, Start: "in",
				Templates: map[domain.ID]domain.APITemplate{"login": loginOf("{{.username}}")}}
		}, false, "written in the steps (Cookie, "},
		"sessions": {"sid", "Cookie: sid={{.token}}", func(s *RunSpec) {
			s.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredPool, Entries: accounts}
		}, true, ""},
		"logins that bring a token": {"Authorization", "Authorization: Token me", func(s *RunSpec) {
			s.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredLogin, LoginFlowID: idp("in"), Entries: accounts}
			s.LoginFlow = &runspec.LoginFlowSpec{Graph: domain.ScenarioGraph{ID: "in", Nodes: []domain.Node{{ID: "in", APITemplateID: "login"}}}, Start: "in",
				Templates: map[domain.ID]domain.APITemplate{"login": loginOf("{{.username}}")}}
		}, false, "not the one that is written in the steps"},
		"logins that bring a pass": {"Authorization", "", func(s *RunSpec) {
			s.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredLogin, LoginFlowID: idp("in"), Entries: accounts}
			in := loginOf("{{.username}}")
			in.Extract = map[string]string{"t": "pass"}
			s.LoginFlow = &runspec.LoginFlowSpec{Graph: domain.ScenarioGraph{ID: "in", Nodes: []domain.Node{{ID: "in", APITemplateID: "login"}}}, Start: "in",
				Templates: map[domain.ID]domain.APITemplate{"login": in}, TokenVar: "t"}
		}, false, "not the one that is written in the steps"},
		"logins that bring a cookie": {"sid", "Cookie: lang=ko; sid=me", func(s *RunSpec) {
			s.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredLogin, LoginFlowID: idp("in"), Entries: accounts}
			s.LoginFlow = &runspec.LoginFlowSpec{Graph: domain.ScenarioGraph{ID: "in", Nodes: []domain.Node{{ID: "in", APITemplateID: "login"}}}, Start: "in",
				Templates: map[domain.ID]domain.APITemplate{"login": loginOf("{{.username}}")}}
		}, false, "not the one that is written in the steps"},
		"sign-ups that bring a cookie": {"sid", "", func(s *RunSpec) {
			s.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredBootstrapSignup, KeepAccounts: true, SignupFlow: &domain.SignupFlow{
				Steps: []domain.SignupStep{{ID: "new", Method: "POST", Path: "/users", Body: `{"user":"{{.visitor}}","password":"pw-1"}`}},
			}}
		}, false, "not the one that is written in the steps"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			key := "token"
			if strings.HasSuffix(name, "pass") {
				key = "pass" // which nobody would look for, and there is a cookie, too
			}
			g := newGuests(t, c.by, key)
			spec := (&testShop{Server: g.Server}).spec(quick())
			step := func(method, path string) domain.APITemplate {
				t := domain.APITemplate{ID: domain.ID(path), Protocol: domain.ProtocolREST, Method: method, Path: path, PayloadTemplate: map[string]string{"POST": `{"seat":7}`}[method]}
				if name, value, ok := strings.Cut(c.header, ": "); ok {
					t.Headers = map[string]string{name: value}
				}
				return t
			}
			spec.Graph = domain.ScenarioGraph{
				Nodes: []domain.Node{{ID: "home", APITemplateID: "/"}, {ID: "login", APITemplateID: "login"}, {ID: "book", APITemplateID: "/book"}},
				Edges: []domain.Edge{{From: "home", To: "login", Weight: 1}, {From: "login", To: "book", Weight: 1}},
			}
			login := step("POST", "/login")
			login.ID, login.PayloadTemplate = "login", loginOf("me").PayloadTemplate
			spec.Templates = map[domain.ID]domain.APITemplate{"/": step("GET", "/"), "login": login, "/book": step("POST", "/book")}
			c.give(&spec)
			dir := t.TempDir()
			s := openHistory(t, dir)
			run := begin(t, s, spec)
			rep := finish(t, s, run)

			g.mu.Lock()
			defer g.mu.Unlock()
			for who, n := range g.booked {
				if who == "" || who == "me" {
					t.Errorf("%d bookings as %q", n, who)
				}
			}
			// Nobody comes again before the crowd has gone.
			if crowd := rep.Verdict.StepByID("book").Crowd.Statuses; crowd[http.StatusOK] < 20 || crowd[http.StatusConflict] > 0 {
				t.Errorf("the bookings of the crowd: %v", crowd)
			}
			if g.both > 0 {
				t.Errorf("%d bookings had a token as well, which is the cookie once more", g.both)
			}
			if (g.logins["me"] > 0) != c.logins {
				t.Errorf("the login in the journey went out %d times", g.logins["me"])
			}
			signedIn := false
			for _, n := range rep.Journey.Nodes {
				signedIn = signedIn || n.ID == "login"
			}
			if signedIn != c.logins {
				t.Errorf("the journey shows a login of its own: %v", signedIn)
			}
			if later, _ := openHistory(t, dir).reportFor(run); !reflect.DeepEqual(later.Journey, rep.Journey) {
				t.Errorf("after a restart the journey is %+v, not %+v", later.Journey, rep.Journey)
			}
			var said []string
			for _, n := range rep.Notes {
				said = append(said, n["en"])
			}
			if got := strings.Join(said, " "); c.said == "" && got != "" || !strings.Contains(got, c.said) {
				t.Errorf("notes: %q, want %q", got, c.said)
			}
			if v := rep.Verdict; !nothingBroke(v) {
				t.Errorf("the outcome is %q: %s", v.Outcome, v.Text["en"].Why)
			}
		})
	}
}
