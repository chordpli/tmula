package load

import (
	"encoding/json"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/mask"
)

// A run deletes the accounts it has made and nobody else's, so it has to know whom a sign-up
// was about. A request says that by what it calls somebody. Much of what looks like a name is
// none: a nickname, a device or whoever borrows an account may be new while the account has
// been there for years.

// called is what a request calls the person it is about.
type called int

const (
	nobody   called = iota // nothing, or it isn't clear what
	newcomer               // a name that nobody can have had before
	somebody               // a name that is the same in every run, so it may be taken
	answered               // whoever an earlier answer was about
)

// These numbers take the place of what is filled in when a request is only looked at. A
// number may stand wherever a value will: "id": {{.userIndex}} would be no JSON otherwise.
const (
	markNew    = "73059182640915" // {{.visitor}} and {{uuid}}
	markNumber = "73059182640926" // {{.userIndex}}
	markAnswer = "73059182640937" // anything else, which an answer has brought
	markOwn    = "73059182640948" // the one of them that somebody asks about
)

var (
	filledIn = regexp.MustCompile(`\{\{[^{}]*\}\}`)
	// newID finds a {{uuid}}. A {{.uuid}} is a value of that name.
	newID = regexp.MustCompile(`\{\{(?:[^{}]*[^{}.\w])?uuid\b`)
	// piece is what stands between two marks in XML, in GraphQL and the like.
	piece = regexp.MustCompile("[^{}\\[\\]()<>\"'`&?/,;=\\\\]+")
	mail  = regexp.MustCompile(`^[^\s@:/]+(?:@|%40)[^\s@:/]+$`)
	digit = regexp.MustCompile(`[0-9]`)
	// noID is what has a digit in an address and names nobody.
	noID = regexp.MustCompile(`(?i)^(?:v[0-9.]{1,8}|step-?[0-9]{1,3}|2fa|oauth2)$`)
)

// filled puts a value into the blanks of a text that one variable is for.
func filled(text string, in *regexp.Regexp, value string) string {
	return filledIn.ReplaceAllStringFunc(text, func(blank string) string {
		if in.MatchString(blank) {
			return value
		}
		return blank
	})
}

// NewID reports whether a text is filled in with a new id every time.
func NewID(text string) bool { return newID.MatchString(text) }

func marked(text string) string {
	return filledIn.ReplaceAllStringFunc(text, func(blank string) string {
		switch {
		case visitorIn.MatchString(blank), NewID(blank):
			return markNew
		case numberIn.MatchString(blank):
			return markNumber
		}
		return markAnswer
	})
}

// said is one value of a request and where it stands.
type said struct {
	place     place
	in, field string // "user" and "email" for {"user": {"email": …}}
	value     string
}

// written reports whether a value is the same in every run.
func (s said) written() bool {
	var n names
	n.add(s.value)
	return n.same
}

// filled reports whether there is something of the visitor in it, or of an earlier answer.
func (s said) filled() bool {
	return strings.Contains(s.value, markNew) || strings.Contains(s.value, markNumber) || strings.Contains(s.value, markAnswer)
}

type place int

const (
	inBody place = iota // or in the query of the address
	inPath
	inHeader
)

// says lists what a request sends.
func says(t domain.APITemplate) []said {
	path, query, _ := strings.Cut(marked(t.Path), "?")
	var out []said
	before := ""
	for _, part := range strings.Split(path, "/") {
		// Its own words stand between two slashes as well: /users/new, /users/v2.
		if value := plain(part); mail.MatchString(value) || digit.MatchString(value) && !noID.MatchString(value) {
			out = append(out, said{place: inPath, field: before, value: value})
		}
		before = part
	}
	out = append(out, inForm(query)...)
	out = append(out, inText(marked(t.PayloadTemplate))...)
	for _, name := range slices.Sorted(maps.Keys(t.Headers)) {
		out = append(out, said{place: inHeader, field: name, value: marked(t.Headers[name])})
	}
	return out
}

// plain is what a part of an address or a form stands for.
func plain(part string) string {
	if text, err := url.QueryUnescape(part); err == nil {
		return text
	}
	return part
}

