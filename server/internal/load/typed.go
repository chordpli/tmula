package load

import (
	"regexp"
	"strings"
)

// asRead is the name under which a visit keeps how a value stood in the answer it came from
// if that was no text: 5, true, null or {"id":5}. No template asks for a name with a space.
func asRead(name string) string { return name + " as read" }

// placeRE finds a JSON text that is nothing but the place of a value: "{{.itemId}}".
var placeRE = regexp.MustCompile(`"\{\{-?\s*\.([\pL_][\pL\pN_]*)\s*-?\}\}"`)

// keepTypes takes the quotes off the places of values that had none in the answer they came
// from: a server that hands out {"id":5} refuses {"itemId":"5"}. In YAML the quotes have to
// be there, or the braces would mean something else.
func keepTypes(payload string, vars map[string]string) string {
	const blank = " \t\r\n"
	doc := strings.TrimLeft(payload, blank)
	if !strings.Contains(doc, `"{{`) || doc[0] != '[' && (doc[0] != '{' || strings.HasPrefix(doc, "{{")) {
		return payload
	}
	var out strings.Builder
	done := 0
	for _, at := range placeRE.FindAllStringSubmatchIndex(payload, -1) {
		name := payload[at[2]:at[3]]
		read, ok := vars[asRead(name)]
		// A later step can have put a text in its place.
		if !ok || read != vars[name] && !(read == "null" && vars[name] == "") {
			continue
		}
		before, after := strings.TrimRight(payload[:at[0]], blank), strings.TrimLeft(payload[at[1]:], blank)
		if !strings.ContainsAny(before[max(len(before)-1, 0):], ":,[") || strings.HasPrefix(after, ":") {
			continue // part of a longer text, or the name of a field
		}
		out.WriteString(payload[done:at[0]] + `{{index . "` + asRead(name) + `"}}`)
		done = at[1]
	}
	return out.String() + payload[done:]
}
