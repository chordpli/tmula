// Package mask knows what nobody should see who is handed a result or a file: a password,
// a token, whom a request was about. When in doubt it hides, because a value hidden for no
// reason does less harm than one that leaks.
package mask

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Hidden stands in the place of a value that was taken out.
const Hidden = "***"

// secretParts give a name away wherever they stand in it: userToken, billing_email.
var secretParts = strings.Fields(`password passwd passphrase secret token authorization apikey api_key jwt session credential
	private signature cookie bearer email phone 비밀번호 암호`)

var (
	// secretWords do so only as words of their own: "pin" is in shipping, too, and "card"
	// in discard.
	secretWords = set(`pin card cvv cvc ssn otp totp key salt iban dob pw pwd pass passcode sig sign hmac hash checksum digest
		auth oauth sess sid phpsessid nonce csrf xsrf assertion samlresponse accesskey appkey authkey authcode accesscode`)
	// openWords say that a "code" is no secret: country_code, promoCode.
	openWords = set(`order group product item color size country currency lang language locale region state zip postal post
		area promo coupon discount voucher campaign source error status sku bar qr airport iso`)
	// onceWords come before a secret in links that are sent by mail or chat.
	onceWords = set(`reset resetpassword passwordreset verify verification verifyemail emailverification confirm confirmation
		confirmemail activate activation invite invites invitation invitations token tokens magic magiclink unsubscribe
		webhook webhooks hooks`)
	// passwordParts and passwordWords are what a password goes by.
	passwordParts = strings.Fields(`password passwd passphrase secret 비밀번호 암호`)
	passwordWords = set(`pw pwd pass passcode pin`)
)

func set(list string) map[string]bool {
	out := make(map[string]bool)
	for _, word := range strings.Fields(list) {
		out[word] = true
	}
	return out
}

// Sensitive reports whether a name, of a field, a header or a parameter, stands for a
// value that is kept out of results, files and logs.
func Sensitive(name string) bool {
	lower := strings.ToLower(name)
	if slices.ContainsFunc(secretParts, func(part string) bool { return strings.Contains(lower, part) }) {
		return true
	}
	words := Words(name)
	code, open := false, false
	for _, word := range append(words, strings.Join(words, "")) { // SAMLResponse is one of them as a whole
		if secretWords[word] || endsInPw(word) {
			return true
		}
		code, open = code || word == "code", open || openWords[word]
	}
	return code && !open
}

// IsPassword reports whether a field holds what somebody proves with who they are. It never
// says who that is, as an e-mail address does.
func IsPassword(name string) bool {
	lower := strings.ToLower(name)
	return slices.ContainsFunc(passwordParts, func(part string) bool { return strings.Contains(lower, part) }) ||
		slices.ContainsFunc(Words(name), func(word string) bool { return passwordWords[word] || endsInPw(word) })
}

// endsInPw reports whether a word is that of a password in short: userpw, loginpwd.
func endsInPw(word string) bool {
	return strings.HasSuffix(word, "pw") || strings.HasSuffix(word, "pwd")
}

// Secret is Sensitive for a parameter whose value is known, too. It opens a door under any
// name if it looks like a token. And a "ticket" is what single sign-on puts into an address,
// unless it is a number: some sites sell them.
func Secret(name, value string) bool {
	number := !strings.ContainsFunc(value, func(r rune) bool { return !unicode.IsDigit(r) })
	return Sensitive(name) || isToken(value) || strings.EqualFold(name, "ticket") && !number
}

// Words splits a name into its words in lower case, at separators and at capitals:
// accessToken, access_token and access-token are the same two.
func Words(name string) []string {
	var out []string
	from := 0
	flush := func(to int) {
		if to > from {
			out = append(out, strings.ToLower(name[from:to]))
		}
	}
	for i, r := range name {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush(i)
			from = i + len(string(r))
		case i > from && unicode.IsUpper(r) && !isUpperAt(name, i-1), // aB
			i > from && unicode.IsUpper(r) && isLowerAt(name, i+1): // ABc
			flush(i)
			from = i
		}
	}
	flush(len(name))
	return out
}

func isUpperAt(s string, i int) bool { return i >= 0 && i < len(s) && s[i] >= 'A' && s[i] <= 'Z' }
func isLowerAt(s string, i int) bool { return i >= 0 && i < len(s) && s[i] >= 'a' && s[i] <= 'z' }

var (
	// email matches kim%40corp.example, too, as it stands in an address.
	email = regexp.MustCompile(`[^\s"'<>()\[\]{},;:/?&=]+(?:@|%40)[^\s"'<>()\[\]{},;:/?&=]+\.[A-Za-z]{2,}`)
	// phone matches numbers with a country code, and how they are written in Korea and in
	// America: 01012345678, 02-123-4567, 555-123-4567.
	phone = regexp.MustCompile(`\+\d{1,3}(?:[-. ]?\(?\d{1,4}\)?){2,4}[-. ]?\d{2,4}\b|\b01[016-9][-. ]?\d{3,4}[-. ]?\d{4}\b|\b(?:0\d{1,2}-\d{3,4}|\d{3}-\d{3})-\d{4}\b`)
)

