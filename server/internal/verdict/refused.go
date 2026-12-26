package verdict

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// This file is about requests that the server turns down: 401, 400, 404, 409 and the like.
// They prove no bug. A visitor of the test may lack what a real one had, be it a login, a
// body or an address that exists, and whoever goes looking for a bug then finds none. So the
// answer says what was refused, why that may be, and what to change about the test.

// refusal is the status with which the server turned down most of what failed, or 0. "Too
// many requests" (429) and "you took too long" (408) are not about what was sent.
func refusal(s Sample) int {
	if code := mainFailure(s); refuses(code) {
		return code
	}
	return 0
}

func refuses(code int) bool {
	return code >= 400 && code < 500 && code != http.StatusRequestTimeout && code != http.StatusTooManyRequests
}

// toLogin reports whether most of what failed was sent on to the login page.
func toLogin(s Sample) bool { return s.Login*2 > s.Failed }

func noLogin(s Sample) bool {
	code := refusal(s)
	return code == http.StatusUnauthorized || code == http.StatusForbidden || toLogin(s)
}

// ExplainsRefusals reports whether the answer says itself what is behind the requests that
// the server refused for want of a login: one that it doesn't accept, a bug, or the load.
func (a Analysis) ExplainsRefusals() bool {
	explained := false
	for _, s := range a.Steps {
		if !noLogin(s.Worst) {
			continue
		}
		if s.Cause == "" || s.Cause == CauseUnclear {
			return false
		}
		explained = true
	}
	return explained
}

// missing reports whether a status says that there is nothing at an address.
func missing(code int) bool {
	return code == http.StatusNotFound || code == http.StatusMethodNotAllowed || code == http.StatusGone
}

// whatToFix says what has to be put right before a step tells anything about the server.
func (in Input) whatToFix(s Step) Fix {
	switch {
	case in.Alike || in.nowhere():
		return FixAddress
	case s.letIn():
		return FixRequest // the login is the same as the first time
	case s.login && noLogin(s.Worst), s.lacksBody():
		return FixRequest // its own user name and password are wrong, or there is nothing in it at all
	case noLogin(s.Worst) && !in.notTheirs(s):
		return FixLogin
	case refusal(s.Worst) > 0 || s.Worst.Incomplete*2 > s.Worst.Failed:
		return FixRequest
	}
	return FixServer
}

// refused is what the test has to send differently for a step that is turned down whatever
// the load, and "" when the server is at fault.
func (in Input) refused(s Step) Fix {
	switch {
	case in.bodyToo(s):
		return FixRequest
	case s.allowed.times > 0:
		return FixLogins
	case !s.isBug() || !s.turnedDown() || s.fickle():
		return ""
	}
	return in.whatToFix(s)
}

// turnedDown reports whether the server refused most of what failed.
func (s Step) turnedDown() bool { return refusal(s.Worst) > 0 || toLogin(s.Worst) }

// letIn reports whether some of the very visits that the server had refused got through when
// they came again. A login or an address that is wrong always is, so a few are enough.
func (s Step) letIn() bool { return s.Cause == CauseBug && s.again.Visits-s.again.Bad >= 2 }

// fickle reports whether the server takes at one time what it turns down at another. What
// the visits send is fine then, unless it was something new when they came again, or an
// earlier visitor was in their way.
func (s Step) fickle() bool { return s.letIn() && !s.fresh && !s.inTheWay() }

// inTheWay reports whether visits may have been turned down for what an earlier one did. A
// seat is free again after a while, and an order that came twice within a second is not one
// after ten. Whether somebody is signed in (401) has nothing to do with that.
func (s Step) inTheWay() bool {
	code := refusal(s.Worst)
	return s.alike() && code > 0 && code != http.StatusUnauthorized && !toLogin(s.Worst)
}

// alike reports whether the visitors change something with the very same body, or with the
// same logins, so that what one has done may be in the way of the next.
func (s Step) alike() bool { return s.sameBody || s.logins > 0 }

