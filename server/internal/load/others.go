package load

import (
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/mask"
)

// An admin may make the accounts of the visitors, a program with a key may do it, and a request
// that was copied out of a browser has the login of whoever sat at it. From then on the server
// may take the visitor for that person, and DELETE /me would delete their account.
//
// No list of names can tell the key of an admin from a header that no server cares about. So
// everything counts here that isn't known to be harmless. A mistake costs a question to the
// server, see sender.ask.

// login is something in a request that may say who sends it.
type login struct{ where, value string }

// loginsOf lists what may say who sends a request: all of its headers and cookies but the usual
// ones, and the tokens in the address and in the body.
func loginsOf(t domain.APITemplate) (out []login) {
	add := func(name, where, value string) {
		if value != "" && !saysLittle(name) {
			out = append(out, login{where, value})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(t.Headers)) {
		value := strings.TrimSpace(t.Headers[name])
		if !strings.EqualFold(name, "Cookie") {
			add(name, name, value)
			continue
		}
		for _, ck := range writtenIn(map[string]string{name: value}) {
			add(ck.Name, "Cookie "+ck.Name, ck.Value)
		}
	}
	in := LoginsIn(t)
	for _, name := range slices.Sorted(maps.Keys(in)) {
		out = append(out, login{name, in[name]})
	}
	return out
}

var (
	// plainWords are what the name of a header or a cookie ends in that says nothing about who
	// sends it: Accept-Language, X-App-Version, X-Tenant-Id.
	plainWords = words(`accept encoding language languages lang locale charset type length origin referer referrer host
		agent with control cache pragma connection dnt te upgrade requests range match since expect date via for proto
		port ip url uri request correlation transaction trace traceparent tracestate span priority timestamp time version
		platform os browser client app zone timezone offset country currency region channel tenant store shop site theme
		consent popup gid gcl fbp`)
	// ofForm say so wherever they stand: X-CSRF-Token.
	ofForm = []string{"csrf", "xsrf", "captcha", "turnstile", "nonce", "idempotency"}
	// staffWords are in the address of those who run a site, and testWords in that of a server which
	// is only there for tests. A door there opens for others than the visitors: /admin/auth,
	// /dev/token/kim.
	staffWords = words(`admin administrator administrators adm root super superuser manager operator backoffice 관리자 운영자`)
	testWords  = words(`dev develop development test tests testing debug mock fake stub internal`)
	// doorWords are what such a door is called, apart from a login.
	doorWords = words(`login signin logon token tokens jwt auth authenticate session sessions sso`)
	// switchWords let somebody go on as somebody else: /login-as/kim.
	switchWords = words(`impersonate su sudo as switch become`)
	// selfWords are in the address of whoever asks.
	selfWords = words(`me my mypage self myself myinfo whoami`)
	// besideTokens are the words of an address that gives a token to whoever asks. After any other
	// word it may be that of anybody: /token/kim.
	besideTokens = words(`token tokens jwt access session sessions refresh reissue renew renewal issue exchange csrf xsrf
		form new get check verify verification confirm code otp callback id password v`)
	// onceMore are the words of an address where people type their password again: /password/verify.
	onceMore = words(`check verify verification confirm confirmation validate 확인`)
)

// saysLittle reports whether a header or a cookie of that name has nothing to do with who sends it.
func saysLittle(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, "sec-") || slices.ContainsFunc(ofForm, func(word string) bool { return strings.Contains(lower, word) }) {
		return true
	}
	own := mask.Words(name)
	for len(own) > 1 && slices.Contains([]string{"id", "no", "number", "code", "uuid"}, own[len(own)-1]) {
		own = own[:len(own)-1]
	}
	return len(own) > 0 && (plainWords[own[len(own)-1]] || visitWords[own[0]])
}

// asTheirs is a request with the name of the visitor in the place of everything that only they have.
func asTheirs(t domain.APITemplate, own map[string]bool) domain.APITemplate {
	headers := make(map[string]string, len(t.Headers))
	maps.Copy(headers, t.Headers)
	t.Headers = headers
	for name, theirs := range own {
		if !theirs || !uses(t, name) {
			continue
		}
		in := blank(name)
		t.Path, t.PayloadTemplate = filled(t.Path, in, "{{.visitor}}"), filled(t.PayloadTemplate, in, "{{.visitor}}")
		for header, value := range headers {
			headers[header] = filled(value, in, "{{.visitor}}")
		}
	}
	return t
}

