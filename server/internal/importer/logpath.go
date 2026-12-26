package importer

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/chordpli/tmula/server/internal/mask"
)

// cleanTarget turns what a visitor asked for into a path that a test can ask for:
// without host and fragment, without credentials, and with everything encoded that
// would break a request line or read as a template ("{{"). queryAt is where the
// query begins, or the length when there is none. ok is false for what is no path,
// such as the "*" of OPTIONS.
func cleanTarget(target string) (clean string, queryAt int, ok bool) {
	if i := strings.Index(target, "://"); i > 0 && !strings.ContainsAny(target[:i], "/?#") {
		target = target[i+3:]
		if i = strings.IndexAny(target, "/?#"); i < 0 {
			target = "/"
		} else if target = target[i:]; target[0] != '/' {
			target = "/" + target
		}
	}
	if !strings.HasPrefix(target, "/") {
		return "", 0, false
	}
	target, _, _ = strings.Cut(target, "#")
	path, query, _ := strings.Cut(target, "?")
	for strings.Contains(path, "//") {
		path = strings.ReplaceAll(path, "//", "/")
	}
	path = escape(withoutSecretParams(path))
	query = strings.ReplaceAll(escape(withoutSecrets(query)), "://", "%3A//")
	if query == "" {
		return path, len(path), true
	}
	return path + "?" + query, len(path), true
}

// escape percent-encodes the bytes a request line cannot carry. What is encoded
// already stays as it is.
func escape(s string) string {
	i := 0
	for i < len(s) && isPlain(s, i) {
		i++
	}
	if i == len(s) {
		return s
	}
	var b strings.Builder
	b.WriteString(s[:i])
	for ; i < len(s); i++ {
		if isPlain(s, i) {
			b.WriteByte(s[i])
		} else {
			fmt.Fprintf(&b, "%%%02X", s[i])
		}
	}
	return b.String()
}

func isPlain(s string, i int) bool {
	c := s[i]
	if c == '%' {
		return i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2])
	}
	return c > ' ' && c < 0x7f && strings.IndexByte("\"<>\\^`{|}", c) < 0
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'f'
}

// withoutSecretParams drops what opens a door from the parameters inside of a path, such as
// the ";jsessionid=…" Java servers put there for browsers without cookies.
func withoutSecretParams(path string) string {
	if strings.IndexByte(path, ';') < 0 {
		return path
	}
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if name, params, ok := strings.Cut(seg, ";"); ok {
			if params = withoutSecrets(params); params != "" {
				name += ";" + params
			}
			segs[i] = name
		}
	}
	return strings.Join(segs, "/")
}

// clickIDs are different for every click on an ad. With them no path would be seen twice.
var clickIDs = words(`gclid gbraid wbraid dclid fbclid msclkid ttclid twclid yclid igshid mc_eid _ga _gl`)

// withoutSecrets drops the query parameters that carry credentials or tell who somebody
// is, or only identify one click.
func withoutSecrets(query string) string {
	if query == "" {
		return ""
	}
	return mask.Params(query, func(param string) (string, bool) {
		name, value, _ := strings.Cut(param, "=")
		// What stands there without a name is a value, too: /unsubscribe?kim@corp.example.
		name, value = unescaped(name), unescaped(value)
		return param, !clickIDs[name] && !mask.Secret(name, value) && !isOpaque(value) && !namesSomebody(value) && !isOpaque(name) && !namesSomebody(name)
	})
}

func unescaped(s string) string {
	if plain, err := url.QueryUnescape(s); err == nil {
		return plain
	}
	return s
}

// namesSomebody reports whether a value has an e-mail address or a phone number in it.
func namesSomebody(value string) bool {
	return len(value) > 5 && mask.People(value) != value
}

// Somebody stands for the people in the addresses of a log. A test must not ask for real
// customers, and a scenario file must not tell who they are.
const (
	Somebody       = "someone@example.com"
	SomebodysPhone = "010-0000-0000"
)