// notTheirs reports whether the server knows the visitors, but doesn't give them what they
// ask for: the addresses come from the log, and may be about other people.
func (in Input) notTheirs(s Step) bool {
	if !in.SignedIn || s.signsIn() || s.addresses < 2 || toLogin(s.Worst) {
		return false
	}
	code := refusal(s.Worst)
	return code == http.StatusForbidden || code == http.StatusUnauthorized && s.Worst.Failed < s.Worst.Calls
}

// collides reports whether visitors may have failed because they got in each other's way:
// they come with fewer logins than there are visitors, or they all send the same.
func (in Input) collides(s Step, peak Load) bool {
	code := refusal(s.Worst)
	return code > 0 && (in.shared(peak) || code == http.StatusConflict && s.sameBody)
}

// shared reports whether there were more visitors at a time than logins.
func (in Input) shared(peak Load) bool { return in.Logins > 0 && float64(in.Logins) < peak.Visitors }

// fault says in one clause what is wrong with a step that fails by itself.
func fault(lang string, s Step) string {
	often, code := oneIn(lang, s.usual), refusal(s.Worst)
	switch {
	case s.Fix == "" && s.isBug():
		return say(lang, s.Label+" has a bug", s.Label+" 단계에 버그가 있어요")
	case s.Fix == "":
		return say(lang, s.Label+" "+failsPhrase(lang, s), s.Label+" 단계가 "+failsPhrase(lang, s))
	case s.amid:
		return say(lang, s.Label+" "+bugPhrase(lang, s), s.Label+" 단계의 "+bugPhrase(lang, s))
	case toLogin(s.Worst):
		return say(lang,
			fmt.Sprintf("the server sends %s to its login page %s", s.Label, often),
			fmt.Sprintf("서버가 %s 단계를 %s 로그인 화면으로 보내요", s.Label, often))
	case missing(code) && s.addresses < 2:
		return say(lang,
			fmt.Sprintf("the server answers %s with %d %s", s.Label, code, often),
			fmt.Sprintf("서버가 %s 단계에 %s %s 답해요", s.Label, often, withCode(code)))
	case missing(code):
		return say(lang,
			fmt.Sprintf("the server doesn't have everything that %s asks for (%d)", s.Label, code),
			fmt.Sprintf("%s 단계가 찾는 것 중에 이 서버에 없는 것이 있어요(%d)", s.Label, code))
	}
	return say(lang,
		fmt.Sprintf("the server refuses %s %s (%d)", s.Label, often, code),
		fmt.Sprintf("서버가 %s 단계를 %s 거절해요(%d)", s.Label, often, code))
}

