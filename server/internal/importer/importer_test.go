package importer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// TestExampleImportFilesParse keeps the shipped import examples
// (examples/imports) valid: they must parse into a non-trivial scenario so the
// "import this file" docs and UI demo never point at a broken sample.
func TestExampleImportFilesParse(t *testing.T) {
	importsDir := filepath.Join("..", "..", "..", "examples", "imports")

	oa, err := os.ReadFile(filepath.Join(importsDir, "shop.openapi.yaml"))
	if err != nil {
		t.Fatalf("read openapi example: %v", err)
	}
	if sc, err := FromOpenAPI(oa); err != nil {
		t.Fatalf("import openapi example: %v", err)
	} else if len(sc.Flow) < 6 {
		t.Errorf("openapi example flow = %d steps, want >= 6", len(sc.Flow))
	}

	har, err := os.ReadFile(filepath.Join(importsDir, "shop-session.har"))
	if err != nil {
		t.Fatalf("read har example: %v", err)
	}
	if sc, err := FromHAR(har, ""); err != nil {
		t.Fatalf("import har example: %v", err)
	} else if len(sc.Flow) < 5 {
		t.Errorf("har example flow = %d steps, want >= 5", len(sc.Flow))
	}

	tix, err := os.ReadFile(filepath.Join(importsDir, "ticketing.openapi.yaml"))
	if err != nil {
		t.Fatalf("read ticketing example: %v", err)
	}
	if sc, err := FromOpenAPI(tix); err != nil {
		t.Fatalf("import ticketing example: %v", err)
	} else if len(sc.Flow) < 5 {
		t.Errorf("ticketing example flow = %d steps, want >= 5", len(sc.Flow))
	}
}

const openAPIv3 = `
openapi: 3.0.0
servers:
  - url: http://api.example.com
paths:
  /health:
    get: {}
  /users:
    get:
      operationId: listUsers
    post:
      operationId: createUser
      requestBody:
        content:
          application/json:
            example: { "name": "alice" }
`

func TestFromOpenAPIv3(t *testing.T) {
	s, err := FromOpenAPI([]byte(openAPIv3))
	if err != nil {
		t.Fatalf("FromOpenAPI: %v", err)
	}
	if s.Target != "http://api.example.com" {
		t.Errorf("target = %q", s.Target)
	}
	if len(s.Flow) != 3 {
		t.Fatalf("flow = %d steps, want 3", len(s.Flow))
	}
	// The POST /users step carries the example body.
	var post *scenariofile.Step
	for i := range s.Flow {
		if s.Flow[i].Request == "POST /users" {
			post = &s.Flow[i]
		}
	}
	if post == nil {
		t.Fatal("no POST /users step")
	}
	if post.ID != "createUser" {
		t.Errorf("post id = %q, want createUser (from operationId)", post.ID)
	}
	if !strings.Contains(string(post.Body), "alice") {
		t.Errorf("post body = %q, want the example with alice", post.Body)
	}

	// The imported scenario must expand into a runnable spec.
	if _, err := scenariofile.Expand(s); err != nil {
		t.Errorf("expand imported scenario: %v", err)
	}
}

func TestFromOpenAPISwagger2(t *testing.T) {
	const doc = `
swagger: "2.0"
host: api.example.com
basePath: /v1
schemes: [https]
paths:
  /ping:
    get: {}
`
	s, err := FromOpenAPI([]byte(doc))
	if err != nil {
		t.Fatalf("FromOpenAPI: %v", err)
	}
	if s.Target != "https://api.example.com" {
		t.Errorf("target = %q, want https://api.example.com", s.Target)
	}
	if len(s.Flow) != 1 || s.Flow[0].Request != "GET /v1/ping" {
		t.Errorf("flow = %+v, want the basePath in front of the step", s.Flow)
	}
}

