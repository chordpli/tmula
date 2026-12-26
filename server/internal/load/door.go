package load

import (
	"cmp"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/mask"
)

// Many web sites don't refuse a visitor who isn't signed in. They send them to the login
// page, which arrives with a 200, and to anybody who only looks at that number everything
// is fine. This file recognizes it.

// errLogin is the error of a step that was sent on to the login page.
var errLogin = domain.Tell(
	"the server sent the visitor to its login page",
	"서버가 로그인 화면으로 돌려보냈어요")

// sentToLogin returns the path of the login page at which a request ended up without having asked
// for it. It is "" if there is none.
func sentToLogin(req *http.Request, resp *http.Response) (page string) {
	landed := resp.Request.URL
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		// It leads to another host, where nobody follows; see sameHostRedirects.
		to, err := resp.Location()
		if err != nil {
			return ""
		}
		landed = to
	} else if resp.Request.Response == nil {
		return "" // it was answered where it was sent
	}
	method, asked := req.Method, req.URL.Path
	if !isPage(landed.Path) && (landed.Host == req.URL.Host || !isDoorHost(landed.Hostname())) {
		return ""
	}
	page = cmp.Or(landed.Path, "/")
	switch {
	case isLogin(method, asked):
		if landed.Path != asked && !turnedDown(landed) && !isForm(landed.Path) {
			return ""
		}
	case method == http.MethodGet && isDoor(asked):
		return "" // whoever asks for the login page gets it
	case aboutAccounts(method, asked) && !leadsBack(landed, asked):
		return ""
	}
	return page
}

// isDoor reports whether an address is the one where visitors sign in: /login,
// /users/sign_in, /member/loginForm.do?returnUrl=/order/list, /oauth2/authorize, /session/new.
func isDoor(address string) bool {
	path, _, _ := strings.Cut(address, "?")
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if saysLogin(seg) || saysSignIn(seg) || strings.EqualFold(seg, "authorize") {
			return true
		}
		switch strings.ToLower(bare(seg)) {
		case "auth", "saml", "cas":
			return true
		case "session", "sessions":
			if i+1 < len(segs) && strings.EqualFold(segs[i+1], "new") {
				return true
			}
		}
	}
	return false
}

// isPage reports whether an address is that of a login page. It may be called something that
// means another thing when it is a step of the journey: getLoginForm.do, login_id.php, loginMain.do.
func isPage(address string) bool {
	path, _, _ := strings.Cut(address, "?")
	return isDoor(path) || slices.ContainsFunc(strings.Split(path, "/"), func(seg string) bool {
		beside, may := mayBeLogin(seg)
		if !may || anyOf(beside, ofPages) || slices.ContainsFunc(beside, isShown) {
			return may
		}
		// loginUserId.do tells who has signed in, and loginIdCheck.do whether a name is free.
		return !slices.ContainsFunc(beside, func(w string) bool { return w != "id" && !ofLogins[w] })
	})
}

// isLogin reports whether visitors sign in with a request: POST /login, /member/login_ok.php,
// /auth/callback, and not what they do at such an address later on: /auth/logout, /auth/refresh,
// /auth/unregister.
func isLogin(method, address string) bool {
	path, _, _ := strings.Cut(address, "?")
	end := max(0, strings.LastIndex(path, "/"))
	return method == http.MethodPost && signsInAt(path) >= likely && !managesAccounts(method, path) && !SaysDelete(method, path) &&
		(signsInAt(path[:end]) != likely || !anyOf(mask.Words(path[end:]), afterwards))
}

// IsLogin reports whether people sign in with a step of the journey.
func IsLogin(t domain.APITemplate) bool { return isLogin(t.Method, t.Path) || MaySignInAsOne(t) }

// bare is a part of a path without what kind of a file it is: auth for auth.do.
func bare(seg string) string { return strings.TrimSuffix(seg, path.Ext(seg)) }

// saysLogin reports whether a part of a path is called after a login: userLogin, loginForm.do.
func saysLogin(seg string) bool {
	beside, says := besideLogin(seg, "log")
	return says && !anyOf(beside, aboutLogins)
}

// saysSignIn does the same for words that may mean something else: people sign in at an
// event, too.
func saysSignIn(seg string) bool {
	beside, says := besideLogin(seg, "sign")
	return (says || slices.Contains(beside, "sso")) && !anyOf(beside, aboutLogins)
}

