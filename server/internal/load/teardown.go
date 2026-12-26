package load

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/mask"
)

// A teardown deletes the account that a visitor has signed up for, and never anybody else's. A
// request says whose account it is about, as DELETE /users/{{.subject}} does, or it is about
// whoever sends it, as DELETE /me is. Then all depends on whom the server takes the visitor for.
// As long as nobody else is in sight, that is the visitor. After an admin has logged in, or
// with a key in the request, only the server knows. So it is asked, and if it doesn't answer
// with the visitor, the account stays where it is. Nobody thinks of everything, so the first
// visitor asks in any case, and where somebody else turns up, everybody does. So does everybody
// with a session: whoever has logged in on the journey may have it by now.

// Teardown walks a flow that deletes the account of u once. It stops with an error where a step
// may be about somebody else's account.
func (r *Runner) Teardown(ctx context.Context, g domain.ScenarioGraph, nodeTmpl map[domain.ID]domain.APITemplate, start domain.ID, maxSteps int, u VirtualUser, seed int64) error {
	by := r.newSender(u.Vars[VisitorVar], "token", u.Cred.Names)
	by.subject, by.others = u.Vars["subject"], u.Cred.Others
	by.own["subject"], by.own["token"] = by.subject != "", by.others == ""
	by.session = len(u.Cred.Cookies) > 0
	_, _, err := r.runOnce(ctx, g, nodeTmpl, start, maxSteps, u, seed, by)
	if err == nil {
		return nil
	}
	var no Refusal
	if by.others == "" && (!errors.As(err, &no) || no.Status >= 500) { // nobody knows what became of the last request
		if _, may := letsIn(whatItSays(r.asSent(by.last)), by.own, false, brought{true, true}); may {
			by.others = by.last.Name()
		}
	}
	if by.others != "" {
		return letIn{err, by.others}
	}
	return err
}

// letIn is the error of a teardown in which somebody else may have logged in. Many servers let them
// have the session of the visitor, so the next try may start as that person.
type letIn struct {
	error
	others string
}

func (e letIn) Unwrap() error { return e.error }

// LetIn is what may have let them in.
func (e letIn) LetIn() string { return e.others }

// These are why a teardown goes no further.
var (
	errOthers = domain.Tell(
		"the visitor's e-mail address or login isn't next to what it has found, so that may be somebody else's. "+
			"Check that the address finds nobody but the visitor, or take the id out of the answer to the sign-up and use {{.subject}}",
		"찾은 값 옆에 방문자의 이메일이나 아이디가 없어서 다른 사람의 것일 수 있어요. "+
			"방문자 한 사람만 찾는 주소인지 확인하거나, 가입한 답에서 id를 꺼내 {{.subject}}로 쓰세요")
	errNoToken = domain.Tell(
		"there is no {{.token}} to send with it, and without one the server may take the visitor for somebody else",
		"함께 보낼 {{.token}} 값이 없어요. 그대로 보내면 서버가 방문자를 다른 사람으로 볼 수도 있어요")
)

// errEmpty is the error of a step that has found nothing under a name, although t needs it.
func errEmpty(name string, t domain.APITemplate) error {
	return domain.Tell(
		fmt.Sprintf("{{.%s}} is empty in its answer, and with nothing there %s may be about all there are", name, t.Name()),
		fmt.Sprintf("답에 {{.%s}} 값이 비어 있어요. 그대로 보내면 %s 요청이 전체를 뜻할 수도 있어요", name, t.Name()))
}

// look is what a server has said to the question whom it takes the visitor for.
type look struct {
	at  string // the request that asked, or "" if there was none
	who called // the visitor is a newcomer, anybody else somebody, and with nobody it hasn't told
}

// advice is what helps where the server may take the visitor for somebody else.
type advice int

const (
	byLook  advice = iota // have the server show who is logged in
	byToken               // the login of somebody else stands in the step itself
	without               // or a key does, or the server has been asked already
	byIDOnly
)

