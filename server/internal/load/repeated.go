package load

import (
	"encoding/base64"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/chordpli/tmula/server/internal/mask"
)

// A server that refuses a request likes to repeat what it was sent, and calls it "input",
// "value" or "rejectedValue". Its name doesn't give a password away there. But we know what
// we have sent.

const (
	// leastSecret is how long a secret has to be for us to look for it. A shorter one is in
	// too many words that have nothing to do with it.
	leastSecret = 4
	// looseSecret is how long it has to be to be found within a word.
	looseSecret = 6
)

// secretsIn lists the secrets that went out with a request, the longest first.
func secretsIn(r RenderedRequest) []string {
	var out []string
	add := func(value string) {
		if len(value) >= leastSecret && !mask.IsName(value) && !mask.IsPerson(value) && !slices.Contains(out, value) {
			out = append(out, value)
		}
	}
	cookies := func(all []*http.Cookie) {
		for _, c := range all {
			if mask.Secret(c.Name, c.Value) {
				add(c.Value)
			}
		}
	}
	for name, value := range r.vars { // whatever the field is called that a {{.token}} went into
		if mask.Secret(name, value) {
			add(value)
		}
	}
	for name, value := range r.Headers {
		if !mask.Secret(name, value) {
			continue
		}
		add(value)
		scheme, token, _ := strings.Cut(value, " ")
		add(token)
		if login, err := base64.StdEncoding.DecodeString(token); err == nil && strings.EqualFold(scheme, "Basic") {
			_, password, _ := strings.Cut(string(login), ":")
			add(password)
		}
		if all, err := http.ParseCookie(value); err == nil && strings.EqualFold(name, "Cookie") {
			cookies(all)
		}
	}
	if u, err := url.Parse(r.URL); err == nil {
		for _, f := range mask.InQuery(u.RawQuery) {
			add(f.Value)
		}
		if r.Jar != nil {
			cookies(r.Jar.Cookies(u))
		}
	}
	found, ok := mask.InBody(string(r.Body))
	if !ok {
		found = mask.InText(string(r.Body))
	}
	for _, f := range found {
		add(f.Value)
	}
	slices.SortFunc(out, func(a, b string) int { return len(b) - len(a) })
	return out
}

// withoutRepeated cuts the secrets out of what a server says, however it has written them:
// the way they were sent, as JSON, as HTML or as a part of an address. more says that the
// text goes on, so that the beginning of a secret at its end is one, too.
func withoutRepeated(text string, secrets []string, more bool) string {
	var cuts [][2]int
	s := spelling{text, make([]int, len(text)+1)}
	for i := range s.at {
		s.at[i] = i
	}
	for layers := 0; layers < 3 && len(secrets) > 0; layers++ {
		for _, secret := range secrets {
			for from := 0; ; {
				i := strings.Index(s.text[from:], secret)
				if i < 0 {
					break
				}
				i, from = from+i, from+i+len(secret)
				if len(secret) >= looseSecret || !withinWord(s.text, i, from) {
					cuts = append(cuts, [2]int{s.at[i], s.at[from]})
				}
			}
			for n := min(len(secret)-1, len(s.text)); more && n >= leastSecret; n-- {
				if strings.HasSuffix(s.text, secret[:n]) {
					cuts = append(cuts, [2]int{s.at[len(s.text)-n], len(text)})
					break
				}
			}
		}
		plainer := s.plainer()
		if plainer.text == s.text {
			break
		}
		s = plainer
	}
	slices.SortFunc(cuts, func(a, b [2]int) int { return a[0] - b[0] })
	var out strings.Builder
	at := 0
	for _, cut := range cuts {
		if cut[0] >= at {
			out.WriteString(text[at:cut[0]] + "…")
		}
		at = max(at, cut[1])
	}
	return out.String() + text[at:]
}

// withinWord reports whether a part of a text belongs to a longer word.
func withinWord(text string, from, to int) bool {
	before, _ := utf8.DecodeLastRuneInString(text[:from])
	after, _ := utf8.DecodeRuneInString(text[to:])
	part := func(r rune) bool { return r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsDigit(r)) }
	return part(before) || part(after)
}

// spelling is a text with some of its escapes undone, and at which byte of the original each
// of its bytes began.
type spelling struct {
	text string
	at   []int // one more than bytes: the end
}

// plainer undoes one layer of escapes.
func (s spelling) plainer() spelling {
	var text strings.Builder
	at := make([]int, 0, len(s.at))
	for i := 0; i < len(s.text); {
		char, n := unescape(s.text[i:])
		if n == 0 {
			char, n = s.text[i:i+1], 1
		}
		text.WriteString(char)
		for range len(char) {
			at = append(at, s.at[i])
		}
		i += n
	}
	return spelling{text.String(), append(at, s.at[len(s.text)])}
}

// unescape reads the escape that a text begins with, of JSON, HTML or an address, and
// returns what it stands for and how long it is. That is 0 if there is none.
func unescape(text string) (char string, n int) {
	switch {
	case len(text) >= 6 && text[:2] == `\u`:
		return unescapeUnicode(text)
	case len(text) >= 2 && text[0] == '\\':
		if i := strings.IndexByte(`"'\/ntr`, text[1]); i >= 0 {
			return "\"'\\/\n\t\r"[i : i+1], 2
		}
	case len(text) >= 3 && text[0] == '%':
		if b, err := strconv.ParseUint(text[1:3], 16, 8); err == nil {
			return string([]byte{byte(b)}), 3
		}
	case text[0] == '&':
		if end := strings.IndexByte(text[:min(len(text), 12)], ';'); end > 0 {
			if plain := html.UnescapeString(text[:end+1]); plain != text[:end+1] {
				return plain, end + 1
			}
		}
	}
	return "", 0
}

// unescapeUnicode does so for \uc11c. What doesn't fit into four digits takes two of them.
func unescapeUnicode(text string) (char string, n int) {
	at := unicodeEscape.FindStringIndex(text)
	if at == nil || at[0] > 0 {
		return "", 0
	}
	var units []uint16
	for _, digits := range strings.Split(strings.ReplaceAll(text[:at[1]], `\`, ""), "u")[1:] {
		unit, _ := strconv.ParseUint(digits, 16, 16)
		units = append(units, uint16(unit))
	}
	return string(utf16.Decode(units)), at[1]
}

// unicodeEscape matches \uc11c and pairs such as \ud83d\ude00. In JSON within JSON they have
// more than one backslash.
var unicodeEscape = regexp.MustCompile(`\\+u[dD][89abAB][0-9a-fA-F]{2}\\+u[dD][c-fC-F][0-9a-fA-F]{2}|\\+u[0-9a-fA-F]{4}`)

// readable writes the letters that a server has escaped, as many do with everything beyond
// ASCII, the way people read them. A quote stays as it is, or the JSON around it would break.
func readable(text string) string {
	return unicodeEscape.ReplaceAllStringFunc(text, func(escape string) string {
		char, _ := unescapeUnicode(escape)
		if strings.ContainsAny(char, `"\`) || strings.ContainsFunc(char, unicode.IsControl) {
			return escape
		}
		return char
	})
}
