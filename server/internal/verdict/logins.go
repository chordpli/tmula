package verdict

import (
	"cmp"
	"fmt"
	"math"
	"net/http"
	"slices"
)

// Every person books once, say, or likes a post once. When there are fewer logins than
// visitors, the server turns down whoever comes with one for the second time, now and for
// good. That is no limit of the server, and it must not hide one either: what else went wrong
// is judged without these answers. This file tells the two apart.

// allowance is what the server lets everybody do at a step: so many times, and from then on
// it answers with this status. each is set when that goes for the same request only: a person
// likes many posts, but each of them once.
type allowance struct {
	times, status int
	each          bool
}

// allowance finds out whether the logins are what the run has used up. It isn't always sure.
// If there are five of everything in stock, one login gets each of them five times, too. When
// there is one of everything, nobody can tell either, see usedUpReason, but that is no more a
// limit of the server.
func (w *stepWork) allowance(shared int, alpha float64) (is allowance, sure bool) {
	if shared == 0 {
		return allowance{}, false
	}
	if is, sure = w.turns(false, alpha); !sure {
		if each, certain := w.turns(true, alpha); certain && (each.times == 1 || shared > 1) {
			return each, true
		}
	}
	return is, sure
}

// turns counts how often the server let each login through, or each login with the same
// request. The proof of an allowance is that it is equally often for all. When a step gives
// way, or when something runs out for everybody, some have had one more turn than the others
// by then. A few logins prove nothing if they had several turns: it may be a coincidence.
func (w *stepWork) turns(each bool, alpha float64) (is allowance, sure bool) {
	type who struct {
		login int
		sent  uint64
	}
	type turns struct{ through, unknown, refused int }
	all := make(map[who]*turns)
	// Whoever had an error on the way has had a turn like everybody else. But when they are
	// turned down, it may be for the error.
	aside := slices.DeleteFunc(slices.Clone(w.aside), Request.Refused)
	for _, r := range slices.Concat(w.before, w.crowd, w.after, aside) {
		if r.Login == 0 {
			continue
		}
		k := who{login: r.Login}
		if each {
			k.sent = r.Sent
		}
		t := all[k]
		if t == nil {
			t = &turns{}
			all[k] = t
		}
		switch {
		case !r.Failed:
			t.through++
		case !refuses(r.Status) || r.Status == http.StatusUnauthorized:
			t.unknown++ // it may have been done all the same
		case t.refused == 0:
			t.refused = r.Status
		}
	}
	count := make(map[allowance]int)
	for _, t := range all {
		if t.refused > 0 {
			count[allowance{t.through, t.refused, each}]++
		}
	}
	for a, n := range count {
		if cmp.Or(cmp.Compare(n, count[is]), cmp.Compare(is.times, a.times), cmp.Compare(is.status, a.status)) > 0 {
			is = a
		}
	}
	even, odd := 0, 0 // whoever came too seldom to be turned down says nothing
	for _, t := range all {
		switch {
		case t.through > is.times, t.refused == is.status && t.through+t.unknown < is.times:
			odd++
		case t.refused == is.status:
			even++
		}
	}
	// Something may also have gone wrong at the very moment at which all had had their turn.
	// The end of the first round is one moment out of the whole run, but there is one like it
	// at the end of every other round.
	moments := even + odd
	if is.times == 1 {
		moments = len(w.before) + len(w.crowd)
	}
	sure = float64(2*odd+1) <= alpha*float64(moments) && float64(odd) <= alpha*float64(even+odd)
	if is.times == 0 || !sure && odd > 0 {
		return allowance{}, false
	}
	return is, sure
}

// within is the same work with the answers beyond the allowance taken for good ones.
func (w *stepWork) within(a allowance, curve *loadCurve, rules Rules, untimed bool) *stepWork {
	out := *w
	out.allowed = a
	for _, part := range []*[]Request{&out.before, &out.crowd, &out.after} {
		seen := make([]Request, len(*part))
		for i, r := range *part {
			seen[i] = out.seen(r)
		}
		*part = seen
	}
	if !untimed {
		out.limit = slowLimit(out.before, out.crowd, curve, rules)
	}
	return &out
}

// seen is what a request counts as.
func (w *stepWork) seen(r Request) Request {
	if r.Failed && w.allowed.times > 0 && r.Status == w.allowed.status {
		r.Failed, r.Class = false, ""
	}
	return r
}

// beyond is the step for those who were turned down because of the allowance, given what all
// of its requests looked like.
func (w *stepWork) beyond(a allowance, all Step) Step {
	var told []Request
	refused := 0
	for _, r := range slices.Concat(w.before, w.crowd) {
		if r.Failed && r.Status == a.status {
			refused++
		}
		if !r.Failed || r.Status == a.status {
			told = append(told, r)
		}
	}
	return Step{
		ID: all.ID, Label: all.Label, State: StateFailing, Symptom: SymptomErrors, Cause: CauseLasting, Fix: FixLogins,
		Before: all.Before, Crowd: all.Crowd, After: all.After, Worst: w.sample(told), Failures: all.Failures,
		SlowAfterMs: all.SlowAfterMs, Skipped: all.Skipped, Alone: all.Alone,
		allowed: a, usual: share(refused, len(told)), evidence: all.evidence, sameBody: w.info.Same,
	}
}

// sharing reports whether some visitors had to come with the login of somebody else.
func (in Input) sharing() bool { return in.Logins > 0 && in.visitors() > in.Logins }

// bodyToo reports whether used-up logins may just as well be a body that the server takes only
// once: everybody comes with the same of both.
func (in Input) bodyToo(s Step) bool {
	return s.allowed.times > 0 && !s.allowed.each && in.Logins == 1 && s.sameBody
}