// errWho is the error of a step that is about whoever sends it, when that is somebody else or may be,
// because of what is named. seen is what the server says to that.
func errWho(others string, seen look, help advice) error {
	const address, addressKo = " into the address, as in DELETE /users/{{.subject}}", "DELETE /users/{{.subject}}처럼 주소에 {{.subject}}를 쓰"
	en := fmt.Sprintf("the server may take the visitor for somebody else because of %s, and then their account would be gone.", others)
	ko := fmt.Sprintf("%s 때문에 서버가 방문자를 다른 사람으로 볼 수 있어요. 그러면 그 사람의 계정이 지워져요.", others)
	switch {
	case seen.who == somebody:
		en = fmt.Sprintf("the answer to %s shows somebody else, and it is their account that would be gone.", seen.at)
		ko = fmt.Sprintf("%s 답에 방문자가 아닌 다른 사람이 나왔어요. 이대로면 그 사람의 계정이 지워져요.", seen.at)
		if others != seen.at {
			en += fmt.Sprintf(" That may be because of %s.", others)
			ko += fmt.Sprintf(" %s 때문일 수 있어요.", others)
		}
	case seen.at != "":
		en += fmt.Sprintf(" tmula asked with %s, but couldn't find the visitor's e-mail address or login in the answer.", seen.at)
		ko += fmt.Sprintf(" %s로 물어봤지만 답에서 방문자의 이메일이나 아이디를 찾지 못했어요.", seen.at)
	}
	switch {
	case help == byToken:
		en += " Write {{.token}} there instead, or {{.subject}}" + address
		ko += " 그 자리에 {{.token}}을 쓰거나, " + addressKo + "세요"
	case help == byIDOnly:
		en += " Write {{.subject}}" + address
		ko += " " + addressKo + "세요"
	case others == seen.at:
		en += " Write {{.subject}}" + address + ", or check that the sign-up gets a token or a cookie of the visitor's own"
		ko += " " + addressKo + "거나, 가입할 때 방문자 자신의 토큰이나 쿠키를 받는지 확인하세요"
	case seen.at != "", help == without:
		en += " Write {{.subject}}" + address + fmt.Sprintf(", or take out %s if you don't need it", others)
		ko += " " + addressKo + fmt.Sprintf("거나, 없어도 된다면 %s 부분을 빼세요", others)
	default:
		en += " Write {{.subject}}" + address + ", or put a step before this one that shows who is logged in, such as GET /me, with the same headers"
		ko += " " + addressKo + "거나, GET /me처럼 누가 로그인했는지 보여 주는 단계를 같은 헤더로 바로 앞에 넣으세요"
	}
	return domain.Tell(en, ko)
}

// sender is what a sign-up or a teardown knows of whoever the server takes the visitor for.
type sender struct {
	runner  *Runner
	visitor string            // the name under which the account was made
	fields  []string          // where the sign-up has told the server that name: email, loginId
	subject string            // what the server calls it, if that is known
	token   string            // the variable that has the token of whoever is logged in
	own     map[string]bool   // the values that only the visitor has
	found   map[string]lookup // and what the answers have brought besides
	others  string            // what may have let somebody else in, or "" if nobody is in sight
	shown   string            // the login with which the server has shown the visitor, see loginOf
	seen    look              // what the last step that showed who is logged in has shown
	gone    bool              // a step has deleted the account, by its name or because it says so
	named   bool              // the step that is due names the account
	session bool              // the visitor comes with cookies
	last    domain.APITemplate
}

func (r *Runner) newSender(visitor, token string, fields []string) *sender {
	return &sender{runner: r, visitor: visitor, fields: fields, token: token, own: map[string]bool{VisitorVar: true}, found: make(map[string]lookup)}
}