func inForm(form string) (out []said) {
	for _, param := range strings.Split(form, "&") {
		name, value, _ := strings.Cut(param, "=")
		name = strings.TrimSuffix(plain(name), "]")
		s := said{field: name, value: plain(value)}
		if at := strings.LastIndexAny(name, "[."); at >= 0 { // user[email]
			s.in, s.field = name[:at], name[at+1:]
		}
		out = append(out, s)
	}
	return out
}

// inText reads a body: JSON, a form, or anything else, of which only the pieces are known.
func inText(text string) (out []said) {
	var doc any
	read := json.NewDecoder(strings.NewReader(text))
	read.UseNumber()
	if read.Decode(&doc) == nil && !read.More() {
		return inJSON("", "", doc)
	}
	if strings.HasPrefix(domain.ContentType(nil, text), "application/x-www-form") {
		return inForm(text)
	}
	for _, p := range piece.FindAllString(text, -1) {
		out = append(out, said{value: strings.Trim(p, ": \t\r\n")})
	}
	return out
}

func inJSON(in, field string, value any) (out []said) {
	switch v := value.(type) {
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(v)) {
			out = append(out, inJSON(field, name, v[name])...)
		}
	case []any:
		for _, item := range v {
			out = append(out, inJSON(in, field, item)...)
		}
	case json.Number:
		out = []said{{in: in, field: field, value: v.String()}}
	case string:
		if strings.Contains(v, "{") { // a query, or JSON once more
			return inText(v)
		}
		out = []said{{in: in, field: field, value: v}}
	}
	return out
}

// weight says how well a value tells who somebody is.
type weight int

const (
	aside     weight = iota // it is about something else: userAgent, inviterEmail, X-Trace-Id
	byDevice                // what somebody holds in their hand: deviceId
	byService               // who else knows them: provider
	byCode                  // what somebody was sent to prove that a phone is theirs
	byKey                   // what opens the door of one person without any name: a token, a PIN
	unclear                 // nobody knows: nickname, holder
	byName                  // Kim, which many are called
	byTitle                 // userName: Kim on this server, and on the next what somebody signs in with
	byPart                  // whatever userRef is
	byPhone
	byOutside // what somebody is to another service: providerId
	byLogin   // kim, as in username
	byID      // 7, as in userId or member_no
	byMail
)

func words(list string) map[string]bool {
	out := make(map[string]bool)
	for _, word := range strings.Fields(list) {
		out[word] = true
	}
	return out
}

var (
	// whoWords are what somebody is to a server.
	whoWords = words(`login loginname logon user users username account accounts accountname acct member members mem
		mbr mber mb usr customer customers cust identity principal handle email emailaddress mail employee
		emplyr emp staff student patient driver player 계정 사용자 회원 이메일 메일`)
	idWords     = words(`uid userid userno loginid accountid memberid memberno customerid identifier 아이디 회원번호 사번 학번`)
	numberWords = words(`id no nr num number seq sn srl idx key`)
	phoneWords  = words(`phone phonenumber phoneno mobile mobileno tel telephone cell cellphone msisdn
		전화 전화번호 휴대폰 휴대전화 핸드폰 연락처`)
	// outsideWords are the other services that know somebody by an id, and outsideIDs such ids.
	outsideWords = words(`provider social sns oauth open kakao naver google apple facebook github discord steam twitter
		telegram instagram linkedin microsoft`)
	outsideIDs = words(`openid unionid sub subject providerid socialid snsid oauthid kakaoid naverid googleid appleid
		facebookid githubid discordid steamid twitterid telegramid instagramid lineid lineuserid platformid
		platformuserid externalid externaluserid authid authuid uniqueid`)
	// ownWays are no other service: {"provider": "email"}.
	ownWays = words(`email mail local password phone sms none guest`)
	// idEnds are what the name of an id ends with, whoever or whatever it is the id of, and
	// thingWords what is no person.
	idEnds     = words(`id no nr num number seq sn srl idx key uid uuid guid identifier serial code ref hash fingerprint`)
	thingWords = words(`tenant company corp org organization team dept department branch office store shop mall site
		channel campaign promo promotion coupon term terms policy consent bank school class course room table seat
		event product item service client source category address job nation nationality lang currency timezone`)
	// whyWords are about why somebody leaves.
	whyWords  = words(`reason cause why feedback survey question answer plan 사유 이유`)
	nameWords = words(`name nm first last full real given family legal 이름 성명`)
	showWords = words(`nick nickname display 별명 닉네임`)
	// asideWords make a field one about something else.
	asideWords = words(`type kind role level status state group grade tier plan count agent image photo avatar url
		country region city zip zipcode postcode locale language gender sex birth birthday birthdate age agree device
		app request trace correlation session forwarded ip captcha recaptcha hcaptcha turnstile csrf xsrf push fcm
		invite invitation inviter invited referrer referral recommender sponsor parent manager`)
	deviceWords = words(`device installation install udid push fcm`)
	// keyWords are what byKey is about. A Korean phone company knows everybody by a CI.
	keyWords = words(`pin passcode token tokens jwt assertion credential credentials ci di`)
	pinWords = words(`pin passcode`) // which are passwords next to a login
	// codeWords make a field a byCode, or are one as a whole.
	codeWords = words(`otp sms verify verification certification cert confirmation 인증번호 인증코드`)
	codes     = words(`code authcode authno authnum authnumber confirmcode phonecode mobilecode checkcode pincode securitycode`)
	mailWords = words(`email mail emailaddress 이메일 메일`)
	// formWords hold the fields of the person. Anything else has a name and an id of its own:
	// {"plan": {"id": 3}}.
	formWords = words(`data input variables params body payload form attributes`)
)