// The path of the server is in the steps and not in the target: most people test another
// server than the one in the document, and it serves the API below the same path.
func TestPathsGoBelowThatOfTheServer(t *testing.T) {
	for where, want := range map[string][2]string{
		`servers: [{url: /api/v3}]`: {"", "GET /api/v3/pets"},
		`servers: [{url: api/v3/}]`: {"", "GET /api/v3/pets"},
		`servers: [{url: /}]`:       {"", "GET /pets"},
		`servers: [{url: "https://pets.example/api/v3/"}, {url: "https://b.example/v4"}]`:                     {"https://pets.example", "GET /api/v3/pets"},
		`servers: [{url: "https://pets.example"}]`:                                                            {"https://pets.example", "GET /pets"},
		`servers: [{url: "localhost:3000/api"}]`:                                                              {"http://localhost:3000", "GET /api/pets"},
		`servers: [{url: "127.0.0.1:3000/api"}]`:                                                              {"http://127.0.0.1:3000", "GET /api/pets"},
		`servers: [{url: "http://a.example:{port}/{v}", variables: {port: {default: 81}, v: {default: v2}}}]`: {"http://a.example:81", "GET /v2/pets"},
		`servers: [{url: "https://{region}.example/v1", variables: {region: {enum: [eu, us], default: us}}}]`: {"https://us.example", "GET /v1/pets"},
		"basePath: /v2":                                    {"", "GET /v2/pets"},
		"host: pets.example\nbasePath: v2/":                {"https://pets.example", "GET /v2/pets"},
		"host: pets.example\nschemes: [http]\nbasePath: /": {"http://pets.example", "GET /pets"},
		"info: {}": {"", "GET /pets"},
	} {
		s, err := FromOpenAPI([]byte(where + "\npaths:\n  /pets: { get: {} }\n"))
		if err != nil {
			t.Errorf("%s: %v", where, err)
			continue
		}
		if got := [2]string{s.Target, s.Flow[0].Request}; got != want {
			t.Errorf("%s: %q, want %q", where, got, want)
		}
		if s.Flow[0].ID != "get_pets" {
			t.Errorf("%s: the step is called %s, want the short name", where, s.Flow[0].ID)
		}
	}
}

// Signing in is a request to the same server.
func TestLoginGoesBelowThePathOfTheServer(t *testing.T) {
	const doc = `
servers: [{url: "http://shop.test/api"}]
security: [{auth: []}]
components: {securitySchemes: {auth: {%s}}}
paths:
  /login: {post: {security: []}}
  /register: {post: {security: []}}
`
	for scheme, want := range map[string]string{
		"type: http, scheme: bearer":                                                   "POST /api/login",
		"type: oauth2, flows: {password: {tokenUrl: /login}}":                          "POST /api/login",
		"type: oauth2, flows: {password: {tokenUrl: token}}":                           "POST /api/token",
		"type: oauth2, flows: {password: {tokenUrl: /oauth/token}}":                    "POST /oauth/token",
		`type: oauth2, flows: {password: {tokenUrl: "https://shop.test/oauth/token"}}`: "POST /oauth/token",
	} {
		s, err := FromOpenAPI([]byte(fmt.Sprintf(doc, scheme)))
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Auth.Login.Flow[0].Request; got != want {
			t.Errorf("%s: visitors sign in with %s, want %s", scheme, got, want)
		}
	}
}

func TestFromHAR(t *testing.T) {
	const har = `{"log":{"entries":[
    {"request":{"method":"GET","url":"http://app.test/home"}},
    {"request":{"method":"POST","url":"http://app.test/login","postData":{"text":"{\"u\":\"a\"}"}}},
    {"request":{"method":"GET","url":"http://cdn.other/asset.js"}}
  ]}}`
	s, err := FromHAR([]byte(har), "")
	if err != nil {
		t.Fatalf("FromHAR: %v", err)
	}
	if s.Target != "http://app.test" {
		t.Errorf("target = %q, want http://app.test", s.Target)
	}
	if len(s.Flow) != 2 {
		t.Fatalf("flow = %d steps, want 2 (cross-origin dropped)", len(s.Flow))
	}
	if s.Flow[0].Request != "GET /home" || s.Flow[1].Request != "POST /login" {
		t.Errorf("flow order wrong: %+v", s.Flow)
	}
	if s.Flow[1].Body != `{"u":"a"}` {
		t.Errorf("login body = %q", s.Flow[1].Body)
	}
}