// signedUpAs lists the fields in which a sign-up tells the server what the visitor is called: email,
// loginId. A nickname may become another one, and an id a number.
func signedUpAs(steps map[domain.ID]domain.APITemplate) (fields []string) {
	for _, t := range steps {
		for _, s := range says(domain.APITemplate{Path: filled(t.Path, visitorIn, markOwn), PayloadTemplate: filled(t.PayloadTemplate, visitorIn, markOwn)}) {
			if is := s.weight(); s.place == inBody && strings.Contains(s.value, markOwn) && (is == byMail || is == byLogin || is == byTitle) {
				fields = append(fields, s.field)
			}
		}
	}
	return fields
}

// lookup is where a value was found, and whether it is at least about something of the visitor's.
// others is what may have let somebody else in by then.
type lookup struct {
	step   domain.APITemplate
	theirs bool
	others string
}

// may makes sure that a step does nothing to anybody else, and returns why it may not be sent.
// later are the steps after it.
func (by *sender) may(ctx context.Context, id domain.ID, t domain.APITemplate, later []domain.APITemplate, req RenderedRequest) error {
	if uses(t, "token") && req.vars["token"] == "" {
		return at(t, errNoToken)
	}
	if Helps(t, later) {
		return nil
	}
	t = by.runner.asSent(t)
	names, said := by.names(t)
	by.named = names
	for _, name := range slices.Sorted(maps.Keys(by.found)) {
		from, who := by.found[name], CalledBy(t, name)
		switch {
		case !who && !decides(t, name, names):
		case req.vars[name] == "":
			return at(from.step, errEmpty(name, t))
		case !who && from.theirs:
		case !who && from.others != "":
			return at(from.step, errWho(from.others, look{}, byLook))
		default:
			return at(from.step, errOthers)
		}
	}
	by.gone = by.gone || said || saysDelete(t)
	theirs := asTheirs(t, by.own)
	others, help := by.others, byLook
	if where := ofStranger(theirs); others == "" && where != "" {
		if others, help = where, without; HoldsLogin(where) && !uses(t, "token") {
			help = byToken
		}
	}
	if others == "" && WrittenOut(theirs) != "" {
		others, help = t.Name(), byIDOnly
	}
	known := by.runner.asked.Load() && !by.runner.strange.Load() && !by.session
	if names || by.shown == loginOf(req) || others == "" && known {
		return nil
	}
	seen, err := by.ask(ctx, id, t, req)
	by.runner.asked.Store(true)
	switch {
	case seen.who == somebody:
		by.runner.strange.Store(true)
	case seen.who == newcomer, others == "":
		return nil
	case err != nil:
		return err
	case seen.at == "" && by.seen.who != newcomer:
		seen = by.seen
	}
	return at(t, errWho(cmp.Or(others, seen.at), seen, help))
}

// isOver reports whether nothing is left to do but a logout, or a last look once the account is gone.
// What becomes of that doesn't matter any more.
func (by *sender) isOver(t domain.APITemplate, later []domain.APITemplate) bool {
	return (by.gone || SignsOut(t.Path)) && !acts(t) && !slices.ContainsFunc(later, acts)
}

// wasGone reports whether a step has failed only because one before it has deleted the account already.
func (by *sender) wasGone(err error) bool {
	var no Refusal
	return by.named && errors.As(err, &no) && (no.Status == http.StatusNotFound || no.Status == http.StatusGone)
}

// decides reports whether a value may say what a request is about: it is in its path, or in a field
// that isn't there for something else, such as a token of the form. In a request that names the
// visitor, only the path counts.
func decides(t domain.APITemplate, name string, namesVisitor bool) bool {
	in := blank(name)
	path, _, _ := strings.Cut(t.Path, "?")
	if in.MatchString(path) || namesVisitor {
		return in.MatchString(path)
	}
	t = domain.APITemplate{Path: filled(t.Path, in, markOwn), PayloadTemplate: filled(t.PayloadTemplate, in, markOwn)}
	return slices.ContainsFunc(says(t), func(s said) bool {
		return strings.Contains(s.value, markOwn) && s.weight() != byCode && !saysLittle(s.field)
	})
}