// theirs reports whether a value is filled in with something that only the visitor has.
func (s said) theirs() bool {
	return strings.Contains(s.value, markNew) && !strings.Contains(s.value, markNumber) && !strings.Contains(s.value, markAnswer)
}

// asSent is a request with the login that stands in the address of the server, if the request has none
// of its own: http://admin:pw@staging.example.com.
func (r *Runner) asSent(t domain.APITemplate) domain.APITemplate {
	server, err := url.Parse(r.baseURL)
	if err != nil || server.User == nil || has(t.Headers, "Authorization") {
		return t
	}
	headers := map[string]string{"Authorization": "Basic " + server.User.String()}
	maps.Copy(headers, t.Headers)
	t.Headers = headers
	return t
}

// ofStranger finds a login in a request that isn't the visitor's, and returns where it stands.
func ofStranger(theirs domain.APITemplate) string {
	for _, l := range loginsOf(theirs) {
		if !(said{value: marked(l.value)}).theirs() {
			return l.where
		}
	}
	return ""
}

// speaks reports whether a request says that it comes from the visitor: it logs them in under
// their name, or it has their token in it.
func speaks(theirs domain.APITemplate) bool {
	return hear(theirs).who() == newcomer || hasTheirToken(theirs)
}

func hasTheirToken(theirs domain.APITemplate) bool {
	return len(loginsOf(theirs)) > 0 && ofStranger(theirs) == "" ||
		slices.ContainsFunc(says(whatItSays(theirs)), func(s said) bool { return s.weight() == byKey && s.theirs() })
}

// drawn is what looks drawn by lot, if there are letters and digits in it.
var drawn = regexp.MustCompile(`^[\w.~+/=-]{8,}$`)

// hasKey finds a key in a request that has nothing of the visitor's but their name. A server that goes
// by the key may answer with the token of whoever it belongs to: POST /auth/token {"secret": "k-1",
// "email": …}. The password of an admin is a key as well. Next to one of the visitor's own, a code or
// their token, a key only says which program they use: client_secret.
func hasKey(theirs domain.APITemplate) (where string, is bool) {
	if hasTheirToken(theirs) {
		return "", false
	}
	for _, s := range says(whatItSays(theirs)) {
		weight := s.weight()
		own := mask.Words(s.field)
		if weight == byCode || mask.IsPassword(s.field) && !strings.Contains(strings.ToLower(s.field), "secret") && !(anyOf(own, staffWords) && !signsUpAs(theirs, own)) && !slices.Contains(own, "master") {
			return "", false
		}
		if is || !s.written() || weight < byKey || weight >= byPhone || saysLittle(s.field) {
			continue
		}
		looks := drawn.MatchString(s.value) && strings.ContainsAny(s.value, "0123456789") && strings.Trim(s.value, "0123456789.-") != ""
		if weight == byKey || mask.Sensitive(s.field) || looks && !anyOf(own, thingWords) {
			where, is = s.field, true
		}
	}
	return where, is
}

// signsUpAs reports whether the visitor is the one whom a password is for: the admin of a new company,
// with {"adminEmail": …, "adminPassword": …}.
func signsUpAs(theirs domain.APITemplate, password []string) bool {
	return slices.ContainsFunc(says(whatItSays(theirs)), func(s said) bool {
		return s.theirs() && slices.ContainsFunc(mask.Words(s.field), func(w string) bool { return staffWords[w] && slices.Contains(password, w) })
	})
}

// brought is what the answer to a request has left with the visitor.
type brought struct{ cookie, token bool }

