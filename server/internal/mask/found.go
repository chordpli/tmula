package mask

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Found is a secret in a request, or in what a server says about one.
type Found struct {
	Name  string // the field or parameter that holds it; "" if it stands there without one
	Value string // the secret itself, which may be only a part of what the field holds
	// From and To are where the value of the field stands.
	From, To int
	quotes   bool // the value is JSON, and what comes in its place has to be, too
}

// InBody finds what is secret in a request body, which is JSON or a form, and in what
// their fields hold in turn: a GraphQL query, or JSON once more. ok is false for any other
// body, because nobody knows what is in that.
func InBody(body string) (found []Found, ok bool) {
	text := strings.TrimSpace(body)
	if (strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")) && json.Valid([]byte(text)) {
		w := walk{text: body, json: json.NewDecoder(strings.NewReader(body))}
		w.json.UseNumber()
		w.value("", false)
		return w.found, true
	}
	if name, _, form := strings.Cut(text, "="); form && !strings.ContainsAny(name, " \t\n<{\"") {
		return InQuery(body), true
	}
	return nil, false
}

// InQuery finds what is secret in a form, or in the query of an address.
func InQuery(query string) []Found {
	var found []Found
	for from, end := 0, 0; from < len(query); from = end + 1 {
		end = len(query)
		if next := strings.IndexAny(query[from:], "&;"); next >= 0 {
			end = from + next
		}
		raw, value, _ := strings.Cut(query[from:end], "=")
		name := unescaped(raw)
		if isToken(name) { // /verify?eyJ…
			found = append(found, Found{Value: name, From: from, To: from + len(raw)})
			continue
		}
		for _, secret := range secretsOf(name, unescaped(value)) {
			found = append(found, Found{Name: name, Value: secret, From: end - len(value), To: end})
		}
	}
	return found
}

// secretsOf returns what is secret in the value of a field: all of it, or some of what it
// holds in turn.
func secretsOf(name, value string) []string {
	if value == "" || Reference(value) {
		return nil
	}
	if Secret(name, value) && !invented(name, value) {
		return []string{value}
	}
	found, ok := InBody(value)
	if !ok {
		found = InText(value)
	}
	var out []string
	for _, f := range found {
		// In GraphQL, password: String! tells what it is, and password: $new where to find
		// it. The value itself has quotes.
		if ok || !strings.HasSuffix(strings.TrimRight(value[:f.From], " \t"), ":") {
			out = append(out, f.Value)
		}
	}
	return out
}

// invented reports whether a field is only about a person, and about none that exists:
// "email": "{{.visitor}}@example.com".
func invented(name, value string) bool {
	rest := strings.NewReplacer("email", " ", "phone", " ").Replace(strings.ToLower(name))
	return strings.Contains(value, "{{") && !Sensitive(rest)
}

// walk goes through valid JSON and remembers where things stand.
type walk struct {
	text  string
	json  *json.Decoder
	found []Found
}

// value reads the next value, that of a field called name, and returns what it is and where
// it begins if it is text or a number. secret says that it is one whatever it is called.
func (w *walk) value(name string, secret bool) (text string, from int) {
	from = int(w.json.InputOffset())
	from += strings.IndexFunc(w.text[from:], func(r rune) bool { return !strings.ContainsRune(" \t\r\n:,", r) })
	token, _ := w.json.Token()
	switch t := token.(type) {
	case string:
		text = t
	case json.Number:
		text = t.String()
	case json.Delim:
		w.list(name, from, t == '{', secret)
		return "", from
	}
	secrets := secretsOf(name, text)
	if secret && text != "" && !Reference(text) {
		secrets = []string{text}
	}
	for _, value := range secrets {
		w.add(name, value, from)
	}
	return text, from
}

func (w *walk) add(name, value string, from int) {
	w.found = append(w.found, Found{name, value, from, int(w.json.InputOffset()), true})
}