// refusedReason explains why the server turns visits down whatever the load, and what to
// change about the test.
func (in Input) refusedReason(lang string, s Step) (why, next string) {
	if s.State == StateBlocked {
		return in.blockedReason(lang, s)
	}
	code := refusal(s.Worst)
	switch {
	case s.allowed.times > 0:
		return in.usedUpReason(lang, s)
	case s.letIn() && s.inTheWay():
		both := in.inCommon(lang, s)
		why = say(lang,
			letInAgain(lang, s)+". But "+both+", so an earlier one may have been in the way. Or it is a bug in the server.",
			letInAgain(lang, s)+" 다만 "+both+", 앞선 방문이 한 일과 부딪쳤을 수도 있고 서버의 버그일 수도 있어요.")
		if code != http.StatusConflict {
			return why, say(lang,
				"See what the server says about the refused requests. If it isn't about something that an earlier visitor did, look for a bug.",
				"거절한 요청에 서버가 뭐라고 답하는지 보세요. 앞선 방문이 한 일 때문이 아니라면 서버의 버그를 찾아보세요.")
		}
		_, next = in.conflict(lang, s)
		return why, next + say(lang, " If it still happens then, look for a bug.", " 그래도 거절하면 서버의 버그를 찾아보세요.")
	case code == http.StatusConflict && s.alike():
		why, next = in.conflict(lang, s)
		return say(lang, "The server says that these requests conflict with what is there already. ", "이미 있는 것과 부딪친다는 답이에요. ") + why, next
	case s.letIn():
		return say(lang,
				letInAgain(lang, s)+". But they sent something new then, so it may be what they send, or a bug in the server.",
				letInAgain(lang, s)+" 다만 그때는 새 값을 보냈으니, 보내는 값 탓일 수도 있고 서버의 버그일 수도 있어요."),
			say(lang,
				"See what the server says about the refused requests, and whether they have something in common. If they don't, look for a bug.",
				"거절한 요청에 서버가 뭐라고 답하는지, 그 요청들에 같은 점이 있는지 보세요. 없다면 서버의 버그를 찾아보세요.")
	case s.noPassword():
		return in.emptyLogin(lang)
	case noLogin(s.Worst) && s.signsIn():
		return say(lang,
				"The server doesn't accept some of the logins.",
				"서버가 일부 계정의 로그인 정보를 받아 주지 않아요."),
			say(lang,
				"Check the user names and the passwords of the test accounts, then run it again.",
				"시험용 계정들의 아이디와 비밀번호를 확인하고 다시 돌려 보세요.")
	case in.notTheirs(s):
		return notTheirs(lang, s)
	case noLogin(s.Worst) && in.SignedIn:
		return say(lang,
			"The login that some visitors come with is not accepted here.",
			"일부 방문자가 가져온 로그인 정보를 이 단계가 받아 주지 않아요."), checkLogin(lang)
	case noLogin(s.Worst):
		return say(lang,
			"Only signed-in visitors get in here, and some come without a login. The people in the log may have been signed in already.",
			"로그인한 사용자만 쓸 수 있는 단계인데, 로그인하지 않은 방문도 여기로 와요. 로그 속 사람들은 이미 로그인해 있었을 거예요."), pasteLogin(lang)
	case missing(code) && s.addresses < 2:
		return say(lang,
				"Every visit asks for the same address, and only some find nothing there. So it may depend on who comes.",
				"모든 방문이 같은 주소로 가는데 일부만 없다는 답을 받아요. 누가 오는지에 달렸을 수 있어요."),
			say(lang,
				"See what is special about these visits, and what the server says about them.",
				"이 방문들이 무엇이 다른지, 서버가 뭐라고 답하는지 보세요.")
	case missing(code):
		return say(lang,
				"This server doesn't have what these addresses ask for. When the log comes from another server, the data there is different.",
				"이 서버에는 그 주소가 가리키는 것이 없어요. 다른 서버의 로그를 썼다면 데이터가 달라서 그럴 수 있어요."),
			say(lang,
				"Use IDs that exist on this server, or leave the step out. If they should exist, look on the server.",
				"이 서버에 있는 ID로 바꾸거나 단계를 빼세요. 있어야 하는 것이라면 서버를 확인하세요.")
	case s.empty:
		return say(lang,
			"The request has no body: access logs don't record bodies, so this step is sent empty.",
			"요청 본문이 비어 있어요. 액세스 로그에는 본문이 남지 않아서 빈 채로 보낸 거예요."), in.fillBody(lang)
	}
	why = say(lang,
		"The server doesn't accept what these visits send.",
		"이 방문들이 보내는 내용을 서버가 받아 주지 않아요.")
	if code == http.StatusConflict {
		why = say(lang,
			"The server says that these requests conflict with what is there already.",
			"이미 있는 것과 부딪친다는 답이에요.")
	}
	next = say(lang,
		"See what these visits send, and what the server says about it.",
		"이 방문들이 무엇을 보내는지, 서버가 뭐라고 답하는지 보세요.")
	if s.Before.Bad() == 0 { // it worked at first
		why += " " + say(lang,
			"The run may also have used up what they need, like the stock of a product.",
			"상품 재고처럼 필요한 것을 이번 시험이 다 써 버렸을 수도 있어요.")
	}
	return why, next
}