// The body of a step has one name in a file, whatever form the journey is written in.
func TestMarshalCallsABodyBody(t *testing.T) {
	doc, err := Marshal(scenariofile.Scenario{
		Target:    "http://svc.test",
		Graph:     &domain.ScenarioGraph{Nodes: []domain.Node{{ID: "pay", APITemplateID: "t_pay"}}},
		Templates: map[domain.ID]domain.APITemplate{"t_pay": {Method: "POST", Path: "/pay", PayloadTemplate: `{"id":7}`}},
		Start:     "pay",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), `body: '{"id":7}'`) || strings.Contains(string(doc), "payloadTemplate") {
		t.Errorf("written as\n%s", doc)
	}
	if sc, err := scenariofile.Parse(doc); err != nil || sc.Templates["t_pay"].PayloadTemplate != `{"id":7}` {
		t.Errorf("read back as %+v, %v", sc.Templates, err)
	}
}

func TestOpenAPIGenericVerbsNotCheckout(t *testing.T) {
	// Generic verbs like completeProfile must NOT be ranked as checkout (and shoved
	// to the end) just because they contain "complete"/"confirm". They get the
	// neutral middle stage, so they sort before a real checkout.
	const doc = `
openapi: 3.0.0
servers:
  - url: http://h
paths:
  /catalog:
    get: { operationId: listCatalog }
  /profile/complete:
    post: { operationId: completeProfile }
  /checkout:
    post: { operationId: checkout }
`
	s, err := FromOpenAPI([]byte(doc))
	if err != nil {
		t.Fatalf("FromOpenAPI: %v", err)
	}
	want := []string{"GET /catalog", "POST /profile/complete", "POST /checkout"}
	for i, w := range want {
		if s.Flow[i].Request != w {
			t.Errorf("step %d = %q, want %q (a generic 'complete' verb must not rank as checkout)", i, s.Flow[i].Request, w)
		}
	}
}

func TestOpenAPIKeywordJourneyOrder(t *testing.T) {
	// Paths are declared scrambled; the importer should reorder them into a
	// plausible shopping journey from the operationId/path keywords, not
	// alphabetically (which would give addToCart, browse, category, ...).
	const doc = `
openapi: 3.0.0
servers:
  - url: http://shop
paths:
  /checkout:
    post: { operationId: checkout }
  /cart:
    post: { operationId: addToCart }
  /product:
    get: { operationId: product }
  /search:
    get: { operationId: search }
  /browse:
    get: { operationId: browse }
  /category:
    get: { operationId: category }
`
	s, err := FromOpenAPI([]byte(doc))
	if err != nil {
		t.Fatalf("FromOpenAPI: %v", err)
	}
	want := []string{
		"GET /browse",   // land
		"GET /category", // browse a collection
		"GET /search",
		"GET /product", // view a specific item
		"POST /cart",   // add to cart
		"POST /checkout",
	}
	if len(s.Flow) != len(want) {
		t.Fatalf("flow = %d steps, want %d", len(s.Flow), len(want))
	}
	for i, w := range want {
		if s.Flow[i].Request != w {
			t.Errorf("step %d = %q, want %q", i, s.Flow[i].Request, w)
		}
	}
}