func anyOf(own []string, list map[string]bool) bool {
	return slices.ContainsFunc(own, func(word string) bool { return list[word] })
}

// last is where the last word stands that is in a list, or -1.
func last(own []string, list map[string]bool) int {
	at := -1
	for i, word := range own {
		if list[word] {
			at = i
		}
	}
	return at
}

// allOf reports whether every word is in one of two lists.
func allOf(own []string, list, other map[string]bool) bool {
	return !slices.ContainsFunc(own, func(word string) bool { return !list[word] && !other[word] })
}

func (s said) weight() weight {
	own, above := mask.Words(s.field), mask.Words(s.in)
	if s.place == inHeader { // X-Forwarded-User is a user, and X-Forwarded-For isn't
		own = slices.DeleteFunc(own, func(word string) bool { return word == "x" })
		own = own[max(0, slices.IndexFunc(own, func(word string) bool { return whoWords[word] || idWords[word] })):]
	}
	all := slices.Concat(above, own)
	switch {
	case s.place == inHeader && strings.HasPrefix(s.value, "Basic "):
		return byLogin
	case anyOf(all, deviceWords) && !slices.ContainsFunc(all, func(word string) bool { return !deviceWords[word] && !idEnds[word] && !keyWords[word] }):
		return byDevice
	case anyOf(above, asideWords), anyOf(own, asideWords) && !anyOf(own, outsideWords), anyOf(own, outsideWords) && ownWays[strings.ToLower(s.value)]:
		return aside
	case anyOf(own, mailWords) && (anyOf(own, codeWords) || slices.Contains(own, "code") || slices.Contains(own, "auth")) && !mail.MatchString(s.value):
		return aside // it proves that the address is theirs, and what counts is the address
	case anyOf(own, keyWords) && !codes[strings.Join(own, "")]:
		return byKey
	case anyOf(own, outsideWords) && mail.MatchString(s.value):
		return byMail
	case anyOf(own, outsideIDs), outsideIDs[strings.Join(own, "")], anyOf(own, outsideWords) && anyOf(own, whoWords),
		anyOf(all, outsideWords) && (anyOf(own, numberWords) || anyOf(own, idWords) || slices.Contains(own, "code")) && !outsideWords[strings.ToLower(s.value)]:
		return byOutside
	case anyOf(own, outsideWords):
		return byService
	case (last(own, codeWords) > last(own, phoneWords) || codes[strings.Join(own, "")]) && len(s.value) > 1 && !mask.IsPerson(s.value):
		return byCode // phoneCertNo is one, smsPhone is not, and neither is the Y of smsYn
	case anyOf(own, showWords):
		return unclear
	case mail.MatchString(s.value):
		return byMail
	case anyOf(own, idWords), anyOf(own, whoWords) && (s.place == inPath || anyOf(own, numberWords) && allOf(own, whoWords, numberWords)):
		return byID
	case anyOf(own, phoneWords), mask.IsPerson(s.value):
		return byPhone
	case len(own) > 0 && allOf(own, whoWords, nil), slices.Equal(own, []string{"login", "name"}):
		return byLogin
	case anyOf(own, whoWords) && allOf(own, whoWords, nameWords):
		return byTitle
	case anyOf(own, whoWords):
		return byPart
	case len(above) > 0 && !anyOf(above, whoWords) && !anyOf(above, formWords):
		return unclear
	case slices.Equal(own, []string{"id"}):
		return byID
	case len(own) > 0 && allOf(own, nameWords, nil):
		return byName
	}
	return unclear
}