// letInAgain says how many of the visits that the server had refused got through later.
func letInAgain(lang string, s Step) string {
	got := say(lang, "got "+topStatus(lang, s.Worst), topStatus(lang, s.Worst)+" 답을 받은")
	if toLogin(s.Worst) {
		got = say(lang, "ended at the login page", "로그인 화면으로 넘어간")
	}
	all, through := comma(s.again.Visits), comma(s.again.Visits-s.again.Bad)
	return say(lang,
		fmt.Sprintf("%s of %s visits that %s were let through when they came again", through, all, got),
		fmt.Sprintf("%s 방문을 다시 보냈더니 %s번 중 %s번은 통과했어요.", got, all, through))
}

func notTheirs(lang string, s Step) (why, next string) {
	example := ""
	if len(s.Failures) > 0 && s.Failures[0].URL != "" {
		example = say(lang, " (such as "+s.Failures[0].URL+")", "(예: "+s.Failures[0].URL+")")
	}
	return say(lang,
			"The server knows who comes, but doesn't give them this. The addresses come from the log, so they may belong to other people"+example+".",
			"로그인은 됐는데, 이 계정으로는 볼 수 없다는 답이에요. 로그에 있던 다른 사람의 주소"+example+"로 보냈을 수 있어요."),
		say(lang,
			"If this step shows people only what is theirs, give it an address of the account you test with, or leave it out.",
			"본인 것만 보여 주는 단계라면, 주소를 시험용 계정의 것으로 바꾸거나 단계를 빼세요.")
}

func checkLogin(lang string) string {
	return say(lang,
		"Check the token, the cookie or the password that you gave: it may have run out, or belong to another server.",
		"넣은 토큰, 쿠키, 비밀번호를 확인하세요. 기한이 지났거나 다른 서버의 것일 수 있어요.")
}

func pasteLogin(lang string) string {
	return say(lang,
		"Paste a request you made while logged in (Copy as cURL). Its cookie or token goes with every step.",
		"로그인한 채로 보낸 요청을 cURL로 복사해 붙여 넣으세요. 그 쿠키나 토큰을 모든 단계에 함께 보내요.")
}

// signsIn reports whether people sign in with the step, on their way through the journey or
// before it begins.
func (s Step) signsIn() bool { return s.SignIn || s.login }

// lacksBody reports whether the server may answer like that because there is no body. Many a
// server runs into an error of its own then.
func (s Step) lacksBody() bool {
	switch mainFailure(s.Worst) {
	case http.StatusBadRequest, http.StatusLengthRequired, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity, http.StatusInternalServerError:
		return s.empty
	}
	return false
}

// noPassword reports whether nobody can sign in with the step, because it is sent empty.
func (s Step) noPassword() bool { return s.login && s.empty && (noLogin(s.Worst) || s.lacksBody()) }

// emptyLogin explains it. The journey comes from an access log then.
func (in Input) emptyLogin(lang string) (why, next string) {
	why = say(lang,
		"This login is sent empty: access logs don't record user names and passwords.",
		"액세스 로그에는 아이디와 비밀번호가 남지 않아서, 로그인 요청을 빈 채로 보낸 거예요.")
	if in.SignedIn {
		return why, say(lang,
			"The visitors bring a login already, so leave this step out. Or paste the request with which your browser signs in (Copy as cURL).",
			"방문자들이 로그인 정보를 이미 가지고 오니 이 단계는 빼세요. 빼지 않으려면 브라우저에서 로그인할 때 나간 요청을 cURL로 복사해 붙여 넣으세요.")
	}
	return why, say(lang,
		"Sign in with a test account in your browser, and paste the request that did it (Copy as cURL).",
		"브라우저에서 시험용 계정으로 로그인하고, 그때 나간 요청을 cURL로 복사해 붙여 넣으세요.")
}

