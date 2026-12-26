package importer

import (
	"encoding/json"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// parameter is what the importer reads of a parameter in an OpenAPI document, in the
// notation of version 3 or 2.
type parameter struct {
	Ref      string `json:"$ref"`
	Name     string `json:"name"`
	In       string `json:"in"`
	Required bool   `json:"required"`
	sample
	XExample json.RawMessage `json:"x-example"`
	Examples map[string]struct {
		Value json.RawMessage `json:"value"`
	} `json:"examples"`
	Schema sample `json:"schema"`
}

// sample is where a document can give a value that the server is said to accept.
type sample struct {
	Example json.RawMessage   `json:"example"`
	Default json.RawMessage   `json:"default"`
	Enum    []json.RawMessage `json:"enum"`
}

// value is what to send for the parameter, "" if the document does not say.
func (p parameter) value() string {
	all := []json.RawMessage{p.Example, p.XExample}
	for _, name := range slices.Sorted(maps.Keys(p.Examples)) {
		all = append(all, p.Examples[name].Value)
	}
	all = append(all, p.Schema.Example, p.Default, p.Schema.Default)
	all = append(append(all, p.Enum...), p.Schema.Enum...)
	for _, raw := range all {
		var v any
		if json.Unmarshal(raw, &v) != nil {
			continue
		}
		switch v := v.(type) {
		case string:
			if v != "" {
				return v
			}
		case float64, bool:
			return string(raw) // as it is written: 1e6 is not how an id looks
		}
	}
	return ""
}

// placeholderRE finds the {id} in the path of an operation.
var placeholderRE = regexp.MustCompile(`\{([^{}/]+)\}`)

// address is what to ask for: the path with the examples of the document in the places
// left open, and with the parameters the server insists on. filled is false when an open
// place remains, such as {itemId} in the path or in ?item={itemId}.
func (d openAPIDoc) address(o apiOp) (path string, filled bool) {
	values, query, open := map[string]string{}, url.Values{}, []string(nil)
	for _, p := range slices.Concat(o.shared, o.op.Parameters) {
		if name := p.Ref[strings.LastIndexByte(p.Ref, '/')+1:]; name != "" {
			var ok bool
			if p, ok = d.Components.Parameters[name]; !ok {
				p = d.Parameters[name]
			}
		}
		switch v := p.value(); {
		case v == "" && p.In == "query" && p.Required:
			open = append(open, url.QueryEscape(p.Name)+"={"+p.Name+"}")
		case v == "":
		case p.In == "path":
			values[p.Name] = v
		case p.In == "query" && p.Required:
			query.Set(p.Name, v)
		}
	}
	filled = len(open) == 0
	path = placeholderRE.ReplaceAllStringFunc(o.path, func(open string) string {
		if v := values[open[1:len(open)-1]]; v != "" {
			return url.PathEscape(v)
		}
		filled = false
		return open
	})
	if len(query) > 0 {
		open = append([]string{query.Encode()}, open...)
	}
	if len(open) > 0 {
		path += "?" + strings.Join(open, "&")
	}
	return path, filled
}
