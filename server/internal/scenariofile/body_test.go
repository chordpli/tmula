package scenariofile

import (
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

// TestBodies: a JSON body may be written as keys and values, wherever a request is.
func TestBodies(t *testing.T) {
	const doc = `
target: http://127.0.0.1:1
flow:
  - id: text
    request: POST /a
    body: '{"b": 1, "a": "x"}'
  - id: values
    request: POST /b
    body: { sku: "{{.sku}}", qty: 2, id: 12345678901234567, note: "a & b < c", tags: [x, { z: null }] }
  - id: list
    request: POST /c
    body: [1, true]
  - id: form
    request: POST /d
    body: user=kim&password=pw
  - id: none
    request: POST /e
    body:
auth:
  strategy: login
  login:
    flow:
      - id: login
        request: POST /login
        body: { user: kim, password: "{{.password}}" }
`
	s, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"text":   `{"b": 1, "a": "x"}`,
		"values": `{"id":12345678901234567,"note":"a & b < c","qty":2,"sku":"{{.sku}}","tags":["x",{"z":null}]}`,
		"list":   `[1,true]`,
		"form":   `user=kim&password=pw`,
		"none":   ``,
	}
	for _, st := range s.Flow {
		if string(st.Body) != want[st.ID] {
			t.Errorf("%s: %s, want %s", st.ID, st.Body, want[st.ID])
		}
	}
	if got := s.Auth.Login.Flow[0].Body; got != `{"password":"{{.password}}","user":"kim"}` {
		t.Errorf("login: %s", got)
	}

	const graph = `
target: http://127.0.0.1:1
start: a
graph: { nodes: [{ id: a, apiTemplateId: a }] }
templates:
  a: { method: POST, path: /a, body: { qty: 2 } }
`
	if s, err = Parse([]byte(graph)); err != nil {
		t.Fatal(err)
	}
	if got := s.Templates["a"].PayloadTemplate; got != `{"qty":2}` {
		t.Errorf("a template: %s", got)
	}
	twice := strings.Replace(graph, "body:", "payloadTemplate: x, body:", 1)
	if _, err := Parse([]byte(twice)); err == nil || !strings.Contains(err.Error(), "keep one") {
		t.Errorf("two bodies for one template: %v", err)
	}
	if kind := domain.ContentType(nil, s.Templates["a"].PayloadTemplate); kind != "application/json" {
		t.Errorf("it would be sent as %q", kind)
	}
}