func (in Input) fillBody(lang string) string {
	return in.orLeaveOut(lang, "Fill in a sample body for this step", "이 단계에 본문 예시를 넣")
}

// orLeaveOut says what to do about a step that keeps everybody out: this, or to do without the
// step, unless it is the only one there is. ko is the stem of a verb.
func (in Input) orLeaveOut(lang, en, ko string) string {
	steps := 0
	for _, s := range in.Steps {
		if !s.SignIn {
			steps++
		}
	}
	if steps == 1 {
		return say(lang, en+", then run it again.", ko+"고 다시 실행하세요.")
	}
	return say(lang, en+", or leave the step out.", ko+"거나, 단계를 빼고 시작하세요.")
}

// inCommon is what makes one visitor get in the way of another.
func (in Input) inCommon(lang string, s Step) string {
	switch {
	case s.sameBody:
		return say(lang, "every visitor sends the very same body", "모든 방문자가 똑같은 본문을 보내니")
	case in.Logins == 1:
		return say(lang, "every visitor comes with the same login", "방문자가 모두 같은 계정으로 들어오니")
	}
	return say(lang,
		fmt.Sprintf("the %s visitors share %s logins", comma(in.visitors()), comma(in.Logins)),
		fmt.Sprintf("방문자 %s명이 계정 %s개를 나눠 쓰니", comma(in.visitors()), comma(in.Logins)))
}

// whoShares is the same as the first half of a sentence that goes on with "so".
func (in Input) whoShares(lang string) string {
	if in.Logins == 1 {
		return say(lang, "Every visitor comes with the same login", "방문자가 모두 같은 계정으로 들어와서")
	}
	return say(lang,
		fmt.Sprintf("The %s visitors share %s logins", comma(in.visitors()), comma(in.Logins)),
		fmt.Sprintf("방문자 %s명이 계정 %s개를 나눠 써서", comma(in.visitors()), comma(in.Logins)))
}

// conflict explains a 409 by what makes one visitor get in the way of another.
func (in Input) conflict(lang string, s Step) (why, next string) {
	if s.sameBody {
		return in.sameForAll(lang)
	}
	who := in.whoShares(lang)
	return say(lang,
		who+", so it may be what an earlier one did.",
		who+", 앞선 방문이 한 일과 부딪쳤을 수 있어요."), in.ownLogin(lang)
}

// sameForAll explains why the server may take the first of several visitors only.
func (in Input) sameForAll(lang string) (why, next string) {
	if in.sharing() {
		// Which of the two it is depends on the step: a sign-up fails for the body, a
		// reservation for the person.
		who := say(lang, "Every visitor comes with the same login and sends", "모든 방문자가 같은 계정으로 들어와")
		if in.Logins > 1 {
			who = say(lang,
				fmt.Sprintf("The %s visitors share %s logins and send", comma(in.visitors()), comma(in.Logins)),
				fmt.Sprintf("방문자 %s명이 계정 %s개를 나눠 쓰고 모두", comma(in.visitors()), comma(in.Logins)))
		}
		return say(lang,
				who+" the very same body, so the server may take only the first one.",
				who+" 똑같은 본문을 보내서, 서버가 첫 번째만 받아 준 것일 수 있어요."),
			in.ownLogin(lang) + say(lang,
				" If the body has to differ, write {{.visitor}} where every visitor needs a value of their own.",
				" 본문이 달라야 한다면, 방문자마다 달라야 하는 값에 {{.visitor}}를 넣으세요.")
	}
	return say(lang,
			"Every visitor sends the very same body, so the server may take only the first one.",
			"모든 방문자가 똑같은 본문을 보내서, 서버가 첫 번째만 받아 준 것일 수 있어요."),
		say(lang,
			"Write {{.visitor}} where every visitor needs a value of their own, as in user-{{.visitor}}@example.com.",
			"방문자마다 달라야 하는 값에는 user-{{.visitor}}@example.com처럼 {{.visitor}}를 넣으세요.")
}

