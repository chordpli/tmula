package mask

import (
	"slices"
	"testing"
)

const webToken = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJraW0ifQ.c2lnbmF0dXJlMTIzNDU2"

// TestInBody: what is secret in a request, and what may be kept of it.
func TestInBody(t *testing.T) {
	for _, c := range []struct {
		name, body string
		secrets    []string
		kept       string
	}{
		{"nothing secret", `{"qty": 1,  "note": "a=b, c: d", "ok": true}`, nil, `{"qty": 1,  "note": "a=b, c: d", "ok": true}`},
		{"a field", "{\n  \"user\": \"kim\",\n  \"password\" : \"J1pw!x\"\n}", []string{"J1pw!x"}, "{\n  \"user\": \"kim\",\n  \"password\" : \"***\"\n}"},
		{"a number", `{"cvc":123,"amount":5}`, []string{"123"}, `{"cvc":"***","amount":5}`},
		{"everything in it", `{"card":{"number":4111,"exp":"12/29","ok":true},"n":1}`, []string{"4111", "12/29"}, `{"card":"***","n":1}`},
		{"one in the other", `{"login":{"token":{"a":"x1"}}}`, []string{"x1"}, `{"login":{"token":"***"}}`},
		{"a list", `{"passwords":["J1","J2"],"tags":["a"]}`, []string{"J1", "J2"}, `{"passwords":"***","tags":["a"]}`},
		{"a name and its value", `[{"name":"password","value":"J1pw!x"},{"name":"city","value":"Seoul"}]`, []string{"J1pw!x"}, `[{"name":"password","value":"***"},{"name":"city","value":"Seoul"}]`},
		{"a token called t", `{"t":"` + webToken + `"}`, []string{webToken}, `{"t":"***"}`},
		{"JSON in JSON", `{"body":"{\"password\":\"J1pw\\\"x\",\"n\":1}"}`, []string{`J1pw"x`}, `{"body":"***"}`},
		{"GraphQL", `{"query":"mutation { login(email: \"kim@corp.example\", password: \"J1pw!x\") { token } }"}`, []string{"kim@corp.example", "J1pw!x"}, `{"query":"***"}`},
		{"GraphQL with variables", `{"query":"mutation L($password:String!, $pin: Int) { login(password:$password, pin: $pin) { token } }","variables":{"n":1}}`, nil,
			`{"query":"mutation L($password:String!, $pin: Int) { login(password:$password, pin: $pin) { token } }","variables":{"n":1}}`},
		{"an address in it", `{"next":"/cart?token=J1pw!x&page=2"}`, []string{"J1pw!x"}, `{"next":"***"}`},
		{"a reference", `{"password":"{{.token}}","auth":"Bearer {{.token}}"}`, nil, `{"password":"{{.token}}","auth":"Bearer {{.token}}"}`},
		{"half a reference", `{"password":"J1{{.visitor}}"}`, []string{"J1{{.visitor}}"}, `{"password":"***"}`},
		{"nobody's address", `{"email":"{{.visitor}}@shop.example","userPhone":"010-{{.visitor}}"}`, nil, `{"email":"{{.visitor}}@shop.example","userPhone":"010-{{.visitor}}"}`},
		{"somebody's address", `{"email":"kim@corp.example","emailToken":"J1{{.visitor}}"}`, []string{"kim@corp.example", "J1{{.visitor}}"}, `{"email":"***","emailToken":"***"}`},
		{"a form", "user=kim&password=J1pw%21x&note=", []string{"J1pw!x"}, "user=kim&password=***&note="},
		{"JSON in a form", `data=%7B%22password%22%3A%22J1pw%21x%22%7D&n=1`, []string{"J1pw!x"}, "data=***&n=1"},
		{"only a token", webToken + "=", []string{webToken}, "***="},
	} {
		found, ok := InBody(c.body)
		var secrets []string
		for _, f := range found {
			secrets = append(secrets, f.Value)
		}
		if kept := Without(c.body, found); !ok || !slices.Equal(secrets, c.secrets) || kept != c.kept {
			t.Errorf("%s: %v, %q is left of it, want %q and %q", c.name, ok, kept, c.secrets, c.kept)
			t.Logf("found %q", secrets)
		}
	}
	for _, body := range []string{"", "<login><password>J1pw!x</password></login>", "hello there", `{"n": {{.n}}}`} {
		if found, ok := InBody(body); ok || found != nil {
			t.Errorf("nobody can tell what is in %q, but there is %v", body, found)
		}
	}
}

func TestInText(t *testing.T) {
	for text, want := range map[string][]string{
		`{"password":"J1pw","n":1}`:                      {"J1pw"},
		`{"password":"J1\"pw\\","token":"T"}`:            {`J1\"pw\\`, "T"},
		`{"got":"{\"password\":\"J1\\\"pw\",\"n\":1}"}`:  {`J1\\\"pw`},
		`{'password': 'J1pw', 'n': 1}`:                   {"J1pw"},
		"bad form: password=J1pw&user=kim":               {"J1pw"},
		"bad login {User:kim Password:J1pw}":             {"J1pw"},
		`{:password=>"J1pw", :user=>"kim"}`:              {"J1pw"},
		`login(password: "J1pw")`:                        {"J1pw"},
		"password: must have 8 characters":               nil,
		"password: 8 characters or more":                 nil,
		`field 'password': rejected value`:               nil,
		`{"pin": 1234}`:                                  {"1234"},
		`{"password":"","token":"T`:                      {"T"},
		`the passwords "a" and "b" are not the same`:     nil,
		`{"password":["must be longer"],"name":["kim"]}`: nil,
		`{"password":{"value":"a","token":"T"}}`:         {"T"},
	} {
		var got []string
		for _, f := range InText(text) {
			if got = append(got, f.Value); text[f.From:f.To] != f.Value {
				t.Errorf("%s: %q is not at %d", text, f.Value, f.From)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
}

// What people write has spaces in it, a token never.
func TestSentencesAreNoTokens(t *testing.T) {
	if q := "1st 2nd 3rd 4th 5th floor of the building, please"; Secret("q", q) {
		t.Errorf("%q passes for a token", q)
	}
}
