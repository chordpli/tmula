package load

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

// refusal sends a request to a server that refuses it with the given words.
func refusal(t *testing.T, says string, req RenderedRequest) string {
	t.Helper()
	sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(says))
	}))
	defer sut.Close()
	req.URL = sut.URL + req.URL
	resp, err := NewRESTAdapter(5*time.Second).Send(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return StepResult{Resp: resp}.Answer()
}

// TestAnswersRepeatNoSecret: servers have many names for the value they didn't like, and
// "password" is often not among them.
func TestAnswersRepeatNoSecret(t *testing.T) {
	const pw = "J1pw!x9Qz"
	login := func(password string) RenderedRequest {
		body, _ := json.Marshal(map[string]any{"email": "kim@corp.example", "password": password})
		return RenderedRequest{Method: "POST", URL: "/login", Body: body}
	}
	for name, c := range map[string]struct{ says, want string }{
		"FastAPI":             {`{"detail":[{"loc":["body","password"],"msg":"too short","input":"` + pw + `"}]}`, `{"detail":[{"loc":["body","password"],"msg":"too short","input":"…"}]}`},
		"express-validator":   {`{"errors":[{"value":"` + pw + `","msg":"Invalid value","path":"password"}]}`, `{"errors":[{"value":"…","msg":"Invalid value","path":"password"}]}`},
		"Spring, a field":     {`{"errors":[{"field":"password","rejectedValue":"` + pw + `","code":"Size"}]}`, `{"errors":[{"field":"password","rejectedValue":"…","code":"Size"}]}`},
		"Spring, a message":   {`Field error on field 'password': rejected value [` + pw + `]; codes [Size]`, `Field error on field 'password': rejected value […]; codes [Size]`},
		"class-validator":     {`[{"target":{"email":"kim@corp.example","password":"` + pw + `"},"value":"` + pw + `"}]`, `[{"target":{"email":"…","password":"…"},"value":"…"}]`},
		"ASP.NET":             {`{"errors":{"password":["The value '` + pw + `' is not valid."]}}`, `{"errors":{"password":["The value '…' is not valid."]}}`},
		"a sentence":          {`password: ` + pw + ` is too weak`, `password: … is too weak`},
		"by its name":         {`{"password":"` + pw + `","n":1}`, `{"password":"…","n":1}`},
		"what is wrong":       {`Wrong password for kim@corp.example`, `Wrong password for {email}`},
		"an address, encoded": {`{"path":"/users/kim%40corp.example","status":404}`, `{"path":"/users/{email}","status":404}`},
	} {
		if got := refusal(t, c.says, login(pw)); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}

	// However it is written down.
	const odd = `가"b<c\<d/%é 1`
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	ascii := strings.Trim(strconv.QuoteToASCII(odd), `"`)
	for name, says := range map[string]string{
		"as it is":          odd,
		"JSON":              quote(odd),
		"JSON in JSON":      quote(quote(odd)),
		"JSON from Python":  strings.ReplaceAll(`"`+ascii+`"`, `\u00e9`, `\u00E9`),
		"JSON from PHP":     strings.ReplaceAll(quote(odd), "/", `\/`),
		"HTML":              "<title>" + html.EscapeString(odd) + "</title>",
		"HTML in JSON":      quote(html.EscapeString(odd)),
		"an address":        url.PathEscape(odd),
		"an address, JSON":  quote(url.PathEscape(odd)),
		"twice in a row":    odd + odd,
		"one in the other":  quote(odd) + odd,
		"after other words": strings.Repeat("x ", 50) + odd,
	} {
		got := refusal(t, "not "+says+" here", login(odd))
		if strings.HasPrefix(says, "<") {
			got = refusal(t, says, login(odd))
		}
		if !strings.Contains(got, "…") || strings.Contains(got, "b") || strings.Contains(got, "1") || strings.Contains(got, "가") {
			t.Errorf("%s: %s is left of %s", name, got, says)
		}
	}

	// Only the beginning of a long answer is looked at, and that can end within the secret.
	if got := refusal(t, "no"+strings.Repeat(" ", 16*maxAnswer-7)+pw+" and so on", login(pw)); got != "no …" {
		t.Errorf("the beginning is left: %q", got)
	}
}