// acts reports whether a step does more than look at something, or let somebody in or out.
func acts(t domain.APITemplate) bool {
	path := withoutBlanks(t.Path)
	return !SignsOut(path) && (t.Method != http.MethodGet || saysDelete(t)) &&
		(t.Method != http.MethodDelete || !hasLogin(path[strings.LastIndex(strings.TrimRight(path, "/"), "/")+1:]))
}

// saysDelete is SaysDelete with what stands in the query, GET /member.php?act=leave, or in a field of
// the body that says what to do: mode=leave, or _method=delete, as a form can only send a POST.
func saysDelete(t domain.APITemplate) bool {
	path, query, _ := strings.Cut(filledIn.ReplaceAllString(t.Path, ""), "?")
	return SaysDelete(t.Method, path) || slices.ContainsFunc(inForm(query), func(s said) bool {
		return SaysDelete(http.MethodGet, "/"+s.field) || SaysDelete(http.MethodGet, "/"+s.value)
	}) || slices.ContainsFunc(says(domain.APITemplate{PayloadTemplate: t.PayloadTemplate}), func(s said) bool {
		return whatToDo[strings.TrimPrefix(strings.ToLower(s.field), "_")] && SaysDelete(http.MethodGet, "/"+s.value)
	})
}

var whatToDo = words(`method act action mode cmd command`)

// Helps reports whether a step of a teardown is only there for those later on: somebody logs in or
// out, or it looks at something, or it brings what they need. If none of those says that it deletes
// something, nor whose it is, a page may be the one that does, whatever it is called: GET /me/bye.
func Helps(t domain.APITemplate, later []domain.APITemplate) bool {
	switch {
	case !acts(t):
		return t.Method != http.MethodGet || ofWhoAsks(t.Path) || slices.ContainsFunc(later, func(after domain.APITemplate) bool {
			return saysDelete(after) || acts(after) && !IsLogin(after) && (uses(after, "subject") || uses(after, VisitorVar))
		})
	case saysDelete(t):
		return false
	}
	return IsLogin(t) || slices.ContainsFunc(later, func(after domain.APITemplate) bool {
		return acts(after) && slices.ContainsFunc(brings(t), func(name string) bool { return uses(after, name) })
	})
}

// names reports whether a request names the visitor, and whether that makes sure that it is about
// them, whoever sends it. An address does, if they are in it. In a body, people type their e-mail
// address once more, and still POST /account/delete, POST /member/withdraw and DELETE /users may
// delete whoever asks. So that only counts at an address for admins or for tests. Elsewhere it takes
// the id of one out of many, without a password: POST /users/delete {"id": …}. After a question mark
// nobody types anything, so that picks one of many as well: DELETE /users?email=….
func (by *sender) names(t domain.APITemplate) (sure, said bool) {
	t = asTheirs(t, by.own)
	at := wordsIn(withoutBlanks(t.Path))
	path, query, _ := strings.Cut(marked(t.Path), "?")
	switch {
	case anyOf(at, selfWords):
		return false, false
	case strings.Contains(path, markNew):
		return true, true
	}
	one := givesUp(at) || slices.Contains(at, "unregister") || anyOf(at, onePerson)
	if anyOf(at, staffWords) {
		one = t.Method == http.MethodDelete && len(at) > 0 && onePerson[at[len(at)-1]]
	}
	open, typed, id := anyOf(at, staffWords) || anyOf(at, testWords), false, false
	if t.Method == http.MethodDelete && WrittenOut(t) == "" { // DELETE /users?id=7&email=… is about 7
		for _, s := range inForm(query) {
			if s.theirs() && s.weight() >= byPhone {
				open, said = true, true
			}
		}
	}
	for _, s := range says(whatItSays(t)) {
		is, weight := s.value == markNew && idEnds[strings.TrimSuffix(lastWord(s.field), "s")], s.weight()
		typed = typed || mask.IsPassword(s.field)
		if s.theirs() && (weight >= byPhone || is && (weight == unclear || weight == byPart)) {
			said, id = true, id || is
		}
	}
	return !one && said && (open || id && !typed), said
}