// names are what a request calls somebody in one of these ways: something new, something that
// is the same in every run, or what an answer has brought, which may be anybody's.
type names struct{ fresh, same, given bool }

func (n *names) add(value string) {
	switch {
	case value == "" || value == "0": // Swagger UI suggests an id of 0
	case strings.Contains(value, markNew):
		n.fresh = true
	case strings.Contains(value, markAnswer) && !strings.Contains(value, markNumber):
		n.given = true
	default:
		n.same = true
	}
}

func (n names) who() called {
	switch {
	case n.fresh && !n.same:
		return newcomer
	case n.same && !n.fresh:
		return somebody
	case n.given:
		return answered
	}
	return nobody
}

// heard is all that a request says of whom it is about.
type heard struct {
	by             [byMail + 1]names
	header, asking names // whom a header names, and who sends the request
	strange        names // what may be somebody's id, although nobody knows of whom or what it is one
	password       bool
	given          bool // there is something in it that an answer has brought
}

func hear(t domain.APITemplate) (h heard) {
	for _, s := range says(t) {
		weight := s.weight()
		h.given = h.given || strings.Contains(s.value, markAnswer)
		switch {
		case weight == aside:
		case weight == byDevice:
			h.by[weight].add(s.value)
		case s.place == inHeader:
			if weight >= byPhone {
				h.header.add(s.value)
			} else if mask.Sensitive(s.field) {
				h.asking.add(s.value)
			}
		case s.place == inPath:
			if weight >= byPhone { // what follows another word may be a page: /orders/7
				h.by[weight].add(s.value)
			}
		case weight == byKey:
			h.by[weight].add(s.value)
			h.password = h.password || anyOf(mask.Words(s.field), pinWords)
		case mask.IsPassword(s.field) && weight != byCode: // a pinCode may be either
			h.password = true
		default:
			h.by[weight].add(s.value)
			if s.strange(weight) {
				h.strange.add(s.value)
			}
		}
	}
	return h
}

// strange reports whether a value may be what the server knows somebody by, and nobody can
// tell: badgeKey, memberRef. A tenantId is about something else, and a single letter is one of
// a few: joinPathCode A.
func (s said) strange(weight weight) bool {
	own := mask.Words(s.field)
	return (weight == unclear || weight == byPart || weight == byService) && len(s.value) > 1 &&
		len(own) > 0 && idEnds[own[len(own)-1]] && !anyOf(own, thingWords) && !outsideWords[strings.ToLower(s.value)]
}

// who is whom the request is about, by the best that it says of who somebody is: an e-mail
// address, an id, a login, a phone number. One that is new is a new account. One that is the
// same in every run may be somebody's, and then a new nickname next to it changes nothing.
// Next to a password, anything may be the login. Without one, a plain name may be on show
// only, and counts if there is nothing else. A header counts only if the rest says nothing.
//
// Without a password the server has to go by something else that proves who comes: a token, an
// id at another service, the code that went to a phone. If that is the same in every run,
// whoever has it may have been there before, whatever new address goes along with it. What the
// code to such a phone is doesn't matter: a test server takes any, or tells it.
func (h heard) who() called {
	none, by, password := names{}, h.by, h.password
	switch {
	case !password && by[byCode] != none && by[byPhone].same:
		return somebody
	case !password && by[byCode].same && h.given:
		return answered // whoever got that code
	case !password && (by[byCode].same && (by[byService].same || !by[byMail].fresh && !by[byPhone].fresh) || by[byKey].same || by[byOutside].same ||
		by[byService].same && h.asking.same || by[byMail].who() == somebody || by[byID].who() == somebody):
		return somebody
	case by[byMail].who() == somebody && (by[byID].fresh || by[byLogin].fresh), by[byMail].who() == newcomer && by[byID].same,
		!password && by[byPhone].same && by[byLogin].fresh, !password && h.header.same && (by[byMail].fresh || by[byLogin].fresh):
		// Something is new and something else is the same in every run. It depends on the server
		// which of the two counts.
		return nobody
	case by[byMail] != none:
		return by[byMail].who()
	case by[byID] != none:
		return by[byID].who()
	case by[byLogin] != none:
		return by[byLogin].who()
	case by[byTitle] != none && (password || by[byTitle].same):
		return by[byTitle].who()
	case by[byOutside] != none:
		return by[byOutside].who()
	case by[byPhone] != none:
		return by[byPhone].who()
	case by[byKey].same, by[byPart].same:
		return somebody
	case password && by[byName] != none:
		return by[byName].who()
	case password && by[unclear] != none:
		return by[unclear].who()
	case by[byDevice].same:
		return somebody
	case (by[byTitle].fresh || by[byName].fresh) && by[unclear] == none && !h.given && !h.asking.same:
		return newcomer
	}
	return h.header.who()
}