// letsIn reports whether the server may take the visitor for somebody else after a request, and
// where in it that is. It is "" if that is the request as a whole. own are the values that only the
// visitor has, and shown is set if the server has shown the visitor with the login in it.
func letsIn(t domain.APITemplate, own map[string]bool, shown bool, got brought) (where string, may bool) {
	path := withoutBlanks(t.Path)
	at, logsIn, signsUp := wordsIn(path), isLogin(t.Method, path), SignsUp(t)
	self := anyOf(at, selfWords)
	t = asTheirs(t, own)
	if where = ofStranger(t); where != "" && !shown {
		return where, true
	}
	who, news := hear(whatItSays(t)).who(), got.cookie || got.token
	switch {
	case SaysDelete(t.Method, path), SignsOut(path):
		return "", false
	case anyOf(at, switchWords):
		return "", true
	case speaks(t):
		if key, is := hasKey(t); is && !signsUp { // some servers keep the cookie, and take it for somebody else's
			return key, true
		}
		return "", who == somebody && (logsIn || got.token)
	case (anyOf(at, staffWords) || anyOf(at, testWords)) && anyOf(at, doorWords) && (news || !self):
		return "", true
	case self && !logsIn: // whoever fills in their profile stays who they are
		return "", false
	case logsIn && !self, who == somebody, who == answered && news,
		got.token && !signsUp && slices.ContainsFunc(at, func(w string) bool {
			return !general[w] && !ofLogins[w] && !loginWords[w] && !besideTokens[w] && !selfWords[w]
		}):
		return "", true
	}
	again := self || mask.IsPassword(path) && anyOf(at, onceMore) && signsInAt(path) == hardly
	return "", !signsUp && slices.ContainsFunc(says(whatItSays(t)), func(s said) bool {
		own := mask.Words(s.field)
		switch weight := s.weight(); {
		case s.value == "", s.theirs(), weight == aside, weight == byName, weight == byPart:
			return false
		case mask.IsPassword(s.field):
			return !again
		case weight == byCode:
			return !again && news
		case weight == unclear:
			refresh := slices.Contains(own, "refresh") && len(s.value) >= 16 // not {"refresh": true}
			return (news || refresh || mask.Secret(s.field, s.value)) &&
				!anyOf(own, showWords) && !anyOf(own, thingWords) && !anyOf(own, besideNames)
		}
		return true
	})
}

// LetsSomebodyIn reports whether the visitors may be somebody else after a step of the journey.
// People log in there, and it isn't the visitor who does. Many servers let them have the session that
// the visitor has got with the account.
func LetsSomebodyIn(t domain.APITemplate) bool {
	path, _, _ := strings.Cut(t.Path, "?")
	if t.SomebodyElse || signsInAt(path) < likely && !MaySignInAsOne(t) {
		return false
	}
	t.Headers = nil // they go with one request, and a session stays
	_, may := letsIn(t, map[string]bool{VisitorVar: true, "subject": true, "token": true}, true, brought{})
	return may
}

// because is what people are told of: the first request after which the server may take the visitor
// for somebody else, and what is in it. A page only shows the form of the login that follows.
func because(before string, t domain.APITemplate, where string) string {
	switch {
	case before != "" && (t.Method == http.MethodGet || !strings.HasPrefix(before, http.MethodGet+" ")):
		return before
	case where != "":
		return t.Name() + " (" + where + ")"
	}
	return t.Name()
}

// withoutBlanks is the path of an address without what is filled in there, and without the question.
func withoutBlanks(address string) string {
	path, _, _ := strings.Cut(filledIn.ReplaceAllString(address, ""), "?")
	return path
}

// news reports whether the browser has got a cookie since that may say who somebody is, and
// wasn't there before. since is how many answers had brought some by then.
func (c *loginCookies) news(since int) bool {
	had := func(new *http.Cookie) bool {
		return slices.ContainsFunc(c.given[:since], func(answer domain.SetCookies) bool {
			return slices.ContainsFunc(answer.Set, func(old *http.Cookie) bool { return old.Name == new.Name && old.Value == new.Value })
		})
	}
	return slices.ContainsFunc(c.given[since:], func(answer domain.SetCookies) bool {
		return slices.ContainsFunc(answer.Set, func(ck *http.Cookie) bool {
			return ck.Value != "" && ck.MaxAge >= 0 && !saysLittle(ck.Name) && !had(ck)
		})
	})
}
