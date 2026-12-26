package load

import (
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/mask"
)

// SameForAll reports whether a login is written out in full, so that everybody comes in
// with the same account. Whoever sends nothing at all comes in as a guest, and every guest is
// somebody else.
func SameForAll(login ...domain.APITemplate) bool {
	says := false
	for _, t := range login {
		text := t.Path + t.PayloadTemplate
		for name, value := range t.Headers {
			text += value
			says = says || mask.Sensitive(name)
		}
		if strings.Contains(text, "{{") {
			return false
		}
		says = says || t.PayloadTemplate != "" || strings.Contains(t.Path, "?")
	}
	return says
}

// SignsInAsOne reports whether a step surely signs everybody in as the same person, or as nobody
// because nothing is written in it. A journey that was made from a log has such a step, with
// what somebody has copied out of a browser. An order may have a name and a password, too, and
// a payment a token, so it takes an address where people sign in. The visitors do so with the
// requests in theirs, and then it doesn't matter what else is in this one. A password alone says
// nothing about who it is: it may open a whole site. See MaySignInAsOne for the rest.
func SignsInAsOne(t domain.APITemplate, theirs ...domain.APITemplate) bool {
	path, query, _ := strings.Cut(t.Path, "?")
	at, own := signsInAt(path), mask.Words(path)
	t = whatItSays(t)
	known, theirOwn := false, false
	for _, login := range theirs {
		if where, _, _ := strings.Cut(login.Path, "?"); login.Method == t.Method && where == path {
			known, theirOwn = true, theirOwn || fillsIn(t, whatItSays(login))
		}
	}
	h := hear(t)
	named := h.names()
	switch {
	case t.Method != http.MethodPost:
		return false
	case theirOwn, known && named && (h.password || h.by[byCode].same):
		return true
	case t.PayloadTemplate == "" && query == "" && known:
		return !anyOf(own, forAnything)
	case anyOf(own, notToSignIn), SaysDelete(t.Method, path), at != surely && managesAccounts(t.Method, path):
		return false
	case t.PayloadTemplate == "" && query == "":
		return at == surely
	case named && h.password && (at >= likely || at == possibly && saysNoMore(t)):
		// Something may be filled in next to the name, such as {{.csrf}}.
		return SameForAll(t) || slices.ContainsFunc(h.by[byTitle:], func(n names) bool { return n.same })
	}
	return (at == surely && (named || proves(t)) || at == likely && proves(t) && !anyOf(own, toVerify)) && SameForAll(t)
}

// SignsIn reports whether people sign in with a request, whoever they are.
func SignsIn(t domain.APITemplate) bool {
	path, _, _ := strings.Cut(t.Path, "?")
	h := hear(whatItSays(t))
	return !SignsUp(t) && !SaysDelete(t.Method, path) && (h.password || h.by[byCode] != names{} || signsInAt(path) >= likely)
}

// SignsUp does the same for a request that makes an account.
func SignsUp(t domain.APITemplate) bool {
	path, _, _ := strings.Cut(t.Path, "?")
	return signsUp(t.Method, path)
}

// MaySignInAsOne reports whether a step may do that although its address doesn't say so: it has
// the name and the password of one person in it, and nothing that there is an order for, say.
// With a code instead of the password, they sign in or only show that a phone is theirs. Where
// people surely sign in, it doesn't take a name: what is the same for all may be encrypted.
func MaySignInAsOne(t domain.APITemplate) bool {
	path, _, _ := strings.Cut(t.Path, "?")
	t = whatItSays(t)
	h, at := hear(t), signsInAt(path)
	return t.Method == http.MethodPost && !signsUp(t.Method, path) && !SaysDelete(t.Method, path) &&
		(h.names() && saysNoMore(t) && (h.password || h.by[byCode].same && at >= likely) || at == surely && saysSomething(t) && SameForAll(t))
}

// saysSomething reports whether there is more in the body of a login than what makes nobody
// anybody: a password for all, a code of a few digits, a box that was ticked.
func saysSomething(t domain.APITemplate) bool {
	return slices.ContainsFunc(inText(marked(t.PayloadTemplate)), func(s said) bool {
		return s.value != "" && !mask.IsPassword(s.field) && !fewDigits.MatchString(s.value) && !anyOf(mask.Words(s.field), besideNames)
	})
}

// whatItSays is a request without its headers, which say who asks. A session has the name and
// the password of a user in it: session[email].
func whatItSays(t domain.APITemplate) domain.APITemplate {
	t.Headers = nil
	t.PayloadTemplate = ofSession.ReplaceAllString(t.PayloadTemplate, "user$1")
	return t
}

var ofSession = regexp.MustCompile(`(?i)\b(?:user_?)?session("\s*:\s*\{|\[|%5B)`)