// People replaces the e-mail addresses and phone numbers in a text by what they are.
func People(text string) string {
	if strings.Contains(text, "@") || strings.Contains(text, "%40") { // searching a long text takes a while
		text = email.ReplaceAllString(text, "{email}")
	}
	return phone.ReplaceAllString(text, "{phone}")
}

// IsPerson reports whether a text is an e-mail address or a phone number and nothing else.
func IsPerson(text string) bool {
	if len(text) > 254 { // no address is longer than that, but a token is
		return false
	}
	clean := People(text)
	return clean == "{email}" || clean == "{phone}"
}

// OneTime reports whether a value that follows the given part of an address opens
// something for a single person: /reset-password/Zx81….
func OneTime(before, value string) bool {
	letters := strings.ContainsFunc(value, unicode.IsLetter)
	return onceWords[strings.Join(Words(before), "")] && len(value) >= 16 && letters && strings.ContainsAny(value, "0123456789")
}

// Opens reports whether a part of an address opens something to whoever has it: a token, or
// what follows /reset-password. A blank that is filled in later, as in /verify/{{.token}},
// opens nothing.
func Opens(before, part string) bool {
	part = unescapedPart(part)
	return !strings.Contains(part, "{{") && (isToken(part) || OneTime(before, part))
}

// Address is what a request asked for without what gives a person or a login away:
// /users/{email}/orders?token=***. It is for names and results, which people read and pass
// on; nobody can ask for it.
func Address(target string) string {
	path, query, asked := strings.Cut(target, "?")
	segs := strings.Split(path, "/")
	before := ""
	for i, seg := range segs {
		seg = unescapedPart(seg)
		if clean := People(seg); clean != seg {
			segs[i] = clean
		} else if Opens(before, seg) {
			segs[i] = "{token}"
		} else {
			segs[i] = Params(Readable(segs[i]), hideValue)
		}
		before = seg
	}
	path = strings.Join(segs, "/")
	if !asked {
		return path
	}
	return path + "?" + Params(query, hideValue)
}

func hideValue(param string) (string, bool) {
	raw, value, _ := strings.Cut(param, "=")
	// What stands there without a name is a value, too: /unsubscribe?kim@corp.example.
	if name := unescaped(raw); isToken(name) || People(name) != name {
		return Hidden, true
	}
	if value == "" {
		return param, true
	}
	if plain := unescaped(value); Secret(unescaped(raw), plain) || People(plain) != plain {
		return raw + "=" + Hidden, true
	}
	return Readable(raw) + "=" + Readable(value), true
}

// Params hands every parameter of a query to change, which returns what stays of it, and
// whether anything does. They stand between "&" or, as some servers have it, between ";".
func Params(query string, change func(param string) (string, bool)) string {
	var out strings.Builder
	for sep, rest := "", query; ; {
		end := strings.IndexAny(rest, "&;")
		param := rest
		if end >= 0 {
			param = rest[:end]
		}
		if kept, ok := change(param); ok {
			if out.Len() > 0 {
				out.WriteString(sep)
			}
			out.WriteString(kept)
		}
		if end < 0 {
			return out.String()
		}
		sep, rest = rest[end:end+1], rest[end+1:]
	}
}

// Readable undoes the percent-encoding of a part of an address, if a word comes out that
// people can read: %EA%B2%B0%EC%A0%9C is 결제. What means something in an address stays, such
// as %2F, or the braces that stand for a value.
func Readable(part string) string {
	if !strings.Contains(part, "%") {
		return part
	}
	plain, err := url.PathUnescape(part)
	if err != nil || !utf8.ValidString(plain) || strings.ContainsFunc(plain, func(r rune) bool {
		return !unicode.IsPrint(r) && !unicode.IsMark(r) || strings.ContainsRune("/?#%&=+;{}\"<>\\^`|", r)
	}) {
		return part
	}
	return plain
}

func unescapedPart(s string) string {
	if plain, err := url.PathUnescape(s); err == nil {
		return plain
	}
	return s
}

func unescaped(s string) string {
	if plain, err := url.QueryUnescape(s); err == nil {
		return plain
	}
	return s
}

// isToken recognizes what opens a door whatever it is called: a JSON web token, or a long
// row of letters and digits drawn by lot. Hex digits only make an ordinary id, and nothing
// with spaces in it was drawn.
func isToken(s string) bool {
	if len(s) < 40 || strings.ContainsAny(s, " \t\n") {
		return false
	}
	if strings.HasPrefix(s, "eyJ") {
		return true
	}
	turns, hex := 0, true
	for i := 0; i < len(s); i++ {
		c := s[i] | 0x20
		letter, digit := c >= 'a' && c <= 'z', s[i] >= '0' && s[i] <= '9'
		hex = hex && (digit || letter && c <= 'f' || s[i] == '-')
		if i > 0 {
			was := s[i-1] | 0x20
			if letter && s[i-1] >= '0' && s[i-1] <= '9' || digit && was >= 'a' && was <= 'z' {
				turns++
			}
		}
	}
	return turns >= 3 && !hex
}