func TestOpenAPITicketingJourneyOrder(t *testing.T) {
	// A non-shopping (ticketing) API must also order into a sensible journey:
	// sign in -> browse events -> view seats -> reserve -> pay.
	const doc = `
openapi: 3.0.0
servers:
  - url: http://tix
paths:
  /checkout:
    post: { operationId: checkout }
  /reservations:
    post: { operationId: reserve }
  /events/{id}/seats:
    get: { operationId: seats }
  /events:
    get: { operationId: listEvents }
  /login:
    post: { operationId: login }
`
	s, err := FromOpenAPI([]byte(doc))
	if err != nil {
		t.Fatalf("FromOpenAPI: %v", err)
	}
	want := []string{
		"POST /login",            // authenticate
		"GET /events",            // browse the collection
		"GET /events/{id}/seats", // same stage, deeper path sorts after
		"POST /reservations",     // reserve
		"POST /checkout",         // pay last
	}
	if len(s.Flow) != len(want) {
		t.Fatalf("flow = %d steps, want %d", len(s.Flow), len(want))
	}
	for i, w := range want {
		if s.Flow[i].Request != w {
			t.Errorf("step %d = %q, want %q", i, s.Flow[i].Request, w)
		}
	}
}

func TestOpenAPIJourneyOrder(t *testing.T) {
	const doc = `
openapi: 3.0.0
servers:
  - url: http://h
paths:
  /users/{id}:
    get: {}
  /users:
    delete: {}
    get: {}
    post: {}
`
	s, err := FromOpenAPI([]byte(doc))
	if err != nil {
		t.Fatalf("FromOpenAPI: %v", err)
	}
	// Shallower path first; within /users reads before writes (GET, POST,
	// DELETE); then the nested /users/{id}.
	want := []string{"GET /users", "POST /users", "DELETE /users", "GET /users/{id}"}
	if len(s.Flow) != len(want) {
		t.Fatalf("flow = %d steps, want %d", len(s.Flow), len(want))
	}
	for i, w := range want {
		if s.Flow[i].Request != w {
			t.Errorf("step %d = %q, want %q", i, s.Flow[i].Request, w)
		}
	}
}

func TestHARStepIDIncludesQuery(t *testing.T) {
	const har = `{"log":{"entries":[
    {"request":{"method":"GET","url":"http://h/search?q=1"}},
    {"request":{"method":"GET","url":"http://h/search?q=2"}}
  ]}}`
	s, err := FromHAR([]byte(har), "")
	if err != nil {
		t.Fatalf("FromHAR: %v", err)
	}
	if len(s.Flow) != 2 {
		t.Fatalf("flow = %d, want 2", len(s.Flow))
	}
	if s.Flow[0].ID == s.Flow[1].ID {
		t.Errorf("ids collided: both %q (query should distinguish them)", s.Flow[0].ID)
	}
	if !strings.Contains(s.Flow[0].ID, "1") || !strings.Contains(s.Flow[1].ID, "2") {
		t.Errorf("ids %q / %q should reflect the query values", s.Flow[0].ID, s.Flow[1].ID)
	}
}

func TestMarshalRoundtrip(t *testing.T) {
	s, err := FromOpenAPI([]byte(openAPIv3))
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	data, err := Marshal(s)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	back, err := scenariofile.Parse(data)
	if err != nil {
		t.Fatalf("re-parse marshaled scenario: %v", err)
	}
	if back.Target != s.Target || len(back.Flow) != len(s.Flow) {
		t.Errorf("roundtrip mismatch: target %q vs %q, flow %d vs %d",
			back.Target, s.Target, len(back.Flow), len(s.Flow))
	}
}

func TestImportRejectsEmpty(t *testing.T) {
	if _, err := FromOpenAPI([]byte(`openapi: 3.0.0`)); err == nil {
		t.Error("openapi with no paths should error")
	}
	if _, err := FromHAR([]byte(`{"log":{"entries":[]}}`), ""); err == nil {
		t.Error("har with no entries should error")
	}
}

// TestOpenAPIDropsSpaceInPath covers an OpenAPI path containing a space. The
// operation is dropped; a clean sibling path survives and the result expands.
func TestOpenAPIDropsSpaceInPath(t *testing.T) {
	const doc = `
openapi: 3.0.0
servers:
  - url: http://api.example.com
paths:
  "/good":
    get: {}
  "/bad path":
    get: {}
`
	s, err := FromOpenAPI([]byte(doc))
	if err != nil {
		t.Fatalf("FromOpenAPI: %v", err)
	}
	if len(s.Flow) != 1 || s.Flow[0].Request != "GET /good" {
		t.Fatalf("flow = %+v, want only GET /good (space-in-path dropped)", s.Flow)
	}
	if _, err := scenariofile.Expand(s); err != nil {
		t.Errorf("expand sanitized scenario: %v", err)
	}
}