// otherFaults tells about the steps that fail by themselves and would go unnoticed next to
// the headline: what the one that most visitors meet looks like, and where the rest are.
// next is what to do about those that the server refuses.
func (in Input) otherFaults(lang string, a Analysis) (text string, next []string) {
	var bugs, refused []Step
	also := ""
	for _, s := range a.Steps {
		for _, own := range s.amidst() {
			switch {
			case s.ID == a.Step && s.spoiled && own.Cause == CauseLasting:
				// The answer names them already, see lastingPhrase.
			case s.ID == a.Step && s.isBug() && s.Fix == "" && own.isBug() && own.Fix == "":
				also = " " + say(lang,
					"And it always fails for "+addresses(lang, own)+".",
					"그리고 "+addresses(lang, own)+" 요청에서는 늘 실패해요.")
			case own.Fix != "":
				refused = append(refused, own)
			case own.isBug():
				bugs = append(bugs, own)
			default:
				text += " " + say(lang,
					"Separately, "+fault(lang, own)+". So the run has used something up there, like its stock, or left something half done.",
					"이와 별개로 "+fault(lang, own)+". 재고처럼 쓰면 없어지는 것이 바닥났거나, 처리하다 만 것이 남은 거예요.")
			}
		}
		if own := s.apart; s.allowed.times == 0 && own != nil && !own.amid {
			refused = append(refused, *own)
		}
		switch {
		case s.ID == a.Step || s.Cause != CauseBug && s.allowed.times == 0:
		case s.Fix != "":
			refused = append(refused, s)
		default:
			bugs = append(bugs, s)
		}
	}
	commonest := func(x, y Step) int { return cmp.Compare(y.usual, x.usual) }
	slices.SortStableFunc(bugs, commonest)
	slices.SortStableFunc(refused, commonest)
	text = also + otherBugs(lang, bugs, a.StepByID(a.Step)) + text
	if len(refused) == 0 {
		return text, nil
	}
	s := refused[0]
	why, what := in.refusedReason(lang, s)
	text += " " + say(lang, "Separately, "+fault(lang, s)+". "+why, "이와 별개로 "+fault(lang, s)+". "+why)
	if more := labels(refused[1:]); len(more) > 0 {
		text += " " + say(lang,
			fmt.Sprintf("It turns down %s, too.", names(lang, more)),
			fmt.Sprintf("%s 단계도 거절해요.", names(lang, more)))
	}
	return text, []string{s.Label + ": " + what}
}

// otherBugs is the part of it that is about bugs. told is the step in the headline, if there
// is one.
func otherBugs(lang string, bugs []Step, told *Step) string {
	if len(bugs) == 0 {
		return ""
	}
	worst, text := bugs[0], ""
	if told == nil || !told.isBug() || told.Fix != "" {
		text = " " + say(lang,
			fmt.Sprintf("Separately, %s has a bug that has nothing to do with load: it %s.", worst.Label, bugPhrase(lang, worst)),
			fmt.Sprintf("이와 별개로 %s 단계에는 부하와 상관없는 버그가 있어요. %s.", worst.Label, bugPhrase(lang, worst)))
		bugs = bugs[1:]
	} else if len(bugs) == 1 {
		return " " + say(lang,
			fmt.Sprintf("%s has one, too: it %s.", worst.Label, bugPhrase(lang, worst)),
			fmt.Sprintf("%s 단계에도 버그가 있어요. %s.", worst.Label, bugPhrase(lang, worst)))
	}
	if more := labels(bugs); len(more) > 0 {
		have := "has"
		if len(more) > 1 {
			have = "have"
		}
		text += " " + say(lang,
			fmt.Sprintf("%s %s one, too.", names(lang, more), have),
			fmt.Sprintf("%s 단계에도 버그가 있어요.", names(lang, more)))
	}
	return text
}

func labels(steps []Step) []string {
	var out []string
	for _, s := range steps {
		out = append(out, s.Label)
	}
	return out
}

