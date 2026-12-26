package scenariofile

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
)

// ErrNotAScenario means the file is something else altogether, such as an access log.
var ErrNotAScenario = errors.New("scenariofile: this is not a scenario; a scenario has keys such as target and flow")

// document is a scenario as people write it: a template may call its payload "body",
// the way a step does.
type document struct {
	Scenario
	Templates map[domain.ID]struct {
		domain.APITemplate
		Body Payload `json:"body"`
	} `json:"templates"`
}

// Parse decodes a scenario document, which is YAML or JSON, into a Scenario. It does not
// expand or fully validate; call Expand.
//
// A key it does not know is an error. Passing over it would run something other than
// what was written: a step with "reqeust" sends nothing at all, and a run without a
// single request looks perfectly clean.
func Parse(data []byte) (Scenario, error) {
	w, err := readDocument(data)
	if err != nil {
		return Scenario{}, fmt.Errorf("scenariofile: %w", err)
	}
	if w.kind != fields {
		return Scenario{}, ErrNotAScenario
	}
	tree, err := fit(reflect.TypeFor[document](), w, place{})
	if err != nil {
		return Scenario{}, fmt.Errorf("scenariofile: %w", err)
	}
	raw, err := json.Marshal(tree)
	if err != nil {
		return Scenario{}, fmt.Errorf("scenariofile: %w", err)
	}
	var doc document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Scenario{}, fmt.Errorf("scenariofile: %w", err)
	}
	s := doc.Scenario
	if doc.Templates != nil {
		s.Templates = make(map[domain.ID]domain.APITemplate, len(doc.Templates))
	}
	for id, t := range doc.Templates {
		if t.Body != "" && t.PayloadTemplate != "" {
			return Scenario{}, fmt.Errorf("scenariofile: template %q has both body and payloadTemplate; they mean the same, so keep one", id)
		}
		t.PayloadTemplate = cmp.Or(t.PayloadTemplate, string(t.Body))
		s.Templates[id] = t.APITemplate
	}
	return s, nil
}

// place names a part of the document in the words of the document.
type place struct{ name, sep string }

func (p place) key(k string) place { return place{p.name + p.sep + k, "."} }

// item names the i-th entry of a list. A step is known by its id, or by what it asks
// for while it has none.
func (p place) item(i int, v written, t reflect.Type) place {
	if t != reflect.TypeFor[Step]() {
		return place{fmt.Sprintf("%s[%d]", p.name, i), "."}
	}
	name := fmt.Sprintf("step %d", i+1)
	if id := v.fields["id"].text; id != "" {
		name = fmt.Sprintf("step %q", id)
	} else if request := v.fields["request"].text; request != "" {
		name += " (" + request + ")"
	}
	if p.name != "flow" {
		name = p.name + " " + name
	}
	return place{name, ": "}
}

// fit gives a part of the document the form of the type it is for, ready to be written as
// JSON. The first thing that has no place there is an error.
func fit(t reflect.Type, v written, at place) (any, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == reflect.TypeFor[Payload]() {
		return v.value(), nil
	}
	if v.kind == nothing {
		if t == reflect.TypeFor[domain.Probe]() || t == reflect.TypeFor[Open]() {
			return map[string]any{}, nil // whoever writes "probe:" wants one
		}
		return nil, nil
	}
	wants := func(what string) error { return fmt.Errorf("%s takes %s, not %s", at.name, what, v) }
	switch t.Kind() {
	case reflect.Struct, reflect.Map:
		if v.kind != fields {
			return nil, wants("keys and values")
		}
		var names []string
		var types map[string]reflect.Type
		if t.Kind() == reflect.Struct {
			names, types = keysOf(t)
		}
		out := make(map[string]any, len(v.fields))
		for _, k := range slices.Sorted(maps.Keys(v.fields)) {
			ft, ok := types[strings.ToLower(k)]
			if t.Kind() == reflect.Map {
				ft, ok = t.Elem(), true
			}
			if !ok {
				return nil, unknownKey(k, names, at)
			}
			var err error
			if out[k], err = fit(ft, v.fields[k], at.key(k)); err != nil {
				return nil, err
			}
		}
		return out, nil
	case reflect.Slice:
		if v.kind != list {
			return nil, wants("a list")
		}
		out := make([]any, len(v.list))
		for i, e := range v.list {
			var err error
			if out[i], err = fit(t.Elem(), e, at.item(i, e, t.Elem())); err != nil {
				return nil, err
			}
		}
		return out, nil
	case reflect.String:
		if v.kind != text {
			if strings.HasSuffix(at.name, "dependsOn") {
				return nil, wants("one step id")
			}
			return nil, wants("one value")
		}
		return v.text, nil
	case reflect.Bool:
		if b, ok := v.bare.(bool); ok {
			return b, nil
		}
		return nil, wants("true or false")
	case reflect.Int, reflect.Int64:
		if n, ok := v.whole(); ok {
			return n, nil
		}
		return nil, wants("a whole number")
	case reflect.Float64:
		if n, ok := v.number(); ok {
			return n, nil
		}
		return nil, wants("a number")
	}
	return nil, fmt.Errorf("%s: nothing can be written there", at.name)
}

// keysOf lists the keys a struct can be written with, in order, and what each takes.
// Upper and lower case are the same to the decoder.
func keysOf(t reflect.Type) (names []string, types map[string]reflect.Type) {
	types = make(map[string]reflect.Type)
	for _, f := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || f.Anonymous || name == "-" {
			continue
		}
		name = cmp.Or(name, f.Name)
		names = append(names, name)
		types[strings.ToLower(name)] = f.Type
	}
	return names, types
}

func unknownKey(key string, names []string, at place) error {
	in := ""
	if at.name != "" {
		in = " in " + at.name
	}
	best, near := "", (len(key)+2)/3+1
	for _, name := range names {
		if d := typos(strings.ToLower(key), strings.ToLower(name)); d < near {
			best, near = name, d
		}
	}
	if best != "" {
		return fmt.Errorf("unknown key %q%s; did you mean %q?", key, in, best)
	}
	return fmt.Errorf("unknown key %q%s; the keys there are %s", key, in, strings.Join(names, ", "))
}

// typos counts the slips that turn a into b: a letter too many, missing, wrong, or
// swapped with its neighbor.
func typos(a, b string) int {
	rows := make([][]int, len(a)+1)
	for i := range rows {
		rows[i] = make([]int, len(b)+1)
		rows[i][0] = i
	}
	for j := range rows[0] {
		rows[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			wrong := 1
			if a[i-1] == b[j-1] {
				wrong = 0
			}
			d := min(rows[i-1][j]+1, rows[i][j-1]+1, rows[i-1][j-1]+wrong)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d = min(d, rows[i-2][j-2]+1)
			}
			rows[i][j] = d
		}
	}
	return rows[len(a)][len(b)]
}

// methods are the ones a step can use.
var methods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions,
}