// fillsIn reports whether a request is the login of the visitors with what is somebody's in the
// places where their own belongs.
func fillsIn(t, login domain.APITemplate) bool {
	places := make(map[said]string)
	for _, s := range says(login) {
		places[said{in: s.in, field: s.field}] = s.value
	}
	somebodys, seen := false, make(map[said]bool)
	for _, s := range says(t) {
		at := said{in: s.in, field: s.field}
		value := places[at]
		seen[at] = true
		switch {
		case value == s.value:
		case s.filled(), !(said{value: value}).filled() && !mask.IsPassword(s.field):
			return false
		default:
			somebodys = somebodys || (said{value: value}).filled() && s.weight() > byService && !mask.IsPassword(s.field)
		}
	}
	return somebodys && len(seen) == len(places)
}

// names reports whether a request has the name of one person in it, and not only their PIN.
func (h heard) names() bool {
	return h.who() == somebody && slices.ContainsFunc(h.by[unclear:], func(n names) bool { return n.same })
}

var (
	// notToSignIn are what people do below an address for logins without signing in: /auth/create.
	notToSignIn = words(`join new create link unlink revoke introspect captcha`)
	// toVerify are what they may do there without a password only to show what is theirs.
	toVerify = words(`verify verification confirm check result device push pass otp sms`)
	// forAnything are the addresses that a server has for all of its requests.
	forAnything = words(`graphql gql rpc jsonrpc index command gateway batch`)
	// besideNames are what a login may have in it apart from who somebody is.
	besideNames = words(`client grant scope remember keep save saveid idsave auto redirect return next continue back referer
		referrer lang submit commit form nonce act action mode cmd do module mid method jsonrpc db x y type gubun ssl chk
		site domain comp company corp`)
)

// saysNoMore reports whether a request is only about who somebody is: a name, a password, a code.
// An order has something in it that is ordered. What a client of GraphQL calls its query says nothing,
// unless it is DeleteAccount.
func saysNoMore(t domain.APITemplate) bool {
	return !slices.ContainsFunc(says(t), func(s said) bool {
		return s.place == inBody && s.field != "" && (s.field != "operationName" || SaysDelete(t.Method, "/"+s.value)) && s.value != "" && s.weight() == unclear &&
			!mask.IsPassword(s.field) && !anyOf(mask.Words(s.field), besideNames)
	})
}

// proves reports whether there is something in a request that only one person has: a token, an id
// at another service, the code that went to their phone. A few digits alone are nobody's: they
// are the second step of a login, or the PIN for a payment.
func proves(t domain.APITemplate) bool {
	named := hear(t).names()
	return slices.ContainsFunc(says(t), func(s said) bool {
		switch s.weight() {
		case byOutside:
			return true
		case byKey, byCode:
			return !fewDigits.MatchString(s.value) || named && s.weight() == byCode
		}
		return false
	})
}

// certainty is how sure it is that people sign in at an address.
type certainty int

const (
	hardly   certainty = iota // /orders, /payments/authorize, /checkout/sessions
	possibly                  // /api/token, /events/7/sign-in
	likely                    // /auth/kakao, /oauth/token, /sessions
	surely                    // /login, /users/sign_in
)

var (
	// tokenName matches the name of a header or a cookie, without its hyphens, that holds the
	// token of whoever has logged in: X-Auth-Token, accessToken. With any other word in it, it
	// may be for something else: a cart has a token, too, and so has a whole shop.
	tokenName = regexp.MustCompile(`^x?(auth|authorization|access|id|user|member|account|login|session|jwt|bearer)*(token|jwt)$`)
	// sessionWord matches a word in the name of a session: JSESSIONID, PHPSESSID, connect.sid.
	// An assessment is none. sessionName is sure of it: sessionId, and not a chatSessionId.
	sessionWord = regexp.MustCompile(`(^|[^s])sess|sid$`)
	sessionName = regexp.MustCompile(`^(j|php|asp|user|login|auth)?sess(ion)?(id|key)?$`)
	// ofFrameworks are the names that frameworks give to what somebody has logged in with,
	// although they don't say so: .ASPXAUTH, remember_web_59ba36addc2b, wordpress_logged_in_0a1b.
	ofFrameworks = regexp.MustCompile(`^(aspxauth|aspnetcorecookies|aspnetcoreidentity|aspnetapplicationcookie|rememberme|rememberweb|keycloakidentity|ltpatoken|wordpressloggedin)`)
	// loginWords are in the name of what says who somebody is, programWords in that of what
	// says which program they use, such as X-Api-Token, visitWords in what the scripts of a page
	// count visits with, and detailWords in what else a server likes to know: X-User-Country.
	loginWords   = words(`token jwt auth authorization authentication login user uid member customer account`)
	programWords = words(`api app client agent captcha recaptcha push device proxy`)
	visitWords   = words(`ai ajs hj optimizely intercom amplitude uetsid stripe analytics ga gtm airbridge braze ab datadog`)
	detailWords  = words(`type grade level mode method provider version lang language locale country region timezone platform`)
)