func lastWord(name string) string {
	own := mask.Words(name)
	if len(own) == 0 {
		return ""
	}
	return own[len(own)-1]
}

var (
	// onePerson are the words for whoever asks if no id follows: DELETE /account.
	onePerson = words(`user usr member mbr mb account acct customer profile 회원 계정`)
	// aboutWho say no more than who that is: /api/v1/users/me/info, /auth/session, /dev/me.
	aboutWho = words(`current session profile userinfo principal identity info information detail details data status check get
		json php do jsp v dev develop development test testing staging stage prod production`)
)

// ofWhoAsks reports whether an address shows whoever asks: /me, /api/v1/account, /auth/session. An
// admin sees the visitor at /admin/users/latest as well.
func ofWhoAsks(path string) bool {
	at := wordsIn(path)
	return path == withoutBlanks(path) &&
		!slices.ContainsFunc(at, func(w string) bool { return !selfWords[w] && !onePerson[w] && !aboutWho[w] && !general[w] }) &&
		slices.ContainsFunc(at, func(w string) bool { return selfWords[w] || onePerson[w] || w == "session" || w == "userinfo" })
}

// ask has the server tell whom it takes the visitor for. What is deleted at an address can be
// looked at there, and with the same login that shows who is meant. Nobody asks where a look may do
// something, or anybody else may turn up.
func (by *sender) ask(ctx context.Context, id domain.ID, t domain.APITemplate, req RenderedRequest) (look, error) {
	path, _, _ := strings.Cut(t.Path, "?")
	asks := t
	asks.Method = http.MethodGet
	if t.Method == http.MethodGet || t.Method == http.MethodPost || !ofWhoAsks(path) || acts(asks) {
		return look{}, nil
	}
	t = asks
	req.Method, req.Body, req.Headers = t.Method, nil, maps.Clone(req.Headers)
	maps.DeleteFunc(req.Headers, func(name, _ string) bool {
		name = strings.ToLower(name)
		return strings.HasPrefix(name, "content-") || strings.Contains(name, "method") || name == "cache-control"
	})
	req.Headers["Cache-Control"] = "no-cache" // what somebody was told before may not be true any more
	resp, err := by.runner.signIn(ctx, id, req, false)
	switch {
	case errors.Is(err, errLogin):
		return look{at: t.Name()}, nil
	case err != nil:
		return look{}, at(t, err)
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return look{}, refused(t, resp)
	case resp.StatusCode >= 300:
		return look{at: t.Name()}, nil
	}
	return look{t.Name(), by.whoAsks(jsonOf(resp.Body))}, nil
}

// loginOf is what a request says of who sends it. The cookies that the server has set aren't in it.
func loginOf(req RenderedRequest) string {
	out := "as"
	for _, l := range loginsOf(domain.APITemplate{Method: req.Method, Path: req.URL, Headers: req.Headers, PayloadTemplate: string(req.Body)}) {
		out += "\n" + strings.ToLower(l.where) + ": " + l.value
	}
	return out
}

// brings lists the names of what a step takes out of the answer.
func brings(t domain.APITemplate) (names []string) {
	for name := range t.Extract {
		names = append(names, strings.TrimSpace(name))
	}
	return names
}

