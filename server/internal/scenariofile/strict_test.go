package scenariofile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

func TestMistakesAreNamedWhereTheyAre(t *testing.T) {
	for _, tc := range []struct{ doc, want string }{
		{"flwo:\n  - id: list\n", `unknown key "flwo"; did you mean "flow"?`},
		{"user: 5\n", `unknown key "user"; did you mean "users"?`},
		{"flow:\n  - id: list\n    reqeust: GET /items\n", `unknown key "reqeust" in step "list"; did you mean "request"?`},
		{"flow:\n  - request: GET /items\n    boddy: x\n", `unknown key "boddy" in step 1 (GET /items); did you mean "body"?`},
		{"flow:\n  - id: a\n    url: /items\n", `unknown key "url" in step "a"; the keys there are id, request, body, headers, extract, dependsOn, weight`},
		{"flow:\n  - id: a\n  - id: b\n    dependsOn: [a]\n", `step "b": dependsOn takes one step id, not a list`},
		{"flow:\n  - GET /items\n", `step 1 takes keys and values, not "GET /items"`},
		{"flow:\n  id: a\n", `flow takes a list, not keys and values`},
		{"users: many\n", `users takes a whole number, not "many"`},
		{"users: 2.5\n", `users takes a whole number, not 2.5`},
		{"open:\n  rate: fast\n", `open.rate takes a number, not "fast"`},
		{"open:\n  thinkMs: 200\n", `open.thinkMs takes a list, not 200`},
		{"auth:\n  login:\n    flow:\n      - id: in\n        reqest: POST /login\n", `unknown key "reqest" in auth.login.flow step "in"; did you mean "request"?`},
		{"auth:\n  usrs: []\n", `unknown key "usrs" in auth; did you mean "users"?`},
		{"templates:\n  t:\n    methd: GET\n", `unknown key "methd" in templates.t; did you mean "method"?`},
		{"graph:\n  edges:\n    - {from: a, too: b}\n", `unknown key "too" in graph.edges[0]; did you mean "to"?`},
		{"probe:\n  peakRPS: 10\n  pushh: 3\n", `unknown key "pushh" in probe`},
		{"templates:\n  t: {body: a, payloadTemplate: b}\n", `template "t" has both body and payloadTemplate`},
		{"target: a\ntarget: b\n", `key "target" already set`},
		{"target: a\n---\ntarget: b\n", `there is a second scenario after a line with ---`},
		{"users: 007x\n", `users takes a whole number, not "007x"`},
		{"users: '7'\n", `users takes a whole number, not "7"`},
		{"users: 99999999999999999999\n", `users takes a whole number, not 99999999999999999999`},
		{"open:\n  rate: .inf\n", `open.rate takes a number, not .inf`},
		{"probe:\n  keepGoing: 1\n", `probe.keepGoing takes true or false, not 1`},
		{"target: {a: b}\n", `target takes one value, not keys and values`},
		{"flow:\n\t- id: a\n", `yaml: line 2: found character that cannot start any token`},
	} {
		_, err := Parse([]byte(tc.doc))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q:\n got %v\nwant %s", tc.doc, err, tc.want)
		}
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "json") {
			t.Errorf("%q: the message speaks of JSON to someone who wrote YAML: %v", tc.doc, err)
		}
	}
	for _, doc := range []string{"", "just words", "- a\n- b\n", `10.0.0.1 - - [10/Oct/2026:13:55:36 +0000] "GET / HTTP/1.1" 200 12`} {
		if _, err := Parse([]byte(doc)); !errors.Is(err, ErrNotAScenario) {
			t.Errorf("%q: got %v, want ErrNotAScenario", doc, err)
		}
	}
}