// HoldsToken reports whether a header or a cookie of that name has the token of whoever has
// logged in.
func HoldsToken(name string) bool {
	return tokenName.MatchString(strings.Join(mask.Words(name), ""))
}

// SaysWho reports whether a header or a cookie of that name says who somebody is.
func SaysWho(name string) bool {
	own := mask.Words(name)
	if len(own) > 1 && own[0] == "x" {
		own = own[1:]
	}
	switch {
	case len(own) == 0:
		return false
	case HoldsToken(name), ofFrameworks.MatchString(strings.Join(own, "")):
		return true
	case notForLogin(name), visitWords[own[0]], anyOf(own, detailWords) && !isSession(own):
		return false
	}
	return slices.ContainsFunc(own, sessionWord.MatchString) || anyOf(own, loginWords) && !anyOf(own, programWords)
}

// isSession reports whether a name ends in that of a session, whatever stands before it:
// _platform_session is the one of a site called platform. An X-Session-Type is none.
func isSession(own []string) bool {
	return sessionName.MatchString(own[len(own)-1]) || len(own) > 1 && sessionName.MatchString(strings.Join(own[len(own)-2:], ""))
}

// HoldsLogin reports whether a server surely goes by a header of that name. Next to a login of the
// visitor's own, X-Account-Id or X-Site-Token say something else.
func HoldsLogin(header string) bool {
	return HoldsToken(header) || strings.EqualFold(header, "Authorization") || sessionName.MatchString(strings.Join(mask.Words(header), ""))
}

// field matches a name and its value in the query of an address and in a body, be it a form,
// JSON or GraphQL.
var field = regexp.MustCompile(`([\w.-]+)\\?"?\s*[:=]\s*\\?"?((?:\{\{[^{}]*\}\}|[^"'\\&,;{}\s])+)`)

// LoginsIn finds what says who asks in the address and in the body of a request, by its name:
// "?access_token", "sessionId". A user or an account is what a request is about there, and a
// token in a body may be that of a card or a phone.
func LoginsIn(t domain.APITemplate) map[string]string {
	out := make(map[string]string)
	_, query, _ := strings.Cut(t.Path, "?")
	for at, text := range map[string]string{"?": query, "": t.PayloadTemplate} {
		for _, f := range field.FindAllStringSubmatch(text, -1) {
			name := strings.Join(mask.Words(f[1]), "")
			if sessionName.MatchString(name) || HoldsToken(f[1]) && (at != "" || name != "token") {
				out[at+f[1]] = f[2]
			}
		}
	}
	return out
}

var (
	fewDigits = regexp.MustCompile(`^\d{1,8}$`)
	version   = regexp.MustCompile(`^v\d+(\.\d+)?$`)
	// counted are where a page tells of a login after it: /track/login.
	counted = words(`log logs track tracking analytics stat stats metric metrics audit`)
	// general is what stands before a login without saying that it is one to something else.
	general = words(`api rest web app mobile public private admin user users member members account accounts customer
		customers identity connect auth oauth oauth2 openid saml cas sso`)
	// ofLogins is what stands next to a login in one word with it, and changes nothing:
	// memberLoginProc, login_exec, kakaoLogin. With any other word, only what is sent can tell.
	ofLogins = words(`proc process action act do exec submit post form page view step usr mem mber mbr mb cust jwt json ajax
		servlet controller egov ps cm php jsp asp aspx cgi html htm kakao naver google apple facebook social sns email phone`)
)

func signsInAt(path string) certainty {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	at, other := hardly, false // other: this is about something else, such as a payment
	for i, written := range segs {
		is, end, seg := hardly, i == len(segs)-1, strings.ToLower(bare(written))
		_, may := mayBeLogin(written)
		switch {
		case !end && counted[seg]:
			return hardly
		case saysLogin(written), saysSignIn(written) && !other:
			is = likely
			beside, first := besideLogin(written, "log")
			if !first {
				beside, _ = besideLogin(written, "sign")
			}
			if end && allOf(beside, general, ofLogins) {
				is = surely // and not /auth/check-email
			}
		case end && may: // login_ok.php takes what is in the form
			is = likely
		case seg == "j_spring_security_check", seg == "j_security_check":
			is = surely
		case saysSignIn(written), seg == "auth" && other:
			is = possibly
		case other:
		case seg == "auth", seg == "oauth", seg == "oauth2", seg == "openid", seg == "saml", seg == "cas",
			seg == "authorize" && (i == 0 || at >= likely), end && (seg == "session" || seg == "sessions"):
			is = likely
		case end && slices.Contains([]string{"token", "tokens", "authorize", "authenticate", "authentication"}, seg):
			is = possibly
		}
		at, other = max(at, is), other || !general[seg] && !version.MatchString(seg)
	}
	return at
}
