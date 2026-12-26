package fill

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
)

// The same request, the way each program puts it on the clipboard.
var copied = map[string]string{
	"chrome": `curl 'http://localhost:3000/api/cart/items?from=list' \
  -H 'accept: application/json' \
  -H 'content-type: application/json' \
  -b 'sid=abc; theme=dark' \
  -H 'sec-ch-ua: "Chromium";v="130"' \
  --data-raw $'{"note":"It\'s 50\u0025 off\u0021","qty":2}'`,
	"chrome on windows": `curl ^"http://localhost:3000/api/cart/items?from=list^" ^
  -H ^"accept: application/json^" ^
  -H ^"content-type: application/json^" ^
  -b ^"sid=abc; theme=dark^" ^
  -H ^"sec-ch-ua: ^\^"Chromium^\^";v=^\^"130^\^"^" ^
  --data-raw ^"^{^\^"note^\^":^\^"It's 50^% off^!^\^",^\^"qty^\^":2^}^"`,
	"firefox": `curl 'http://localhost:3000/api/cart/items?from=list' \
  -X POST \
  -H 'Accept: application/json' \
  -H 'Content-Type: application/json' \
  -H 'Cookie: sid=abc; theme=dark' \
  --data-raw $'{"note":"It\'s 50% off!","qty":2}'`,
	"safari": `curl 'http://localhost:3000/api/cart/items?from=list' \
-X 'POST' \
-H 'Accept: application/json' \
-H 'Content-Type: application/json' \
-H 'Cookie: sid=abc; theme=dark' \
--data-binary '{"note":"It'\''s 50% off!","qty":2}'`,
	"postman": `curl --location --request POST 'http://localhost:3000/api/cart/items?from=list' \
--header 'Accept: application/json' \
--header 'Content-Type: application/json' \
--header 'Cookie: sid=abc; theme=dark' \
--data-raw "{\"note\":\"It's 50% off!\",\"qty\":2}"`,
	"by hand": `$ curl -sSX POST -HAccept:application/json localhost:3000/api/cart/items?from=list -b "sid=abc; theme=dark" \
    --json '{"note":"It'"'"'s 50% off!","qty":2}' | jq .`,
}

func TestEveryClipboardFormatGivesTheSameRequest(t *testing.T) {
	const body = `{"note":"It's 50% off!","qty":2}`
	for name, text := range copied {
		for _, eol := range []string{"\n", "\r\n"} {
			reqs, err := Parse(strings.ReplaceAll(text, "\n", eol))
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			if len(reqs) != 1 {
				t.Errorf("%s: %d requests, want 1: %+v", name, len(reqs), reqs)
				continue
			}
			r := reqs[0]
			if r.Method != "POST" || r.URL != "http://localhost:3000/api/cart/items?from=list" || r.Body != body {
				t.Errorf("%s: got %s %s with body %q", name, r.Method, r.URL, r.Body)
			}
			for h, want := range map[string]string{"accept": "application/json", "content-type": "application/json", "cookie": "sid=abc; theme=dark"} {
				if got := r.header(h); got != want {
					t.Errorf("%s: %s is %q, want %q", name, h, got, want)
				}
			}
		}
	}
}