// list reads what is in an object or an array that begins at from.
func (w *walk) list(name string, from int, object, secret bool) {
	whole := !secret && Sensitive(name) // "card": {"number": …}
	secret = secret || whole
	first, about := len(w.found), ""
	for w.json.More() {
		field := name
		if object {
			key, _ := w.json.Token()
			field, _ = key.(string)
		}
		before := len(w.found)
		text, at := w.value(field, secret)
		switch strings.ToLower(field) {
		case "name", "key", "field":
			about = text
		case "value":
			// {"name": "password", "value": "…"}
			if object && text != "" && before == len(w.found) && Sensitive(about) && !Reference(text) {
				w.add(field, text, at)
			}
		}
	}
	_, _ = w.json.Token() // the end of it
	if whole {
		for i := first; i < len(w.found); i++ {
			w.found[i].Name, w.found[i].From, w.found[i].To = name, from, int(w.json.InputOffset())
		}
	}
}

// Without returns the body, or the query, with *** in the place of what was found in it.
func Without(body string, found []Found) string {
	found = slices.Clone(found)
	slices.SortStableFunc(found, func(a, b Found) int { return b.From - a.From })
	for i, f := range found {
		if i > 0 && f.From == found[i-1].From {
			continue // two secrets in one field
		}
		hidden := Hidden
		if f.quotes {
			hidden = `"` + Hidden + `"`
		}
		body = body[:f.From] + hidden + body[f.To:]
	}
	return body
}

// reference matches "{{.token}}" and "Bearer {{.token}}", which give nothing away. In a
// value like "session=9f3a; cart={{.visitor}}" somebody has written a secret next to it.
var reference = regexp.MustCompile(`^(?:(?i:bearer|basic|token) )?(?:\{\{[^{}]*\}\})+$`)

// Reference reports whether a value only names what stands there when it is sent.
func Reference(value string) bool { return reference.MatchString(strings.TrimSpace(value)) }

// IsName reports whether a word is itself the name of a secret. "Wrong password" is what a
// server says, even if the password is "password".
func IsName(word string) bool {
	word = strings.ToLower(word)
	return slices.Contains(secretParts, word) || secretWords[word]
}

// field matches how a value is introduced: "name": , name= , name:value and, in Ruby,
// name=> , also within a string that is quoted itself.
var field = regexp.MustCompile(`([\p{L}_][\p{L}\p{N}_.\-]*)(?:\\*["']\s*(?:=>|[:=])\s*|\s*=>?\s*|:\s*)`)

// InText finds what follows the name of a secret in a text, such as the message of a server
// that shows what it was sent. "Password: must be longer" is a sentence, and "password": 1234
// is JSON.
func InText(text string) []Found {
	var found []Found
	end := 0
	for _, at := range field.FindAllStringSubmatchIndex(text, -1) {
		name, sign, rest := text[at[2]:at[3]], text[at[3]:at[1]], text[at[1]:]
		from, to := quoted(rest)
		sentence := from == 0 && strings.HasSuffix(sign, " ") && strings.Contains(sign, ":") && !(sign[0] != ':' && isDigit(rest))
		// {"password": ["must be longer"]} has something to say about it.
		opens := rest[from:to] == "[" || rest[from:to] == "{"
		if at[0] < end || sentence || opens || from == to || !Sensitive(name) {
			continue
		}
		end = at[1] + to
		found = append(found, Found{Name: name, Value: rest[from:to], From: at[1] + from, To: end})
	}
	return found
}

func isDigit(text string) bool { return text != "" && text[0] >= '0' && text[0] <= '9' }

// quoted tells where the value stands that a text begins with. In a string that is quoted
// itself, the quotes around it have a backslash, and one within the value has three.
func quoted(text string) (from, to int) {
	slashes := len(text) - len(strings.TrimLeft(text, `\`))
	if slashes == len(text) || text[slashes] != '"' && text[slashes] != '\'' {
		if to = strings.IndexAny(text, " \t\r\n\"'&,;}]"); to < 0 {
			to = len(text)
		}
		return 0, to
	}
	from = slashes + 1
	for i, run := from, 0; i < len(text); i++ {
		if text[i] == '\\' {
			run++
			continue
		}
		if text[i] == text[slashes] && run%(2*from) == slashes {
			return from, i - slashes
		}
		run = 0
	}
	return from, len(text)
}