// saw notes what a step has made of the visitor, and whose the values are that it has brought. got
// is what they go on with.
func (by *sender) saw(t domain.APITemplate, req RenderedRequest, body []byte, got brought) {
	t = by.runner.asSent(t)
	got.token = got.token || by.token != "" && slices.Contains(brings(t), by.token)
	where, may := letsIn(t, by.own, by.shown == loginOf(req), got)
	if may {
		by.others = because(by.others, t, where)
	}
	if may || SignsOut(t.Path) {
		by.shown = ""
	}
	path, _, _ := strings.Cut(t.Path, "?")
	asks := t.Method == http.MethodGet && ofWhoAsks(path)
	if asks && !by.looksFor(t) {
		by.seen = look{t.Name(), by.whoAsks(jsonOf(body))}
		switch by.seen.who {
		case newcomer:
			by.shown = loginOf(req)
		case somebody:
			by.others, by.shown = cmp.Or(by.others, by.seen.at), ""
		}
	}

	sure := by.others == "" || by.shown == loginOf(req)
	if got.token && by.token == "" {
		by.own["token"] = sure // a later step of the sign-up may send it
	}
	theirs := asTheirs(t, by.own)
	_, key := hasKey(theirs)
	speaks := speaks(theirs) && !key
	values, _ := ExtractVariables(body, t.Extract)
	for name, from := range t.Extract {
		name = strings.TrimSpace(name)
		value := values[name]
		is := value != "" && (value == by.subject || by.isTheirs(t, from, body) || ofThem(from) && (sure && asks || speaks && (IsLogin(t) || SignsUp(t))))
		if name == by.token {
			is = sure
		}
		delete(by.found, name)
		if by.own[name] = is; !is {
			by.found[name] = lookup{t, sure && !by.looksFor(t) && !ofOthers(withoutBlanks(path)), by.others}
		}
	}
}

// isTheirs reports whether what a path takes out of an answer is the visitor's for sure. The
// address says whose it is, or the visitor is named next to it. Many a server ignores what it
// doesn't know, and answers with everybody: with GET /users?q={{.visitor}} the id of whoever came
// first was taken, and their account was gone.
func (by *sender) isTheirs(t domain.APITemplate, path string, body []byte) bool {
	address, _, _ := strings.Cut(marked(asTheirs(t, by.own).Path), "?")
	if strings.Contains(address, markNew) {
		return true
	}
	if inList(path) {
		return shows(body, path, by.visitor) || showsID(body, path, by.subject, askedBy(t)...)
	}
	above := ""
	if i := strings.LastIndex(path, "."); i > 0 {
		above = path[:i]
	}
	around, err := lookupJSONPath(jsonOf(body), above)
	return err == nil && by.whoIs(around) == newcomer
}

// ofThem reports whether a path leads to something of the person whom an answer is about, and not of
// somebody else in it: to data.user.id, and not to data.user.manager.id or friends.0.id.
func ofThem(path string) bool {
	return allOf(wordsIn(path[:max(0, strings.LastIndex(path, "."))]), wrappers, onePerson)
}

// looksFor reports whether a step asks for somebody or something of the visitor's. Not every server
// answers what it was asked.
func (by *sender) looksFor(t domain.APITemplate) bool {
	return slices.ContainsFunc(says(asTheirs(whatItSays(t), by.own)), func(s said) bool { return s.theirs() && s.weight() != byKey })
}

// ofOthers reports whether an address is that of a list of people: /users, /admin/members/recent,
// /member/list.do. What is at /user/workspaces belongs to whoever asks.
func ofOthers(path string) bool {
	at := wordsIn(path)
	many := func(w string) bool { return strings.HasSuffix(w, "s") && whoWords[strings.TrimSuffix(w, "s")] }
	return !anyOf(at, selfWords) && (slices.ContainsFunc(at, many) || anyOf(at, staffWords) || anyOf(at, whoWords) && anyOf(at, listWords))
}

// listWords are in the address of a list, or of one of those on it.
var listWords = words(`list lists search find lookup select query all latest recent last first newest random 목록 검색`)