func TestParseDetails(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       []string // method, address, body, joined by a space
	}{
		{"copy all", "curl 'http://a/x' ;\ncurl 'http://a/y' -d 'k=1' -d 'l=2' ;\ncurl 'http://a/z' -X 'DELETE'",
			[]string{"GET http://a/x ", "POST http://a/y k=1&l=2", "DELETE http://a/z "}},
		{"copy all on windows", "curl ^\"http://a/x^\" &\ncurl ^\"http://a/y^\" ^\n  --data-raw ^\"a^&b^\\^\\c^\"",
			[]string{"GET http://a/x ", `POST http://a/y a&b\c`}},
		{"get with data", `curl -G http://a/s?p=1 --data-urlencode "q=red shoes"`, []string{"GET http://a/s?p=1&q=red+shoes "}},
		{"options with values", `curl -o out.json --max-time 5 --retry 2 -u me:pw http://a/x`, []string{"GET http://a/x "}},
		{"comments and blank lines", "# log in first\n\ncurl http://a/login -d 'u=1'\n\n# then\ncurl http://a/me", []string{"POST http://a/login u=1", "GET http://a/me "}},
		{"emoji in two halves", `curl http://a/x --data-raw $'\ud83d\ude00 \x41\n'`, []string{"POST http://a/x \U0001F600 A\n"}},
		{"line break in a windows body", "curl ^\"http://a/x^\" ^\n  --data-raw ^\"one^\n\ntwo^\"", []string{"POST http://a/x one\ntwo"}},
	} {
		reqs, err := Parse(tc.text)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		var got []string
		for _, r := range reqs {
			got = append(got, r.Method+" "+r.URL+" "+r.Body)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
	if reqs, _ := Parse(`curl -u me:pw http://a/x`); reqs[0].header("authorization") != "Basic bWU6cHc=" {
		t.Errorf("-u must become a header, got %v", reqs[0].Headers)
	}
}

func TestParseSaysWhatToDo(t *testing.T) {
	for text, want := range map[string]string{
		"":                                "nothing was pasted",
		"hello":                           "no curl command",
		`fetch("http://a/x", {"body":1})`: "Copy as cURL",
		`curl 'http://a/x' -H 'accept`:    "cut off",
		`curl -H 'accept: */*'`:           "no address",
	} {
		if _, err := Parse(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want something about %q", text, err, want)
		}
	}
}

func journey() (domain.ScenarioGraph, map[domain.ID]domain.APITemplate) {
	steps := []struct{ label, path string }{
		{"GET /", "/"}, {"GET /items/{id}", "/items/57"}, {"POST /login", "/login"},
		{"POST /cart/items", "/cart/items"}, {"POST /orders/{id}/pay", "/orders/9/pay"},
	}
	g, tmpls := domain.ScenarioGraph{ID: "g"}, map[domain.ID]domain.APITemplate{}
	for _, s := range steps {
		id := domain.ID(s.label)
		method, _, _ := strings.Cut(s.label, " ")
		g.Nodes = append(g.Nodes, domain.Node{ID: id, APITemplateID: id, Label: s.label})
		tmpls[id] = domain.APITemplate{ID: id, Method: method, Path: s.path}
	}
	return g, tmpls
}

func TestPastedRequestsFindTheirSteps(t *testing.T) {
	g, tmpls := journey()
	if got := Missing(g, tmpls); !slices.Equal(got, []domain.ID{"POST /login", "POST /cart/items", "POST /orders/{id}/pay"}) {
		t.Fatalf("steps without a body: %v", got)
	}
	reqs, err := Parse(`curl 'https://shop.example/api/login' -H 'content-type: application/json' --data-raw '{"user":"kim","password":"pw"}' ;
curl 'https://shop.example/api/items/112' -H 'authorization: Bearer old' -H 'if-none-match: "x"' ;
curl 'https://shop.example/api/orders/4711/pay' -X POST -H 'authorization: Bearer new' -H 'idempotency-key: 1-2-3' -H 'x-tenant: 7' -H 'user-agent: Mozilla/5.0' -H 'traceparent: 00-1' --data-raw '{"tpl":"{{name}}"}' ;
curl 'https://stats.example/collect' -X POST -H 'x-api-key: theirs' --data-raw 'v=1' ;
curl 'https://shop.example/api/photos' -F 'file=@me.png'`)
	if err != nil {
		t.Fatal(err)
	}
	out, res := Apply(g, tmpls, reqs)

	if want := []domain.ID{"POST /login", "GET /items/{id}", "POST /orders/{id}/pay"}; !slices.Equal(res.Filled, want) {
		t.Errorf("filled %v, want %v", res.Filled, want)
	}
	if u := res.Unused; len(u) != 2 || u[0].Request != "POST /collect" || u[0].Why != nil || u[1].Request != "POST /api/photos" || u[1].Why[domain.Korean] == "" {
		t.Errorf("unused: %+v, want what no step is like, and the upload with the reason", u)
	}
	if !slices.Equal(res.Auth, []string{"Authorization"}) {
		t.Errorf("login headers %v, want only Authorization", res.Auth)
	}
	if got := Missing(g, out); !slices.Equal(got, []domain.ID{"POST /cart/items"}) {
		t.Errorf("still missing: %v", got)
	}
	// The newest login goes where nothing was pasted; a step keeps its own.
	if h := out["POST /cart/items"].Headers; !maps.Equal(h, map[string]string{"Authorization": "Bearer new"}) {
		t.Errorf("cart headers: %v", h)
	}
	if h := out["GET /items/{id}"].Headers; !maps.Equal(h, map[string]string{"Authorization": "Bearer old"}) {
		t.Errorf("item headers: %v", h)
	}
	pay := out["POST /orders/{id}/pay"]
	if want := map[string]string{"Authorization": "Bearer new", "Idempotency-Key": "{{uuid}}", "X-Tenant": "7", "Content-Type": "application/x-www-form-urlencoded"}; !maps.Equal(pay.Headers, want) {
		t.Errorf("pay headers:\n got %v\nwant %v", pay.Headers, want)
	}
	if len(tmpls["POST /login"].Headers) != 0 || tmpls["POST /login"].PayloadTemplate != "" {
		t.Error("the given templates were changed")
	}

	// What is sent is what was pasted, and the id differs from request to request.
	one, err := load.Render(pay, "http://t", domain.Credential{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	two, _ := load.Render(pay, "http://t", domain.Credential{}, nil)
	if string(one.Body) != `{"tpl":"{{name}}"}` {
		t.Errorf("body on the wire: %s", one.Body)
	}
	if a, b := one.Headers["Idempotency-Key"], two.Headers["Idempotency-Key"]; len(a) != 36 || a == b {
		t.Errorf("idempotency keys %q and %q must be two different ids", a, b)
	}
}

// TestARequestFillsTheHolesOfAnAddress: what may be a secret is not stored, so an earlier run
// comes back with *** in its addresses, and an API description leaves blanks.
func TestARequestFillsTheHolesOfAnAddress(t *testing.T) {
	for _, tc := range []struct{ name, label, path, url, want string }{
		{"a secret in the path", "GET /verify/{id}", "/verify/***", "http://a/verify/Zx%2F81", "/verify/Zx%2F81"},
		{"with a label of its own", "confirm the address", "/verify/***", "http://a/verify/Zx81", "/verify/Zx81"},
		{"behind a proxy", "GET /verify/{id}/now", "/verify/***/now", "http://a/api/v2/verify/Zx81/now", "/verify/Zx81/now"},
		{"a parameter", "GET /items", "/items?page=2&token=***", "http://a/items?token=t%261&page=9", "/items?token=t%261&page=9"},
		{"a secret without a name", "GET /verify", "/verify?***", "http://a/verify?eyJhbGci", "/verify?eyJhbGci"},
		{"the blank of a description", "GET /items/{itemId}/parts", "/items/{itemId}/parts", "http://a/items/7/parts", "/items/7/parts"},
		{"braces in what was pasted", "GET /items/{id}", "/items/{id}", "http://a/items/%7B%7Bx", "/items/%7B%7Bx"},
		{"nothing is missing", "GET /items/{id}", "/items/3?page=2", "http://a/items/7?page=9", "/items/7?page=9"},
		{"the server insists on a parameter", "GET /slots", "/slots", "http://a/api/slots?date=2026-12-25", "/slots?date=2026-12-25"},
		{"it was not needed", "GET /items/{id}", "/items/3?page=2", "http://a/items/7", "/items/7?page=2"},
		{"a value of ours", "GET /names", "/names?q=x", "http://a/names?q={{.visitor}}&r={{x", "/names?q={{.visitor}}&r={{`{{`}}x"},
		{"a value from another step", "GET /orders/{id}", "/orders/{{.order}}", "http://a/orders/7?full=1", "/orders/{{.order}}"},
		{"the request doesn't tell either", "GET /items", "/items?token=***", "http://a/items", "/items?token=***"},
	} {
		g := domain.ScenarioGraph{Nodes: []domain.Node{{ID: "s", APITemplateID: "s", Label: tc.label}}}
		tmpls := map[domain.ID]domain.APITemplate{"s": {ID: "s", Method: "GET", Path: tc.path, Seen: map[string]int{tc.path: 3}}}
		out, res := Apply(g, tmpls, []Request{{Method: "GET", URL: tc.url}})
		if len(res.Filled) != 1 {
			t.Errorf("%s: %s went to no step", tc.name, tc.url)
		}
		got := out["s"]
		delete(got.Seen, tc.want)
		if got.Path != tc.want || len(got.Seen) > 0 || res.Kept != nil {
			t.Errorf("%s: %s, also %v, kept %v; want %s", tc.name, got.Path, got.Seen, res.Kept, tc.want)
		}
		if tmpls["s"].Path != tc.path || tmpls["s"].Seen[tc.path] != 3 {
			t.Errorf("%s: the given template was changed", tc.name)
		}
	}
}

// TestTheAddressesOfTheLogStay: a thousand visitors who open the same item measure a cache. So
// one pasted request does not replace what the log knows, but nobody may think that it did.
func TestTheAddressesOfTheLogStay(t *testing.T) {
	g := domain.ScenarioGraph{Nodes: []domain.Node{{ID: "s", APITemplateID: "s", Label: "GET /users/{id}/orders"}}}
	seen := map[string]int{"/users/3/orders": 3, "/users/4/orders": 1}
	tmpls := map[domain.ID]domain.APITemplate{"s": {ID: "s", Method: "GET", Path: "/users/3/orders", Seen: seen}}
	for url, kept := range map[string]string{"http://a/users/7/orders?all=1": "/users/7/orders?all=1", "http://a/users/4/orders": ""} {
		out, res := Apply(g, tmpls, []Request{{Method: "GET", URL: url}})
		if got := out["s"]; got.Path != "/users/3/orders" || !maps.Equal(got.Seen, seen) || res.Kept["s"] != kept || len(res.Filled) != 1 {
			t.Errorf("%s: %s and %v, kept %v", url, got.Path, got.Seen, res.Kept)
		}
	}
}

// TestWhatWeAskedForIsNoText: the answer to a 409 says to write {{.visitor}} where visitors
// need a value of their own. Whoever did that in the request they had copied sent the braces.
func TestWhatWeAskedForIsNoText(t *testing.T) {
	for pasted, want := range map[string]string{
		`{"mail":"v-{{.visitor}}@example.com","key":"{{ uuid }}"}`: `{"mail":"v-run@example.com","key":"0"}`,
		`{"a":{{.visitor}}}`:              `{"a":run}`,
		`{{{.visitor}}} {{{{uuid}}}} {`:   `{run} {{0}} {`,
		`{"tpl":"{{name}} {{.subject}}"}`: `{"tpl":"{{name}} {{.subject}}"}`,
	} {
		g, tmpls := journey()
		out, _ := Apply(g, tmpls, []Request{{Method: "POST", URL: "http://a/login", Body: pasted}})
		req, err := load.Render(out["POST /login"], "http://t", domain.Credential{}, map[string]string{"visitor": "run"})
		if got := uuids.ReplaceAllString(string(req.Body), "0"); err != nil || got != want {
			t.Errorf("%s was sent as %s, want %s (%v)", pasted, got, want, err)
		}
	}
}

var uuids = regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`)

// TestAStepIsReadyOnceItsAddressIsComplete: nobody has to be asked again whether to send what
// they have pasted, except where it deletes something.
func TestAStepIsReadyOnceItsAddressIsComplete(t *testing.T) {
	g := domain.ScenarioGraph{}
	tmpls := map[domain.ID]domain.APITemplate{}
	for id, request := range map[domain.ID][2]string{
		"item": {"GET", "/items/{id}"}, "part": {"GET", "/items/{id}/parts/{part}?of={of}"}, "list": {"GET", "/items"},
		"search": {"GET", "/search?area={area}&page=1"}, "order": {"GET", "/orders/{{.order}}"}, "verify": {"GET", "/verify/***"},
		"drop": {"DELETE", "/carts/{id}"}, "deleteUser": {"POST", "/users/{id}/off"}, "bye": {"POST", "/members/{id}/withdraw"},
	} {
		g.Nodes = append(g.Nodes, domain.Node{ID: id, APITemplateID: id})
		tmpls[id] = domain.APITemplate{ID: id, Method: request[0], Path: request[1]}
	}
	_, res := Apply(g, tmpls, []Request{
		{Method: "GET", URL: "http://a/items/7"}, {Method: "GET", URL: "http://a/items/8"}, {Method: "GET", URL: "http://a/items"},
		{Method: "GET", URL: "http://a/items/7/parts/2"}, // of which one, it does not say
		{Method: "GET", URL: "http://a/orders/7"}, {Method: "GET", URL: "http://a/verify/Zx81"},
		{Method: "DELETE", URL: "http://a/carts/7"}, {Method: "POST", URL: "http://a/users/7/off"}, {Method: "POST", URL: "http://a/members/7/withdraw"},
		{Method: "GET", URL: "http://a/search?area=Seoul"},
	})
	if len(res.Filled) != len(tmpls) || !slices.Equal(res.Completed, []domain.ID{"item", "search"}) {
		t.Errorf("filled %v, completed %v", res.Filled, res.Completed)
	}
}

func TestALoginAloneIsEnough(t *testing.T) {
	g, tmpls := journey()
	reqs, _ := Parse(`curl 'https://shop.example/me' -b 'sid=abc'`)
	out, res := Apply(g, tmpls, reqs)
	if len(res.Unused) != 1 || res.Unused[0].Request != "GET /me" || !slices.Equal(res.Auth, []string{"Cookie"}) || out["GET /"].Headers["Cookie"] != "sid=abc" {
		t.Errorf("the session of a page outside the journey must still be used: %+v %v", res, out["GET /"].Headers)
	}
	// Two sites, and neither is known to be the user's: take nothing.
	reqs, _ = Parse("curl 'https://a.example/me' -b 'sid=abc'\ncurl 'https://b.example/me' -b 'sid=xyz'")
	if _, res := Apply(g, tmpls, reqs); len(res.Auth) != 0 {
		t.Errorf("guessed a login: %+v", res)
	}
}

func TestTheMostSpecificStepWins(t *testing.T) {
	g := domain.ScenarioGraph{}
	tmpls := map[domain.ID]domain.APITemplate{}
	for _, label := range []string{"POST /", "POST /{x}", "POST /items", "POST /cart/items", "POST /cart/{x}", "POST /v1/coupons"} {
		id := domain.ID(label)
		g.Nodes = append(g.Nodes, domain.Node{ID: id, APITemplateID: id, Label: label})
		tmpls[id] = domain.APITemplate{ID: id, Method: "POST", Path: "/"}
	}
	for path, want := range map[string]domain.ID{
		"/cart/items": "POST /cart/items", "/api/cart/items": "POST /cart/items", "/cart/9": "POST /cart/{x}",
		"/": "POST /", "/about": "POST /{x}", "/shop/items": "POST /items",
		"/coupons": "POST /v1/coupons", // the log was written in front of the prefix
	} {
		_, res := Apply(g, tmpls, []Request{{Method: "POST", URL: "http://a" + path, Body: "x"}})
		if !slices.Equal(res.Filled, []domain.ID{want}) {
			t.Errorf("%s went to %v, want %s", path, res.Filled, want)
		}
	}
	if _, res := Apply(g, tmpls, []Request{{Method: "POST", URL: "http://a/x/y", Body: "x"}}); len(res.Filled) != 0 {
		t.Errorf("/x/y belongs to no step, but went to %v", res.Filled)
	}
}