// withoutPeople puts Somebody in the place of everybody a path names.
func withoutPeople(target string) string {
	path, query, asked := strings.Cut(target, "?")
	if !strings.ContainsAny(path, "@%0123456789") {
		return target
	}
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if plain, err := url.PathUnescape(seg); err == nil && namesSomebody(plain) {
			segs[i] = Somebody
			if !strings.Contains(plain, "@") {
				segs[i] = SomebodysPhone
			}
		}
	}
	path = strings.Join(segs, "/")
	if asked {
		path += "?" + query
	}
	return path
}

// isOpaque reports whether a value is a long random string that is no ordinary id:
// a signed token under a name of its own. Ids of that length are written in hex.
func isOpaque(value string) bool {
	if len(value) < 40 {
		return false
	}
	t := traitsOf(value)
	return isJWT(value) || t.random() && !t.hex
}

// isJWT recognizes a JSON web token: it begins with an encoded {" wherever it is.
func isJWT(s string) bool { return len(s) > 40 && strings.HasPrefix(s, "eyJ") }

// traits describe how a path segment is written.
type traits struct {
	letters, lower, digits int
	digitRun               int // longest run of digits
	seps                   int // "-", "_", "." and "~"
	parts                  int // runs of letters or of digits; a capital begins a new one, as in camelCase
	switches               int // places where a letter meets a digit
	words                  int // parts between separators that are written like a word
	text                   bool
	hex                    bool // nothing but hex digits
}

func traitsOf(s string) traits {
	t := traits{hex: true}
	run, wordLen := 0, 0 // wordLen < 0: the part has something no word has
	endWord := func() {
		if wordLen >= 3 {
			t.words++
		}
		wordLen = 0
	}
	var last rune // 'a', 'A' or '0' for the kind of the previous character, 0 for others
	for _, r := range s {
		if r >= utf8.RuneSelf && unicode.IsMark(r) {
			continue // the accent of the letter before it
		}
		kind := rune(0)
		switch {
		case r >= '0' && r <= '9':
			kind = '0'
			t.digits++
			if run++; run > t.digitRun {
				t.digitRun = run
			}
		case r >= 'a' && r <= 'z':
			kind = 'a'
			t.letters++
			t.lower++
		case r >= 'A' && r <= 'Z':
			kind = 'A'
			t.letters++
		case r >= utf8.RuneSelf && unicode.IsLetter(r): // a page can be called /결제
			kind = 'a'
			t.letters++
			t.lower++
		case r == '-' || r == '_' || r == '.' || r == '~':
			t.seps++
		case r == ':' || r == '=' || r == '$':
			// Punctuation that routes use too: /users:search.
		default:
			t.text = true
		}
		switch {
		case kind == 0:
			endWord()
		case kind == '0', kind == 'A' && last == 'a':
			wordLen = -1000
		default:
			wordLen++
		}
		if kind != '0' {
			run = 0
		}
		if kind == 0 || r > 'f' || r > 'F' && r < 'a' {
			t.hex = false
		}
		if kind != 0 {
			if kind != last && !(kind == 'a' && last == 'A') {
				t.parts++
			}
			if last != 0 && (kind == '0') != (last == '0') {
				t.switches++
			}
		}
		last = kind
	}
	endWord()
	return t
}

// random reports whether a string looks drawn by lot: letters and digits take turns
// far more often than in anything a person would name.
func (t traits) random() bool {
	n := t.letters + t.digits
	if n < 8 || t.digits < 2 {
		return false
	}
	return 10*n <= 17*t.parts || n >= 16 && t.switches >= 3
}

var (
	uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	dateRE = regexp.MustCompile(`^(19|20)\d\d[-_.](0?[1-9]|1[0-2])([-_.](0?[1-9]|[12]\d|3[01]))?$|^(0?[1-9]|[12]\d|3[01])[-_.](0?[1-9]|1[0-2])[-_.](19|20)\d\d$`)
	// versionRE matches v1 and v2beta1, which are part of an API's address.
	versionRE = regexp.MustCompile(`^[vV]\d{1,3}([._-]\d{1,3})*((alpha|beta|rc)\d*)?$`)
)