// blockedReason explains a step that fails for one visitor, by what the server
// answered. Each case is something the user can act on without knowing tmula.
func (in Input) blockedReason(lang string, s Step) (why, next string) {
	code := mainFailure(s.Before)
	atDoor := toLogin(s.Before)
	account := say(lang,
		"Check the user name and the password of the test account, then start again.",
		"시험용 계정의 아이디와 비밀번호를 확인하고 다시 시작하세요.")
	switch {
	case s.noPassword():
		why, next = in.emptyLogin(lang)
		got := say(lang, fmt.Sprintf("It answered %d every time. ", code), fmt.Sprintf("매번 %s 답했어요. ", withCode(code)))
		if atDoor {
			got = say(lang, "The server sent it back to the login page every time. ", "매번 로그인 화면으로 돌아갔어요. ")
		}
		return got + why, next
	case s.signsIn() && atDoor:
		return say(lang,
			"The server sent every login back to the login page: it doesn't accept this one.",
			"로그인할 때마다 로그인 화면으로 돌아갔어요. 서버가 이 로그인 정보를 받아 주지 않아요."), account
	case s.signsIn() && noLogin(s.Before):
		return say(lang,
			fmt.Sprintf("It answered %d every time: the server doesn't accept this login.", code),
			fmt.Sprintf("매번 %s 거절했어요. 서버가 이 로그인 정보를 받아 주지 않아요.", withCode(code))), account
	case in.notTheirs(s):
		why, next = notTheirs(lang, s)
		return say(lang, fmt.Sprintf("It answered %d every time. %s", code, why), fmt.Sprintf("매번 %s 거절했어요. %s", withCode(code), why)), next
	case in.SignedIn && noLogin(s.Before):
		why = say(lang,
			fmt.Sprintf("It answered %d every time: the login that the visitors come with is not accepted here.", code),
			fmt.Sprintf("매번 %s 거절했어요. 방문자가 가져온 로그인 정보를 이 단계가 받아 주지 않아요.", withCode(code)))
		if atDoor {
			why = say(lang,
				"The server sent it to the login page every time: the login that the visitors come with is not accepted here.",
				"매번 로그인 화면으로 넘어갔어요. 방문자가 가져온 로그인 정보를 이 단계가 받아 주지 않아요.")
		}
		return why, checkLogin(lang)
	case atDoor:
		return say(lang,
			"The server sent it to the login page every time: this step wants a signed-in visitor.",
			"매번 로그인 화면으로 넘어갔어요. 로그인한 사용자만 쓸 수 있는 단계예요."), pasteLogin(lang)
	case s.SignIn:
		why, _ = in.blockedStep(lang, s, code)
		return why, say(lang,
			"Nobody gets any further without signing in, so this comes first. The network tab of your browser shows what a login that works sends.",
			"로그인이 안 되면 아무도 더 가지 못하니 이것부터 고치세요. 브라우저의 네트워크 탭에서 제대로 된 로그인 요청이 무엇을 보내는지 볼 수 있어요.")
	default:
		return in.blockedStep(lang, s, code)
	}
}