// usedUpReason explains it to whoever has given the test too few logins.
func (in Input) usedUpReason(lang string, s Step) (why, next string) {
	if in.bodyToo(s) {
		return in.sameForAll(lang)
	}
	times := often(lang, s.allowed.times)
	again := say(lang, " To the server it is the same person again.", " 서버가 보기에는 같은 사람이 또 온 거예요.")
	why = say(lang,
		fmt.Sprintf("The %s visitors share %s logins. Each login got through %s, and whoever came with it after that was turned down.", comma(in.visitors()), comma(in.Logins), times),
		fmt.Sprintf("방문자 %s명이 계정 %s개를 나눠 써요. 계정마다 %s만 통과했고 그다음부터는 거절됐어요.", comma(in.visitors()), comma(in.Logins), times))
	switch {
	case in.Logins == 1 && s.allowed.each:
		why = say(lang,
			"Every visitor comes with the same login. The same request got through "+times+" with it, and was turned down after that.",
			"방문자가 모두 같은 계정으로 들어와요. 이 계정으로 보낸 같은 요청은 "+times+"만 통과했고 그다음부터는 거절됐어요.")
		again = say(lang,
			" To the server it is the same person again, or there is only one of what they ask for, such as a seat.",
			" 서버가 보기에는 같은 사람이 또 왔거나, 좌석처럼 하나뿐인 것이 벌써 나간 거예요.")
	case in.Logins == 1:
		why = say(lang,
			"Every visitor comes with the same login. It got through "+times+", and whoever came with it after that was turned down.",
			"방문자가 모두 같은 계정으로 들어와요. 이 계정은 "+times+"만 통과했고 그다음부터는 거절됐어요.")
	case s.allowed.each:
		why = say(lang,
			fmt.Sprintf("The %s visitors share %s logins. The same request got through %s with each login, and was turned down after that.", comma(in.visitors()), comma(in.Logins), times),
			fmt.Sprintf("방문자 %s명이 계정 %s개를 나눠 써요. 계정마다 같은 요청은 %s만 통과했고 그다음부터는 거절됐어요.", comma(in.visitors()), comma(in.Logins), times))
	}
	return why + again,
		say(lang, "Give each visitor a login of their own. ", "방문자마다 다른 계정을 주세요. ") + in.testAccounts(lang)
}

// mayBeUsedUp reports whether the logins may be what the run has used up, although nothing
// proves it. Everybody may have so many points, say, and not everything costs the same.
func (s Step) mayBeUsedUp() bool {
	return s.Cause == CauseLasting && (s.maybe.times > 0 || s.apart == nil && s.logins > 0 && refusal(s.Worst) != 0 && !s.loggedOut())
}

// maybeUsedUp says so.
func (in Input) maybeUsedUp(lang string, s Step) string {
	who := say(lang,
		fmt.Sprintf("The %s visitors share %s logins.", comma(in.visitors()), comma(in.Logins)),
		fmt.Sprintf("방문자 %s명이 계정 %s개를 나눠 썼어요.", comma(in.visitors()), comma(in.Logins)))
	times := often(lang, s.maybe.times)
	switch {
	case in.Logins == 1:
		who = say(lang,
			fmt.Sprintf("Every visitor comes with the same login, which got through %s.", times),
			fmt.Sprintf("방문자가 모두 같은 계정으로 들어왔고, 그 계정은 %s 통과했어요.", times))
	case s.maybe.times > 0:
		who = say(lang,
			fmt.Sprintf("The %s visitors share %s logins, and each login got through %s.", comma(in.visitors()), comma(in.Logins), times),
			fmt.Sprintf("방문자 %s명이 계정 %s개를 나눠 썼는데, 계정마다 똑같이 %s 통과했어요.", comma(in.visitors()), comma(in.Logins), times))
	}
	return who + say(lang,
		" So that may also be all that one person can do. Give each visitor a login of their own to rule that out.",
		" 그래서 한 사람이 할 수 있는 만큼을 다 채운 것일 수도 있어요. 방문자마다 다른 계정을 주면 확인할 수 있어요.")
}

// often counts how many times something was done.
func often(lang string, n int) string {
	switch n {
	case 1:
		return say(lang, "once", "한 번")
	case 2:
		return say(lang, "twice", "두 번")
	}
	return say(lang, comma(n)+" times", comma(n)+"번")
}

// ownLogin is what to do when what one visitor did may be in the way of the next.
func (in Input) ownLogin(lang string) string {
	return say(lang,
		"If one person can do this only once, give each visitor a login of their own. ",
		"한 사람이 한 번만 할 수 있는 일이라면 방문자마다 다른 계정을 주세요. ") + in.testAccounts(lang)
}

// testAccounts says how every visitor gets a login of their own, and how many that takes.
func (in Input) testAccounts(lang string) string {
	how := say(lang, "List test accounts under auth in a scenario file.", "시험용 계정들을 시나리오 파일의 auth에 적으면 돼요.")
	if in.Expected > 0 {
		n := comma(roundUp(max(in.Expected, in.visitors())))
		how = say(lang,
			"This load takes about "+n+" test accounts. List them under auth in a scenario file.",
			"이 부하라면 시험용 계정이 "+n+"개쯤 필요해요. 시나리오 파일의 auth에 적으면 돼요.")
	}
	if in.Logins <= 1 { // whoever has a list of them has such a file
		how += say(lang, " tmula init writes one from your log.", " 이 파일은 로그에서 tmula init으로 만들 수 있어요.")
	}
	return how
}

// roundUp leaves two digits that say something: 754 is 760.
func roundUp(n int) int {
	step := 1
	for n/step >= 100 {
		step *= 10
	}
	return int(math.Ceil(float64(n)/float64(step))) * step
}
