package load

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/mask"
)

// ExtractVariables reads JSON response fields into template variables. Paths are
// dot-separated object keys with numeric array indexes, e.g. "items.0.id" or
// "$.cart.id". What was no text is there a second time, see asRead.
func ExtractVariables(body []byte, spec map[string]string) (map[string]string, error) {
	if len(spec) == 0 {
		return nil, nil
	}
	names := slices.Sorted(maps.Keys(spec))
	var root any
	doc := json.NewDecoder(bytes.NewReader(body))
	doc.UseNumber() // an id of 19 digits does not fit into a float64
	if doc.Decode(&root) != nil || doc.More() {
		return nil, domain.Tell(
			fmt.Sprintf("the answer is no JSON, so there is no %s in it", spec[names[0]]),
			fmt.Sprintf("응답이 JSON이 아니라서 %s 값을 꺼낼 수 없어요", spec[names[0]]))
	}
	out := make(map[string]string, len(spec))
	var en, ko []string // what is missing, all of it: a file is corrected once
	for _, name := range names {
		value, err := lookupJSONPath(root, spec[name])
		if err != nil {
			en = append(en, fmt.Sprintf("no %s (for %s)", spec[name], name))
			ko = append(ko, fmt.Sprintf("%s(%s에 쓸 값)", spec[name], name))
			continue
		}
		name = strings.TrimSpace(name)
		text, ok := value.(string)
		if !ok {
			data, _ := json.Marshal(value) // it has just been read from JSON
			text = string(data)
			out[asRead(name)] = text
			if value == nil {
				text = ""
			}
		}
		out[name] = text
	}
	if len(en) > 0 {
		has := strings.Join(fieldNames(root), ", ")
		return out, domain.Tell(
			fmt.Sprintf("the answer has %s, but: %s", strings.Join(en, " and "), has),
			fmt.Sprintf("응답에 없는 값이 있어요: %s. 응답에 있는 것: %s", strings.Join(ko, ", "), has))
	}
	return out, nil
}

// inList reports whether a path takes one item out of a list, as items.0.id does.
func inList(path string) bool { return slices.ContainsFunc(strings.Split(path, "."), isIndex) }

func isIndex(part string) bool {
	_, err := strconv.Atoi(part)
	return err == nil
}

// shows reports whether an answer calls somebody by name next to what a path takes out of
// it: in the same item, if that is one of a list, or else anywhere.
func shows(body []byte, path, name string) bool {
	return name != "" && holds(itemOf(body, path), strings.ToLower(name)) // some servers keep addresses in lower case
}

// showsID does the same with the id of somebody. The accounts of a run may be 11, 12 and 13, and one
// of those is the age or the points of whoever comes first. So it has to be what the path takes
// out, or to stand where the id of a person does, or under a name by which it was asked for: that is
// ownerId after ?ownerId=11. Without the question, the owner may be one of 34 salespeople.
func showsID(body []byte, path, id string, asked ...string) bool {
	taken, err := ExtractVariables(body, map[string]string{"id": path})
	return id != "" && (err == nil && taken["id"] == id || holdsID(itemOf(body, path), "", false, false, id, asked))
}

// askedBy lists the names under which a request looks for the visitor's id, without capitals and
// hyphens. Anything may have an "id", so that says nothing in the answer.
func askedBy(t domain.APITemplate) []string {
	_, query, _ := strings.Cut(filled(t.Path, subjectIn, markOwn), "?")
	var out []string
	for _, s := range slices.Concat(inForm(marked(query)), inText(marked(filled(t.PayloadTemplate, subjectIn, markOwn)))) {
		if own := mask.Words(s.field); s.value == markOwn && !allOf(own, idEnds, nil) {
			out = append(out, strings.Join(own, ""))
		}
	}
	return out
}

// holdsID looks for the id of a person under a name that says so: "memberNo": 11, "user": {"id": 11}.
// It is inPerson when the names above are about one, and named when this one is. "members": 11 is how
// many there are, and "members": [11, 12] are others.
func holdsID(value any, above string, inPerson, named bool, id string, asked []string) bool {
	switch v := value.(type) {
	case string:
		return named && v == id
	case json.Number:
		return named && v.String() == id
	case map[string]any:
		for key, v := range v {
			own := wordsIn(key)
			name := strings.Join(mask.Words(key), "")
			is := slices.Contains(asked, name) || slices.Contains(asked, above+name) // "owner": {"id": 11}
			who := is || anyOf(own, whoWords) || anyOf(own, idWords)
			other := !is && slices.ContainsFunc(own, func(word string) bool {
				one := strings.TrimSuffix(word, "s")
				return !whoWords[word] && !idWords[word] && !idEnds[word] || one != word && whoWords[one]
			})
			if holdsID(v, name, who && !other, (who || inPerson) && !other, id, asked) {
				return true
			}
		}
	}
	return false
}

// itemOf is what an answer has around the value that a path takes out of it.
func itemOf(body []byte, path string) any {
	parts := strings.Split(path, ".")
	for len(parts) > 0 && !isIndex(parts[len(parts)-1]) {
		parts = parts[:len(parts)-1]
	}
	var root any
	doc := json.NewDecoder(bytes.NewReader(body))
	doc.UseNumber()
	if doc.Decode(&root) != nil {
		return nil
	}
	item, _ := lookupJSONPath(root, strings.Join(parts, "."))
	return item
}

// holds looks for a name in all the texts of an answer.
func holds(value any, name string) bool {
	switch v := value.(type) {
	case string:
		return strings.Contains(strings.ToLower(v), name)
	case []any:
		return slices.ContainsFunc(v, func(v any) bool { return holds(v, name) })
	case map[string]any:
		for _, v := range v {
			if holds(v, name) {
				return true
			}
		}
	}
	return false
}

func lookupJSONPath(root any, rawPath string) (any, error) {
	path := strings.TrimSpace(rawPath)
	if path == "" || path == "$" {
		return root, nil
	}
	path = strings.TrimPrefix(path, "$.")
	path = strings.TrimPrefix(path, ".")
	if path == "" {
		return root, nil
	}

	cur := root
	for _, part := range strings.Split(path, ".") {
		if part == "" {
			return nil, fmt.Errorf("empty path segment")
		}
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[part]
			if !ok {
				return nil, fmt.Errorf("missing key %q", part)
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil {
				return nil, fmt.Errorf("array index %q is not numeric", part)
			}
			if i < 0 || i >= len(node) {
				return nil, fmt.Errorf("array index %d out of range", i)
			}
			cur = node[i]
		default:
			return nil, fmt.Errorf("cannot descend into %T at %q", cur, part)
		}
	}
	return cur, nil
}