// about says whom a request of a sign-up is about, given those before it. A new name alone is
// enough only next to a password. Without one, whoever came with an id of Kakao or with a phone
// before is still the same person when they tell their address. And where something else is the
// same in every run and may be somebody's id, nobody can tell whether that or the new name
// counts.
func about(t domain.APITemplate, earlier ...domain.APITemplate) called {
	h := hear(t)
	who := h.who()
	if h.password || who != newcomer && who != nobody {
		return who
	}
	for _, before := range earlier {
		before.Headers = nil // they only say who asks, and that may be an admin
		if b := hear(before); !b.password && b.who() == somebody {
			return answered
		}
	}
	if h.strange.same || h.by[byDevice].same {
		return nobody
	}
	return who
}

// WrittenOut finds what a request of a teardown calls somebody if it is the same for everybody, such
// as the 7 in /users/7, and returns "" if there is nothing like that.
func WrittenOut(t domain.APITemplate) string {
	for _, s := range says(t) {
		if s.written() && s.place != inHeader && (s.weight() >= byPhone || s.counts()) {
			return s.value
		}
	}
	return ""
}

// counts reports whether a value is the number of whatever a request is about, and nothing says of
// what. At /users/delete, the 7 of {"idx": 7} is somebody, and that of {"reason": {"id": 7}} is not.
// Somebody it is as well in {"list": [{"idx": 7}]}, and in whatever else may only hold it.
func (s said) counts() bool {
	own := mask.Words(s.field)
	return len(own) > 0 && !slices.ContainsFunc(mask.Words(s.in), func(w string) bool {
		one := strings.TrimSuffix(w, "s")
		return whyWords[one] || (thingWords[w] || thingWords[one]) && one != "item"
	}) && !slices.ContainsFunc(own, func(w string) bool {
		return w == "key" || !numberWords[strings.TrimSuffix(w, "s")]
	})
}

// CalledBy reports whether a request calls somebody by a variable, as /users/{{.id}} does.
func CalledBy(t domain.APITemplate, name string) bool {
	in := blank(name)
	return WrittenOut(domain.APITemplate{Path: filled(t.Path, in, markOwn), PayloadTemplate: filled(t.PayloadTemplate, in, markOwn)}) == markOwn
}

// Numbered finds a name that only counts, such as user{{.userIndex}}@example.com, and returns
// "" if there is none. It is the same in the next run, so somebody may be called that. A
// password is no name if the request says in another way whom it is about, and neither is a
// header like X-Forwarded-For. What a newcomer has on show doesn't matter either.
func Numbered(t domain.APITemplate) string {
	all := says(t)
	who := hear(t).who()
	known := who == newcomer || slices.ContainsFunc(all, func(s said) bool { return strings.Contains(s.value, markAnswer) })
	for _, s := range all {
		weight := s.weight()
		switch {
		case !strings.Contains(s.value, markNumber), strings.Contains(s.value, markNew):
		case s.place == inHeader && weight == aside:
		case known && (mask.IsPassword(s.field) || s.place == inHeader && weight < byPhone), who == newcomer && weight < byPhone:
		default:
			return strings.NewReplacer(markNumber, "{{.userIndex}}", markAnswer, "…").Replace(s.value)
		}
	}
	return ""
}