func TestMistakesInAFlowAreNamedByTheStep(t *testing.T) {
	for _, tc := range []struct{ flow, en, ko string }{
		{"  - request: GET /items\n", `step 1 (GET /items) has no id`, `1번째 단계(GET /items)에 id가 없어요`},
		{"  - id: a\n    request: FETCH /items\n", `step "a": FETCH is not an HTTP method`, `"a" 단계: FETCH 메서드는 없어요`},
		{"  - id: a\n    request: /items\n", `step "a": request "/items" must be "METHOD /path"`, `"a" 단계: request에는 메서드와 경로를 함께 써 주세요`},
		{"  - id: a\n    request: GET items\n", `step "a": request path "items" must start with /`, `"a" 단계: "items" 경로는 /로 시작해야 해요`},
		{"  - id: a\n    request: GET /find?q=red shoes\n", `step "a": request path "/find?q=red shoes" has a space in it; write %20 instead`, `빈칸은 %20으로 써 주세요`},
		{"  - { id: a, request: GET / }\n  - { id: a, request: GET /b }\n", `duplicate step id "a"`, `id가 "a"인 단계가 둘이에요`},
		{"  - { id: a, request: GET /, dependsOn: b }\n", `step "a" dependsOn unknown step "b"`, `"a" 단계의 dependsOn에 적힌 "b" 단계가 없어요`},
	} {
		s, err := Parse([]byte("target: http://localhost:1\nflow:\n" + tc.flow))
		if err != nil {
			t.Fatal(err)
		}
		_, err = Expand(s)
		if err == nil {
			t.Errorf("%q: no error, want %s", tc.flow, tc.en)
			continue
		}
		said := domain.InAnyWords(err)
		if !strings.Contains(said[domain.English], tc.en) || !strings.Contains(said[domain.Korean], tc.ko) {
			t.Errorf("%q: got %v, want %s and %s", tc.flow, said, tc.en, tc.ko)
		}
	}
}

// People write {{ .id }} as often as {{.id}}. The spaces in it took the step for one that
// has no method and path.
func TestSpacesInAPlaceholder(t *testing.T) {
	s, err := Parse([]byte("target: http://localhost:1\nflow:\n" +
		"  - { id: a, request: GET /a, extract: { id: id } }\n" +
		"  - id: b\n    request: \" get  /b/{{ .id }}?q={{ .id | urlquery }}  \"\n"))
	if err != nil {
		t.Fatal(err)
	}
	run, err := Expand(s)
	if err == nil {
		_, err = run.Ready()
	}
	if b := run.Templates["t_b"]; err != nil || b.Method != "GET" || b.Path != "/b/{{ .id }}?q={{ .id | urlquery }}" {
		t.Errorf("read as %q %q, %v", b.Method, b.Path, err)
	}
}

func TestWhatPeopleWriteKeepsItsValue(t *testing.T) {
	s, err := Parse([]byte(`
target: http://localhost:3000
seed: 9007199254740993
maxsteps: 3
auth:
  users:
    - {subject: 1001, token: 0042}
graph:
  id: g
  nodes: [{id: 104, apiTemplateId: pay}, {id: exit}]
  edges: [{from: 104, to: exit, weight: 1}]
start: 104
templates:
  pay:
    method: POST
    path: /pay
    body: '{"total":42}'
`))
	if err != nil {
		t.Fatal(err)
	}
	if s.Seed != 9007199254740993 {
		t.Errorf("a long seed lost its last digits: %d", s.Seed)
	}
	if s.MaxSteps != 3 || s.Start != "104" || s.Graph.Nodes[0].ID != "104" || s.Auth.Users[0] != (Credential{"1001", "0042"}) {
		t.Errorf("numbers used as names or keys in lower case were not understood: %+v", s)
	}
	if got := s.Templates["pay"].PayloadTemplate; got != `{"total":42}` {
		t.Errorf("a template's body was dropped, got %q", got)
	}
	if _, err := Expand(s); err != nil {
		t.Error(err)
	}
}