// mayBeLogin is less strict than saysLogin, and returns what stands next to the login.
func mayBeLogin(seg string) (beside []string, may bool) {
	beside, says := besideLogin(seg, "log")
	return beside, says && !slices.ContainsFunc(beside, func(w string) bool { return aboutLogins[w] && !eitherWay[w] })
}

// isShown reports whether a word in the name of a page says that it is one.
func isShown(w string) bool {
	return w == "view" || strings.HasSuffix(w, "form") || strings.HasSuffix(w, "page")
}

var (
	// aboutLogins are the words next to a login that make it something that people have after
	// it, or want to know about it: loginSuccess, getLoginInfo, /mypage/loginHistory.do.
	aboutLogins = words(`s info information history histories log logs list record records count stat stats status state
		success ok complete completed done result main home get is find my last recent daily time date extend keep id ids
		device devices event bonus reward point notice how util`)
	// eitherWay are those of them that a login may have, too: login_ok.php takes what is in the
	// form of some sites, and on others it is what people see next.
	eitherWay = words(`ok main home get my id`)
	// ofPages are those that make it a page. Whoever hasn't signed in sees a login there.
	ofPages = words(`main home`)
	// afterwards are what people do at /auth once they have signed in.
	afterwards = words(`refresh revoke session log me check`)
)

// besideLogin finds a login in a part of a path, or with "sign" for a first word a sign-in,
// and returns the other words there: member and proc for memberLoginProc.
func besideLogin(seg, first string) (beside []string, says bool) {
	own := mask.Words(seg)
	for i := 0; i < len(own); i++ {
		w := own[i]
		if w == first && i+1 < len(own) && (own[i+1] == "in" || own[i+1] == "on") {
			says = true
			i++
			continue
		}
		before, after := "", ""
		switch {
		case w == first+"on", w == "로그인" && first == "log":
		case strings.HasPrefix(w, "login") && first == "log":
			after = w[len("login"):]
		case strings.HasSuffix(w, first+"in") && (first == "log" || w == "signin"):
			before = strings.TrimSuffix(w, first+"in")
		default:
			beside = append(beside, w)
			continue
		}
		says = true
		for _, rest := range []string{before, after} {
			if rest != "" {
				beside = append(beside, rest)
			}
		}
	}
	return beside, says
}

// isDoorHost does the same for a host that has nothing else to do: sso.example.com.
func isDoorHost(host string) bool {
	first, _, more := strings.Cut(strings.ToLower(host), ".")
	return more && slices.Contains([]string{"login", "signin", "sso", "auth", "accounts", "idp"}, first)
}

// aboutAccounts reports whether a request signs out or up, or does something else that ends
// at the login page when all is well. A page like /account does not: it is what people have
// to sign in for. Nor does /check-out or /orders/confirm.
func aboutAccounts(method, path string) bool {
	return managesAccounts(method, path) ||
		slices.ContainsFunc(mask.Words(path), func(w string) bool { return w == "oauth" || w == "oauth2" })
}

// managesAccounts is the same without what may be a login: POST /oauth/token.
func managesAccounts(method, path string) bool {
	if signsUp(method, path) {
		return true
	}
	if loginPassword.MatchString(path) {
		return false
	}
	own := mask.Words(strings.ToLower(path))
	for _, w := range own {
		switch w {
		case "password", "passwd", "비밀번호":
			return true
		case "verify", "confirm", "activate", "invite", "reset":
			if anyOf(own, peoples) || len(own) == 1 {
				return true
			}
		}
	}
	parts := wordsIn(path)
	last := own[max(0, len(own)-1):]
	switch {
	case SignsOut(path), allOf(parts, ofAccounts, ofForms) && slices.Contains(parts, "auth") && anyOf(parts, mailWords):
		return true
	case method == http.MethodPost:
		return allOf(parts, ofAccounts, ofForms) && anyOf(parts, ofAccounts) && ofPeople(parts) || anyOf(last, mailWords) && !hasLogin(path)
	}
	return method == http.MethodDelete && (slices.Contains(last, "session") || slices.Contains(last, "sessions"))
}

// loginPassword matches the address that takes the password of a login, and changes nothing.
var loginPassword = regexp.MustCompile(`(?i)(log|sign)[-_]?in/passw(or)?d/?$`)