// jsonOf reads an answer. It is nil if that is no JSON.
func jsonOf(body []byte) any {
	var root any
	doc := json.NewDecoder(bytes.NewReader(body))
	doc.UseNumber()
	if doc.Decode(&root) != nil {
		return nil
	}
	return root
}

// whoIs tells whom an answer is about, see look. An admin may see the visitor among others, in a
// list or as whoever came last, so they have to be in a field that says who somebody is, and in
// nothing else than what an answer is wrapped in. A short number proves nothing: admins may be
// counted from 1, too. It is somebody else if a field has another name in it than the visitor has
// signed up with there.
func (by *sender) whoIs(answer any) (who called) {
	fields, _ := answer.(map[string]any)
	for name, value := range fields {
		own, text := wordsIn(name), strings.ToLower(fmt.Sprint(value))
		is := nobody
		switch value.(type) {
		case map[string]any:
			if allOf(own, wrappers, onePerson) {
				is = by.whoIs(value)
			}
		case string, json.Number:
			says := len(own) > 0 && !slices.ContainsFunc(own, func(w string) bool {
				return !whoWords[w] && !idWords[w] && !numberWords[w] && !outsideIDs[w] && !showWords[w] && !besideWho[w]
			})
			if says && (by.visitor != "" && strings.Contains(text, by.visitor) || len(text) >= 6 && text == strings.ToLower(by.subject)) {
				is = newcomer
			} else if slices.Contains(by.fields, name) && by.isOther(text) {
				is = somebody
			}
		}
		if is == newcomer {
			return newcomer
		}
		who = max(who, is)
	}
	return who
}

// whoAsks is whoIs for an answer about whoever asks. Nobody knows all that an answer may be wrapped in,
// so with somebody else's e-mail address anywhere it is about them, unless the visitor is in it as well,
// or it belongs to somebody around them.
func (by *sender) whoAsks(answer any) called {
	who := by.whoIs(answer)
	if who != nobody || by.visitor == "" || !slices.ContainsFunc(by.fields, isMail) {
		return who
	}
	visitor := false
	var look func(any)
	look = func(answer any) {
		fields, _ := answer.(map[string]any)
		for name, value := range fields {
			text, _ := value.(string)
			switch text = strings.ToLower(text); {
			case strings.Contains(text, by.visitor):
				visitor = true
			case anyOf(mask.Words(name), aroundWho):
			case isMail(name) && strings.Contains(text, "@") && by.isOther(text):
				who = somebody
			default:
				look(value)
			}
		}
	}
	if look(answer); visitor {
		return nobody
	}
	return who
}

// isMail reports whether a field is for the e-mail address of a person: email, userEmail, mail.
func isMail(field string) bool {
	own := mask.Words(field)
	return anyOf(own, mailWords) && !slices.ContainsFunc(own, func(w string) bool { return !mailWords[w] && !besideWho[w] && !whoWords[w] })
}

// isOther reports whether a name is none of this run. Some servers hide a part of it, and some leave
// out hyphens or cut it off.
func (by *sender) isOther(name string) bool {
	letters := func(text string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return r
			}
			return -1
		}, text)
	}
	run := letters(by.visitor)
	return name != "" && run != "" && !strings.ContainsAny(name, "*•●○…") && !strings.Contains(letters(name), run[:min(11, len(run))])
}

var (
	// besideWho are more words in the names of such fields: fullName, primary_email_address. An admin
	// sees the lastUser and the firstMember.
	besideWho = words(`name nm full real given family preferred primary unique screen address upn e 이름 성명`)
	// aroundWho are those that an answer names besides whoever it is about.
	aroundWho = words(`manager supervisor boss parent inviter invited invitation referrer referral recommender sponsor
		support contact company corp organization org team tenant`)
	// wrappers are the names of what an answer is wrapped in.
	wrappers = words(`data result results response payload body content me info detail principal session auth login
		token tokens credentials`)
)