// valueName returns what stands in for a path segment that gives itself away as a
// value, or "" when it may be the name of a page. The placeholder of a random id
// carries its length, "{id:21}": it helps to recognize the ids beside it that
// happen to look like words.
func valueName(seg string) string {
	t := traitsOf(seg)
	switch {
	case t.letters > 0 && t.digits == 0 && !t.text && utf8.RuneCountInString(seg) < 50:
		return ""
	case len(seg) > 1 && seg[0] == '@':
		return "@{name}"
	case strings.IndexByte(seg, '@') > 0 && strings.IndexByte(seg, '.') > 0:
		return "{email}"
	case t.letters == 0 && t.digits > 0:
		if dateRE.MatchString(seg) {
			return "{date}"
		}
		return "{id}"
	case t.text:
		return "{name}"
	case uuidRE.MatchString(seg), t.hex && len(seg) >= 16:
		return "{id}"
	case versionRE.MatchString(seg):
		return ""
	case t.random():
		if t.words > 1 { // the title of an article with its id behind it
			return "{name}"
		}
		return fmt.Sprintf("{id:%d}", len(seg))
	case t.lower == 0 && t.letters > 0 && t.digits >= 3: // ORD-2024-0001
		return "{id}"
	case t.digitRun >= 5 && t.parts >= 3, t.letters >= 40: // red-shoes-81723, or the title of an article
		return "{name}"
	case t.digitRun >= 5, t.digits >= 4 && t.digits >= t.letters: // p81723, item-1234
		return "{id}"
	}
	return ""
}

// pageTypes are endings of pages. They say what a page is made with and stay in the
// pattern: /news/{name}.html. Behind programTypes there is a program, so the name in
// front is not a value: /product/list.do.
var (
	pageTypes    = words(`html htm xhtml shtml php asp aspx jsp jspx do action cgi json xml rss atom txt csv pdf ics amp`)
	programTypes = words(`.php .asp .aspx .jsp .jspx .do .action .cgi`)
)

func splitType(seg string) (stem, ending string) {
	if i := strings.LastIndexByte(seg, '.'); i > 0 && pageTypes[strings.ToLower(seg[i+1:])] {
		return seg[:i], seg[i:]
	}
	return seg, ""
}

// shapeOf replaces the parts of a path that give themselves away as values:
// /orders/57 becomes /orders/{id}. What only many examples can tell, such as the
// names of products, is left to the tree of all paths. once reports a link that
// carries a one-time token; it opens nothing on another server and has no business
// in a scenario file.
func shapeOf(path string) (segs []string, once bool) {
	path = strings.Trim(path, "/")
	if path == "" {
		return nil, false
	}
	segs = strings.Split(path, "/")
	before := ""
	for i, raw := range segs {
		seg := raw
		if strings.IndexByte(seg, '%') >= 0 {
			if plain, err := url.PathUnescape(seg); err == nil {
				seg = plain
			}
		}
		stem, ending := splitType(seg)
		if name := valueName(stem); name != "" {
			segs[i] = name + ending
			once = once || isJWT(stem) || mask.OneTime(before, stem)
			if m := i - 1; i > 0 && isMonth(seg) && isYear(before) {
				segs[m], segs[i] = "{year}", "{month}"
			} else if i > 1 && segs[m] == "{month}" && len(seg) == 2 {
				segs[i] = "{day}"
			}
		} else {
			segs[i] = mask.Readable(raw)
		}
		before = seg
	}
	return segs, once
}

func isYear(s string) bool {
	return len(s) == 4 && (s[:2] == "19" || s[:2] == "20") && traitsOf(s).digits == 4
}

func isMonth(s string) bool {
	return len(s) == 2 && s >= "01" && s <= "12"
}