// SignsOut reports whether people leave with a request to an address: /logout, /users/sign_out.
func SignsOut(address string) bool {
	path, _, _ := strings.Cut(address, "?")
	own := mask.Words(path)
	for i, w := range own {
		switch w {
		case "logout", "signout", "logoff", "로그아웃":
			return true
		case "out", "off":
			if i > 0 && (own[i-1] == "sign" || own[i-1] == "log") {
				return true
			}
		}
	}
	return false
}

// SaysDelete reports whether the address of a request says that something is deleted, or that people
// give up something. In a teardown, and where they sign in, that can only be their account:
// /member/leaveProc.do, /me/withdraw, /auth/unregister.
func SaysDelete(method, address string) bool {
	path, _, _ := strings.Cut(address, "?")
	return domain.Deletes(method, path, "") || givesUp(wordsIn(path))
}

// givesUp reports whether the words of a path say that somebody leaves a site for good. A lot more
// is closed there, so nothing else may stand next to that word: /account/close, /users/closeAccount,
// and not /me/orders/7/close.
func givesUp(parts []string) bool {
	return anyOf(parts, leaving) || slices.Contains(parts, "close") && ofSelf(parts) &&
		!slices.ContainsFunc(parts, func(w string) bool {
			return w != "close" && w != "v" && !ofForms[w] && !ofOneself[w] && !general[w] && strings.Trim(w, "0123456789") != ""
		})
}

// ofSelf reports whether a path is about people, or about whoever asks.
func ofSelf(parts []string) bool { return ofPeople(parts) || anyOf(parts, ofOneself) }

// Deletes reports whether a step of a journey deletes something or closes the account of whoever
// sends it. A test must not do either unasked. operation is what somebody has called it, if
// anybody has: deleteUser. Money is withdrawn as well, and one can leave a room, so it has to be
// about people.
func Deletes(method, address, operation string) bool {
	if domain.Deletes(method, address, operation) {
		return true
	}
	closes := func(parts []string) bool { return givesUp(parts) && ofSelf(parts) }
	path, _, _ := strings.Cut(address, "?")
	return !strings.EqualFold(method, http.MethodGet) && (closes(wordsIn(path)) || closes(wordsIn(operation)))
}

// ofPeople reports whether the words of a path are about the people who come. What is written
// next to a mail is a mail, and what is withdrawn from an account is money.
func ofPeople(parts []string) bool {
	return anyOf(parts, persons) || anyOf(parts, peoples) && !anyOf(parts, ofAnything)
}

// signsUp reports whether people make an account with a request.
func signsUp(method, path string) bool {
	own := mask.Words(strings.ToLower(path))
	whose := anyOf(own, peoples)
	for i, w := range own {
		switch w {
		case "register", "registration", "signup", "회원가입", "가입":
			return true
		case "up":
			if i > 0 && own[i-1] == "sign" {
				return true
			}
		case "join":
			if whose || len(own) == 1 {
				return true
			}
		}
	}
	parts := wordsIn(path) // joinProc is two words
	if slices.Contains(parts, "signup") {
		return true
	}
	// A product is registered, too, and something in the cart of a member is saved.
	if method != http.MethodPost || len(own) == 0 {
		return false
	}
	return allOf(parts, ofAccounts, ofForms) && (slices.Contains(parts, "join") || ofPeople(parts) && anyOf(parts, toMake)) ||
		peoples[own[len(own)-1]] && !mailWords[own[len(own)-1]] && !slices.Contains(own, "my") && !hasLogin(path)
}

// hasLogin reports whether a part of a path is called after a login or a session, whatever
// follows it: /sign-in/email, /account/sessions/email.
func hasLogin(path string) bool {
	return slices.ContainsFunc(strings.Split(path, "/"), func(seg string) bool {
		return saysLogin(seg) || saysSignIn(seg) || seg == "session" || seg == "sessions"
	})
}

// wordsIn are the words of a path without the numbers behind them: join and step for /join/step3.
func wordsIn(path string) []string {
	own := mask.Words(path)
	for i, w := range own {
		own[i] = cmp.Or(strings.TrimRight(w, "0123456789"), w)
	}
	return own
}