func (in Input) blockedStep(lang string, s Step, code int) (why, next string) {
	switch {
	case code == 401 || code == 403:
		return say(lang,
			fmt.Sprintf("It answered %d every time: this step wants a signed-in visitor.", code),
			fmt.Sprintf("매번 %s 거절했어요. 로그인한 사용자만 쓸 수 있는 단계예요.", withCode(code))), pasteLogin(lang)
	case s.lacksBody() && code == http.StatusInternalServerError:
		return say(lang,
				"It answered 500 every time, maybe because the request has no body. Access logs don't record bodies, so this step is sent empty.",
				"매번 500으로 실패했어요. 요청 본문이 비어 있어서 그럴 수 있어요. 액세스 로그에는 본문이 남지 않아서 빈 채로 보낸 거예요."),
			in.fillBody(lang) + say(lang, " If it fails with a body, too, it is a bug in the server.", " 본문을 넣어도 실패하면 서버의 버그예요.")
	case s.lacksBody():
		return say(lang,
			fmt.Sprintf("It answered %d every time: the request has no body. Access logs don't record bodies, so this step is sent empty.", code),
			fmt.Sprintf("매번 %s 거절했어요. 요청 본문이 비어 있어요. 액세스 로그에는 본문이 남지 않아서 빈 채로 보낸 거예요.", withCode(code))), in.fillBody(lang)
	case code == 400 || code == 415 || code == 422:
		return say(lang,
				fmt.Sprintf("It answered %d every time: the server doesn't accept what this step sends.", code),
				fmt.Sprintf("매번 %s 거절했어요. 이 단계가 보내는 내용을 서버가 받아 주지 않아요.", withCode(code))),
			in.orLeaveOut(lang, "Correct what this step sends", "이 단계가 보내는 내용을 고치")
	case code == 409 && s.writes && in.Logins > 0 && !in.sharing():
		// Everybody so far had a login of their own, and the first of them was refused, too. That
		// is how it goes when the same run is started again.
		return say(lang,
				"It answered 409 (Conflict) every time. If one person can do this only once, these logins may have done it in an earlier run.",
				"매번 이미 있는 것과 부딪친다고(409) 답했어요. 한 사람이 한 번만 할 수 있는 일이라면, 이 계정들은 앞선 실행에서 이미 했을 수 있어요."),
			say(lang,
				"Put the test data on the server back as it was, or use logins that haven't done this yet.",
				"서버의 시험용 데이터를 되돌리거나, 아직 이 일을 하지 않은 계정을 쓰세요.")
	case code == 409 && s.alike():
		why, next = in.conflict(lang, s)
		return say(lang, "It answered 409 (Conflict) every time. ", "매번 이미 있는 것과 부딪친다고(409) 답했어요. ") + why, next
	case missing(code):
		return say(lang,
				fmt.Sprintf("It answered %d every time: this path doesn't exist on this server, or an ID in it doesn't.", code),
				fmt.Sprintf("매번 %s 답했어요. 이 서버에 없는 경로이거나, 경로에 든 ID가 없는 거예요.", withCode(code))),
			in.orLeaveOut(lang, "Correct the path", "경로를 고치")
	case code >= 500:
		return say(lang,
				fmt.Sprintf("It answered %d every time. That is a bug you can fix without any load test.", code),
				fmt.Sprintf("매번 %s 실패했어요. 부하 테스트 없이도 고칠 수 있는 버그예요.", withCode(code))),
			in.orLeaveOut(lang, "Fix it first", "이것부터 고치")
	case s.Before.Incomplete*2 > s.Before.Failed:
		return say(lang,
				"It does answer, but the answer lacks the value the next steps need from it.",
				"답은 오는데, 다음 단계에 넘겨줄 값이 답에 들어 있지 않아요."),
			say(lang, "Compare this step's \"extract\" with what the server really sends.", "이 단계의 extract 설정을 서버가 실제로 보내는 답과 맞춰 보세요.")
	}
	next = in.orLeaveOut(lang, "Check this step on the server", "서버에서 이 단계를 확인하")
	if code > 0 {
		// The other refusals: 402, 409, 413, 429 ... Their own names say it best.
		name := http.StatusText(code)
		return say(lang,
			strings.Replace(fmt.Sprintf("It answered %d (%s) every time.", code, name), " ()", "", 1),
			strings.Replace(fmt.Sprintf("매번 이렇게 답했어요: %d (%s).", code, name), " ()", "", 1)), next
	}
	if s.Before.Timeouts*2 > s.Before.Failed {
		return say(lang, "No answer came in time, not once.", "제한 시간 안에 답이 온 적이 한 번도 없어요."), next
	}
	return say(lang, "The server dropped the connection every time.", "서버가 매번 연결을 끊었어요."), next
}