// TestOpenAPIAllPathsUnsafeErrors covers the case where every path is malformed:
// the importer must report no usable operations rather than return an empty flow.
func TestOpenAPIAllPathsUnsafeErrors(t *testing.T) {
	const doc = `
openapi: 3.0.0
servers:
  - url: http://api.example.com
paths:
  "/bad path":
    get: {}
`
	if _, err := FromOpenAPI([]byte(doc)); err == nil {
		t.Error("openapi whose only path is malformed should error (no usable operations)")
	}
}

// The document says which ids exist, if it has examples. What it does not say cannot be
// asked for, and a test must not delete anything unasked: both wait for the user.
func TestAddressesOfADocumentAreFilledIn(t *testing.T) {
	const doc = `
openapi: 3.0.0
servers: [{url: "http://api.test"}]
components:
  parameters:
    Item: {name: itemId, in: path, required: true, schema: {type: integer, example: 7}}
paths:
  /items/{itemId}:
    parameters: [{$ref: "#/components/parameters/Item"}]
    get: {operationId: item}
    delete: {operationId: removeItem}
    post: {operationId: deleteItemLater}
  /shops/{shop}/hours:
    get:
      operationId: hours
      parameters:
        - {name: shop, in: path, required: true, examples: {b: {value: "x"}, a: {value: "Seoul / 1"}}}
        - {name: day, in: query, required: true, schema: {type: string, enum: [mon, tue]}}
        - {name: page, in: query, schema: {type: integer, default: 3}}
  /orders/{orderId}:
    get:
      operationId: order
      parameters: [{name: orderId, in: path, required: true, schema: {type: string}}]
  /slots:
    get:
      operationId: slots
      parameters:
        - {name: date, in: query, required: true, schema: {type: string}}
        - {name: party, in: query, required: true, schema: {type: integer, example: 2}}
        - {name: note, in: query, schema: {type: string}}
  /me/withdraw:
    post: {operationId: goodbye}
  /members/7/status:
    post: {operationId: withdrawMember}
`
	s, err := FromOpenAPI([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, step := range s.Flow {
		got[step.ID] = step.Request
	}
	want := map[string]string{
		"item": "GET /items/7", "removeItem": "DELETE /items/7", "deleteItemLater": "POST /items/7",
		"hours": "GET /shops/Seoul%20%2F%201/hours?day=mon", "order": "GET /orders/{orderId}",
		"slots":   "GET /slots?party=2&date={date}",                                // it was sent without a date, and nobody knew
		"goodbye": "POST /me/withdraw", "withdrawMember": "POST /members/7/status", // the account of whoever's login was pasted was gone
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("steps:\n%v\nwant\n%v", got, want)
	}
	left := map[domain.ID]bool{}
	for _, id := range s.Skip {
		left[id] = true
	}
	if len(left) != 6 || !left["removeItem"] || !left["deleteItemLater"] || !left["order"] || !left["slots"] || !left["goodbye"] || !left["withdrawMember"] {
		t.Errorf("left out: %v, want removeItem, deleteItemLater, order, slots, goodbye and withdrawMember", s.Skip)
	}

	old, err := FromOpenAPI([]byte(`
swagger: "2.0"
host: api.test
parameters: {Item: {name: itemId, in: path, type: integer, x-example: 42}}
paths:
  /items/{itemId}: {get: {parameters: [{$ref: "#/parameters/Item"}]}}
`))
	if err != nil || old.Flow[0].Request != "GET /items/42" || len(old.Skip) > 0 {
		t.Errorf("Swagger 2: %+v, %v", old, err)
	}
}