var (
	peoples = words(`user users member members account accounts email mail`)
	// persons are those of them that are nothing else, and ofAnything what people do with the rest.
	persons    = words(`user users usr member members mber mbr mb`)
	ofAnything = words(`save write add withdraw withdrawal`)
	// ofAccounts are what people do to an account without having signed in: /member/insertMember.do,
	// /user/userRegist.do, /member/findPw.do. Nobody has to after joinProc or updatePw either.
	ofAccounts = words(`join insert regist register registration save write add create find leave withdraw withdrawal
		secession password passwd pwd pw`)
	leaving = words(`leave withdraw withdrawal secession resign deactivate 탈퇴`)
	// ofOneself are the words next to which nobody leaves anything but the site.
	ofOneself = words(`me my mypage auth secession 탈퇴`)
	// toMake are those of ofAccounts that make one.
	toMake = words(`join insert regist register registration save write add create`)
	// ofForms are the words that say nothing more about it.
	ofForms = words(`user users usr member members mber mbr mb account accounts email mail auth id change update modify
		reset new proc process action ok do form step submit complete check php jsp asp aspx html api web app mobile 1 2 3 4 5`)
)

// leadsBack reports whether a login page remembers where the visitor wanted to go:
// /login?next=/logout. That is a page for the signed in, whatever its name.
func leadsBack(landed *url.URL, path string) bool {
	if path == "" || path == "/" {
		return false
	}
	for _, vs := range landed.Query() {
		if slices.ContainsFunc(vs, func(v string) bool { return strings.Contains(v, path) }) {
			return true
		}
	}
	return false
}

// isForm reports whether a path is that of the page where a login begins, and neither a further
// part of it nor what comes next: /member/loginForm.do, /login.php and /sessions/new, but not
// /login/password, /login/otpForm or /loginMain.do.
func isForm(path string) bool {
	path = strings.TrimRight(path, "/")
	last := path[strings.LastIndex(path, "/")+1:]
	beside, may := mayBeLogin(bare(last))
	if saysSignIn(last) {
		beside, may = besideLogin(bare(last), "sign")
	}
	return may && (allOf(beside, general, nil) || slices.ContainsFunc(beside, isShown)) || strings.EqualFold(last, "new") && isDoor(path)
}

// turnedDown reports whether an address tells of an error: /login?error, /loginFail.do.
func turnedDown(landed *url.URL) bool {
	values, _ := url.ParseQuery(landed.RawQuery)
	text := landed.Path[strings.LastIndex(landed.Path, "/")+1:]
	for name, vs := range values {
		text += " " + name + " " + strings.Join(vs, " ")
	}
	text = strings.ToLower(text)
	return strings.Contains(text, "error") || strings.Contains(text, "fail") || strings.Contains(text, "invalid")
}

// atOnce is how many requests a page may send at the same time. Each of them ends at the login
// page then, and the visitor sees it once.
const atOnce = 3

// samePage reports whether a step asks for the page of this path, or for it in another language:
// /ko/login and /en/login.
func samePage(step, page string) bool {
	name := func(address string) string {
		address, _, _ = strings.Cut(address, "?")
		address, _, _ = strings.Cut(address, ";") // a session may follow
		return strings.ToLower(path.Base(address))
	}
	return isOneOf(step, page) || name(step) == name(page)
}

// beforeLogin returns a test for the steps of a visit at which all is well when the server sends
// the visitor to its login page: they sign in further on, or that page is what they see next.
// It has to be the very same. What a site asks for on each of its pages, such as
// /api/auth/session or /member/loginCheck.do, shows them nothing.
// What other visitors do on their way through the journey doesn't matter. ways are those from
// one step to another, for a visit that is cut off before its next one.
func beforeLogin(path []domain.ID, steps map[domain.ID]domain.APITemplate, ways []domain.Edge) func(at int, page string) bool {
	signsIn := slices.IndexFunc(path, func(id domain.ID) bool {
		t, sends := steps[id]
		return sends && isLogin(t.Method, t.Path)
	})
	return func(at int, page string) bool {
		if at < signsIn {
			return true
		}
		opens := func(id domain.ID) bool {
			t, sends := steps[id]
			return sends && t.Method == http.MethodGet && isPage(t.Path) && samePage(t.Path, page)
		}
		sent := 0
		for _, id := range path[at+1:] {
			t, sends := steps[id]
			if !sends {
				continue
			}
			if sent++; opens(id) {
				return true
			}
			if sent == atOnce || managesAccounts(t.Method, t.Path) { // whoever signs out sees that page as well
				return false
			}
		}
		return slices.ContainsFunc(ways, func(way domain.Edge) bool { return way.From == path[len(path)-1] && opens(way.To) })
	}
}
