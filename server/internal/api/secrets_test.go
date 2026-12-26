package api

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

// TestWhatIsKeptOfARequest: people paste what their browser sent, and the console promises
// that nothing of it that may be a secret is written down.
func TestWhatIsKeptOfARequest(t *testing.T) {
	const pw, jwt = "J1pw!x9Qz", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJraW0ifQ.c2lnbmF0dXJlMTIzNDU2"
	header := func(name, value string) domain.APITemplate {
		return domain.APITemplate{Method: "GET", Path: "/a", Headers: map[string]string{name: value}}
	}
	get := func(path string) domain.APITemplate { return domain.APITemplate{Method: "GET", Path: path} }
	post := func(body string) domain.APITemplate {
		return domain.APITemplate{Method: "POST", Path: "/a", PayloadTemplate: body}
	}
	for _, c := range []struct {
		name     string
		in, out  domain.APITemplate
		withheld string
	}{
		{"a login", header("Authorization", "Bearer "+pw), header("", ""), "Authorization"},
		{"a token under a name of its own", header("X-Identity", jwt), header("", ""), "X-Identity"},
		{"a login that is filled in", header("Authorization", "Bearer {{.token}}"), header("Authorization", "Bearer {{.token}}"), ""},
		{"any other header", header("Accept-Language", "ko"), header("Accept-Language", "ko"), ""},

		{"JSON", post(`{"user": "kim", "password": "` + pw + `"}`), post(`{"user": "kim", "password": "***"}`), "password"},
		{"GraphQL", post(`{"query":"mutation { login(password: \"` + pw + `\") { token } }"}`), post(`{"query":"***"}`), "query"},
		{"JSON in a form", post(`data={"password":"` + pw + `"}&n=1`), post(`data=***&n=1`), "data"},
		{"JSON in a form, encoded", post(`data=%7B%22password%22%3A%22J1pw%21x9Qz%22%7D`), post(`data=***`), "data"},
		{"JSON in JSON", post(`{"body":"{\"password\":\"` + pw + `\"}"}`), post(`{"body":"***"}`), "body"},
		{"a name and its value", post(`[{"name":"password","value":"` + pw + `"}]`), post(`[{"name":"password","value":"***"}]`), "value"},
		{"a token called t", post(`{"t":"` + jwt + `"}`), post(`{"t":"***"}`), "t"},
		{"something else", post(`<login password="` + pw + `"/>`), post(""), "body"},
		{"nothing secret", post(`{"sku":  "A-1"}`), post(`{"sku":  "A-1"}`), ""},

		{"a parameter", get("/open?a=1&t=" + jwt), get("/open?a=1&t=***"), "t"},
		{"after a semicolon", get("/open?a=1;password=" + pw), get("/open?a=1;password=***"), "password"},
		{"a parameter without a name", get("/verify?" + jwt), get("/verify?***"), "/verify?***"},
		{"a link that works once", get("/reset-password/Zx81kQ0pLm42vNs9?lang=ko"), get("/reset-password/***?lang=ko"), "/reset-password/***?lang=ko"},
		{"a token in the path", get("/verify/" + jwt), get("/verify/***"), "/verify/***"},
		{"a token that is filled in", get("/reset-password/{{.token}}?t={{.token}}"), get("/reset-password/{{.token}}?t={{.token}}"), ""},
	} {
		if c.in.Path == "/open?a=1&t="+jwt {
			c.in.Seen, c.out.Seen = map[string]int{c.in.Path: 2, c.in.Path + "x": 3}, map[string]int{c.out.Path: 5}
		}
		delete(c.out.Headers, "")
		got := withoutSecrets(RunSpec{Templates: map[domain.ID]domain.APITemplate{"a": c.in}})
		kept, _ := json.Marshal(got)
		if strings.Contains(string(kept), "J1pw") || strings.Contains(string(kept), "eyJ") || strings.Contains(string(kept), "Zx81") {
			t.Errorf("%s: a secret is written down: %s", c.name, kept)
		}
		left := got.Spec.Templates["a"]
		if same := reflect.DeepEqual(left.Seen, c.out.Seen) && maps.Equal(left.Headers, c.out.Headers); !same || left.Path != c.out.Path || left.PayloadTemplate != c.out.PayloadTemplate {
			t.Errorf("%s: %+v is left, want %+v", c.name, left, c.out)
		}
		if want := strings.Fields(c.withheld); !slices.Equal(got.Withheld, want) {
			t.Errorf("%s: withheld %q, want %q", c.name, got.Withheld, want)
		}
	}
}