// TestWhatIsSecretInARequest: a password can be anywhere in it.
func TestWhatIsSecretInARequest(t *testing.T) {
	const pw = "J1pw!x9Qz"
	jar := newCookies(nil)
	for name, req := range map[string]RenderedRequest{
		"form":          {Body: []byte("user=kim&password=J1pw%21x9Qz")},
		"query":         {URL: "/login?grant_type=password&password=J1pw%21x9Qz"},
		"header":        {Headers: map[string]string{"X-Api-Key": pw}},
		"bearer":        {Headers: map[string]string{"Authorization": "Bearer " + pw}},
		"basic":         {Headers: map[string]string{"Authorization": "Basic a2ltOkoxcHcheDlReg=="}},
		"cookie":        {Headers: map[string]string{"Cookie": "lang=ko; sid=" + pw}},
		"kept cookie":   {Jar: jar},
		"GraphQL":       {Body: []byte(`{"query":"mutation { login(password: \"` + pw + `\") { token } }"}`)},
		"text":          {Body: []byte("login\npassword=" + pw)},
		"another field": {}, // see below
	} {
		if name == "another field" {
			var err error
			req, err = Render(domain.APITemplate{Path: "/x", PayloadTemplate: `{"x":"{{.token}}"}`}, "", domain.Credential{Secret: pw}, nil)
			if err != nil {
				t.Fatal(err)
			}
		}
		sut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "I don't like "+pw+" in korean", http.StatusForbidden)
		}))
		home, _ := url.Parse(sut.URL)
		if jar.Jar != nil && name == "kept cookie" {
			jar.SetCookies(home, []*http.Cookie{{Name: "session_id", Value: pw}, {Name: "lang", Value: "korean"}})
		}
		req.Method, req.URL = "POST", sut.URL+req.URL
		resp, err := NewRESTAdapter(5*time.Second).Send(context.Background(), req)
		sut.Close()
		if got := (StepResult{Resp: resp}).Answer(); err != nil || got != "I don't like … in korean" {
			t.Errorf("%s: %v, %s", name, err, got)
		}
	}
}

// Short ones and plain words are in what every server says.
func TestWordsAreNoSecrets(t *testing.T) {
	for password, want := range map[string]string{
		"password": `{"error":"invalid password","code":"E1","id":71234}`,
		"E1":       `{"error":"invalid password","code":"E1","id":71234}`,
		"1234":     `{"error":"invalid password","code":"E1","id":71234}`,
		"inval":    `{"error":"invalid password","code":"E1","id":71234}`,
		"invalid":  `{"error":"… password","code":"E1","id":71234}`,
	} {
		body := `{"password":"` + password + `"}`
		if got := refusal(t, `{"error":"invalid password","code":"E1","id":71234}`, RenderedRequest{Method: "POST", Body: []byte(body)}); got != want {
			t.Errorf("%s: %s", password, got)
		}
	}
	if got := refusal(t, `{"error":"no","got":"1234"}`, RenderedRequest{Method: "POST", Body: []byte(`{"pin":1234}`)}); got != `{"error":"no","got":"…"}` {
		t.Errorf("a PIN that stands alone: %s", got)
	}
}

// TestErrorsHaveNoAddress: logins that send the password in the address broke off with
// Post "http://…?password=…": EOF, and that was in the terminal, the summary and the file.
func TestErrorsHaveNoAddress(t *testing.T) {
	hangsUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/round" {
			http.Redirect(w, r, r.URL.String(), http.StatusFound)
			return
		}
		c, _, _ := w.(http.Hijacker).Hijack()
		_ = c.Close()
	}))
	defer hangsUp.Close()
	for _, address := range []string{hangsUp.URL + "/token", hangsUp.URL + "/round", "http://127.0.0.1:1/token", "http://127.0.0.1:99999/token", "http://127.0.0.1/%zz"} {
		r := &Runner{adapter: NewRESTAdapter(5 * time.Second), baseURL: address}
		_, err := r.signIn(context.Background(), "login", RenderedRequest{Method: "GET", URL: address + "?password=J1pw!x9Qz"}, false)
		if err == nil || strings.Contains(err.Error(), "J1pw") {
			t.Errorf("%s: %v", address, err)
		}
		if ko := domain.InWords(err)[domain.Korean]; strings.Contains(ko, "J1pw") {
			t.Errorf("%s: %s", address, ko)
		}
	}
}