// TestBareValuesStayAsWritten: YAML takes 01012345678 for the number 1012345678, NO for
// false and 1.10 for 1.1. The server got those, and the file did not show why it refused.
func TestBareValuesStayAsWritten(t *testing.T) {
	s, err := Parse([]byte(`
target: http://127.0.0.1:1
users: 020
seed: +7
deviationRate: .05
flow:
  - id: 007
    request: POST /a
    headers: { X-Version: 1.10, X-Flag: on, X-Id: 0042, X-Day: 2026-12-24, X-Hex: 0x1F, X-None: , X-Null: "null", 08: "~" }
    extract: { id: 0 }
    body:
      phone: 01012345678
      intl: +821012345678
      zip: 00668
      country: NO
      words: [yes, no, on, off, y, n, Y, On]
      numbers: [0, -0.50, 1.10, 12345678901234567890123, 1e3, .5, -.5, 5.]
      facts: [true, False, TRUE, null, ~, Null]
      quoted: ["true", "null", "~", "12", '']
      neither: [0x1F, 0o17, 1_000, .inf, 1:30, 2026-12-24, 1.2.3, 010.5, 08]
      empty:
      no: 1
      1.10: key
  - { id: text, request: POST /b, body: 007 }
  - { id: number, request: POST /c, body: 7 }
  - { id: none, request: POST /d, body: }
`))
	if err != nil {
		t.Fatal(err)
	}
	if s.Users != 20 || s.Seed != 7 || s.DeviationRate != 0.05 || s.Flow[0].ID != "007" || s.Flow[0].Extract["id"] != "0" {
		t.Errorf("zeros in front count in a name and mean nothing in a number: %+v", s)
	}
	for name, want := range map[string]string{
		"X-Version": "1.10", "X-Flag": "on", "X-Id": "0042", "X-Day": "2026-12-24", "X-Hex": "0x1F", "X-None": "", "X-Null": "null", "08": "~",
	} {
		if got, ok := s.Flow[0].Headers[name]; !ok || got != want {
			t.Errorf("header %s: %q, want %q", name, got, want)
		}
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s.Flow[0].Body), &body); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"phone": `"01012345678"`, "intl": `"+821012345678"`, "zip": `"00668"`, "country": `"NO"`,
		"words":   `["yes","no","on","off","y","n","Y","On"]`,
		"numbers": `[0,-0.50,1.10,12345678901234567890123,1e3,0.5,-0.5,5]`,
		"facts":   `[true,false,true,null,null,null]`,
		"quoted":  `["true","null","~","12",""]`,
		"neither": `["0x1F","0o17","1_000",".inf","1:30","2026-12-24","1.2.3","010.5","08"]`,
		"empty":   `null`, "no": `1`, "1.10": `"key"`,
	} {
		if got := string(body[name]); got != want {
			t.Errorf("body %s: %s, want %s", name, got, want)
		}
	}
	for i, want := range []Payload{"007", "7", ""} {
		if got := s.Flow[i+1].Body; got != want {
			t.Errorf("body of step %s: %q, want %q", s.Flow[i+1].ID, got, want)
		}
	}
}

// TestAProbeNeedsNoValues: "probe:" alone was read as no probe at all, and the run sent 20
// visitors at once instead.
func TestAProbeNeedsNoValues(t *testing.T) {
	for _, probe := range []string{"probe:", "probe: {}", "probe: ~", "probe:\n  # peakRps: 100"} {
		s, err := Parse([]byte("target: http://h:1\nflow: [{id: a, request: GET /}]\n" + probe + "\n"))
		if err != nil || s.Probe == nil {
			t.Errorf("%q: %+v, %v", probe, s.Probe, err)
		}
	}
	s, err := Parse([]byte("target: http://h:1\nflow: [{id: a, request: GET /}]\nopen:\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Expand(s); err == nil || !strings.Contains(err.Error(), "open.forSeconds") {
		t.Errorf("open without values: %v, want to hear what it needs", err)
	}
	s, err = Parse([]byte("target: http://h:1\nflow: [{id: a, request: GET /}]\nauth:\nmetrics:\nlimits:\n"))
	if err != nil || s.Auth != nil || s.Metrics != nil || s.Limits != nil {
		t.Errorf("what has no defaults is left out: %+v, %v", s, err)
	}
}

// TestDocumentsWithMarkers: a line with --- in front, or behind with nothing after it, is
// no second scenario.
func TestDocumentsWithMarkers(t *testing.T) {
	const doc = "target: http://h:1\nflow: [{id: a, request: GET /}]\n"
	for _, text := range []string{"---\n" + doc, doc + "---\n", "---\n---\n" + doc + "...\n", "# mine\n---\n" + doc + "---\n# the end\n"} {
		if s, err := Parse([]byte(text)); err != nil || len(s.Flow) != 1 {
			t.Errorf("%q: %+v, %v", text, s.Flow, err)
		}
	}
}

func TestExampleScenariosParse(t *testing.T) {
	files, err := filepath.Glob("../../../examples/*/scenario.yaml")
	if err != nil || len(files) < 2 {
		t.Fatalf("found %d example scenarios (%v)", len(files), err)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s, err := Parse(data)
		if err == nil {
			_, err = Expand(s)
		}
		if err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}
