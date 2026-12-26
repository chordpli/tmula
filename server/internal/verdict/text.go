package verdict

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// The languages the wording exists in. Both are written here, side by side, so
// the console, the CLI, the HTML report and a pull request comment all say the
// same sentence and a change to one language is a visible gap in the other.
const (
	LangEnglish = domain.English
	LangKorean  = domain.Korean
)

// Text is the answer in words. Headline is the one sentence to tell a
// colleague, Why is the evidence for it, Next is what to do now.
type Text struct {
	Headline string   `json:"headline"`
	Why      string   `json:"why"`
	Next     []string `json:"next,omitempty"`
	// Steps is one short phrase per step, keyed by step id.
	Steps map[string]string `json:"steps,omitempty"`
}

// say picks the phrase for a language. Keeping the pair on one line is what
// makes a missing translation impossible.
func say(lang, en, ko string) string {
	if lang == LangKorean {
		return ko
	}
	return en
}

func writeText(lang string, in Input, a Analysis) Text {
	t := Text{Steps: make(map[string]string, len(a.Steps))}
	for _, s := range a.Steps {
		t.Steps[string(s.ID)] = a.stepPhrase(lang, s)
	}
	step := a.StepByID(a.Step)
	others := func() {
		why, next := in.otherFaults(lang, a)
		t.Why, t.Next = t.Why+why, append(t.Next, next...)
	}
	switch a.Outcome {
	case OutcomeUnreachable:
		t.Headline = say(lang,
			fmt.Sprintf("%s isn't answering, so nothing was tested.", in.Target),
			fmt.Sprintf("%s 주소에서 응답이 없어서 아무것도 시험하지 못했어요.", in.Target))
		why, next := unreachableReason(lang, in.Problem)
		t.Why, t.Next = why, []string{next}
	case OutcomeBlocked:
		t.Headline = say(lang,
			fmt.Sprintf("%s doesn't work even for one visitor, so no load was sent.", step.Label),
			fmt.Sprintf("한 명만 보내도 %s 단계에서 막혀요. 그래서 부하는 보내지 않았어요.", step.Label))
		var next string
		switch {
		case in.nowhere():
			t.Headline = say(lang,
				fmt.Sprintf("Nothing of this journey exists at %s, so no load was sent.", in.Target),
				fmt.Sprintf("%s 서버에는 이 여정의 주소가 하나도 없어요. 그래서 부하는 보내지 않았어요.", in.Target))
			t.Why = say(lang,
				"Every step was answered with 404. That is another server than the one the journey belongs to, or its addresses begin differently here.",
				"모든 단계가 404로 답했어요. 이 여정의 서버가 아니거나, 여기서는 주소의 앞부분이 다른 거예요.")
			next = say(lang, "Check the address and the port first.", "주소와 포트부터 확인하세요.")
		case in.Alike:
			t.Headline = say(lang,
				"Every step got the very same page, so no load was sent.",
				"모든 단계가 똑같은 페이지를 받았어요. 그래서 부하는 보내지 않았어요.")
			t.Why = say(lang,
				"That is how a front end answers that sends its one page for every address, or a site that shows its login page to everybody. A test of it would say nothing about the journey.",
				"어느 주소로 가도 같은 페이지를 주는 프런트엔드이거나, 누구에게나 로그인 화면을 보여 주는 사이트가 이렇게 답해요. 그대로 시험하면 이 여정에 대해 알 수 있는 것이 없어요.")
			next = say(lang,
				"Check the port: the server that has the data usually listens on another one. If the site wants a login, give the visitors one.",
				"포트를 확인하세요. 데이터를 주는 서버는 보통 다른 포트에 있어요. 로그인이 필요한 사이트라면 방문자에게 로그인 정보를 주세요.")
		default:
			t.Why, next = in.blockedReason(lang, *step)
		}
		t.Next = []string{next}
	case OutcomeBroke:
		t.Headline = brokeHeadline(lang, a, *step)
		t.Why = in.brokeWhy(lang, a, *step) + besidesPhrase(lang, *step) + suspectPhrase(lang, *step) + inTheWay(lang, in, a, *step)
		switch {
		case rateLimited(step.Worst), step.loggedOut():
			// What they share is no secret then.
		case a.Together:
			t.Why += " " + say(lang,
				"Most steps gave way at the same moment, so look at what they share: the database, the CPU, a connection pool.",
				"거의 모든 단계가 같은 순간에 무너졌어요. 데이터베이스, CPU, 커넥션 풀처럼 함께 쓰는 것을 먼저 보세요.")
		case len(a.With) > 0:
			t.Why += " " + say(lang,
				"Which of them was first, this run can't tell. Look at what they share: the database, the CPU, a connection pool.",
				"어느 쪽이 먼저였는지는 이번 실행으로 알 수 없어요. 데이터베이스, CPU, 커넥션 풀처럼 함께 쓰는 것을 먼저 보세요.")
		}
		if a.StoppedEarly {
			t.Why += " " + say(lang,
				"Nearly everything failed after that, so the load was called off early.",
				"그 뒤로는 거의 다 실패해서 부하를 일찍 멈췄어요.")
		}
		t.Next = in.brokeNext(lang, *step)
		others()
	case OutcomeUnsure:
		t.Headline = say(lang, "This computer was too busy to tell.", "이 컴퓨터가 바빠서 판정하지 못했어요.")
		n, secs := comma(a.Stood.Times), rate(a.Stood.Seconds)
		t.Why = say(lang,
			fmt.Sprintf("It stood still %s times during the run, for %s seconds in all.", n, secs),
			fmt.Sprintf("시험하는 동안 이 컴퓨터가 %s번, 모두 %s초 멈춰 섰어요.", n, secs)) + " "
		if slowed := stalledSteps(lang, a); slowed != "" {
			t.Why += say(lang,
				slowed+" got slow, and that alone may be why. So it may have been the server or this computer.",
				slowed+" 단계가 느려졌는데, 그것만으로도 그럴 수 있어요. 그래서 서버가 느렸는지 이 컴퓨터가 느렸는지 가를 수 없어요.")
		} else {
			t.Why += say(lang,
				"Requests went wrong meanwhile, and that alone may be why. So it may have been the server or this computer.",
				"그 사이에 잘못된 요청이 있었는데, 그것만으로도 그럴 수 있어요. 그래서 서버 탓인지 이 컴퓨터 탓인지 가를 수 없어요.")
		}
		t.Next = []string{say(lang,
			"Close what keeps this computer busy and run it again, or use one that has less to do.",
			"무거운 프로그램을 닫고 다시 돌리거나, 덜 바쁜 컴퓨터에서 돌려 보세요.")}
		others()
	case OutcomeBug:
		wrong := fault(lang, *step)
		switch {
		case in.CutShort:
			t.Headline = say(lang,
				fmt.Sprintf("Stopped early. %s. Whether anything breaks under load takes a full run.", capital(wrong)),
				fmt.Sprintf("중간에 멈췄어요. %s. 부하로 무너지는 단계가 있는지는 끝까지 돌려야 알 수 있어요.", wrong))
		case a.unsure:
			t.Headline = say(lang,
				fmt.Sprintf("%s. Whether anything breaks under load, this computer was too busy to tell.", capital(wrong)),
				fmt.Sprintf("%s. 부하로 무너지는 단계가 있는지는 이 컴퓨터가 바빠서 알 수 없었어요.", wrong))
		case a.Peak.RPS == 0:
			t.Headline = capital(wrong) + "."
		default:
			t.Headline = say(lang,
				fmt.Sprintf("Nothing broke %s, but %s.", upTo(lang, a.Peak), wrong),
				fmt.Sprintf("%s 부하로 무너진 단계는 없어요. 대신 %s.", upTo(lang, a.Peak), wrong))
		}
		switch {
		case step.Fix != "":
			why, next := in.refusedReason(lang, *step)
			if step.State != StateBlocked && step.allowed.times == 0 {
				why = bugWhy(lang, *step) + " " + why
			}
			t.Why, t.Next = why+restWhy(lang, a, step.others), []string{next}
		case step.isBug():
			t.Why = bugWhy(lang, *step) + restWhy(lang, a, step.others)
			t.Next = []string{say(lang,
				"Fix this one first: it needs no load to reproduce, and adding servers won't help.",
				"이것부터 고치세요. 부하 없이도 재현되고, 서버를 늘려도 나아지지 않아요.")}
		case step.others != nil:
			t.Why = lastingPhrase(lang, *step) + inTheWay(lang, in, a, *step) + restWhy(lang, a, step.others)
			t.Next = in.brokeNext(lang, *step)
		default:
			t.Why = failsWhy(lang, a, *step, false) + inTheWay(lang, in, a, *step)
			t.Next = in.brokeNext(lang, *step)
		}
		others()
		t.Why += aside(lang, a)
	case OutcomeHeld:
		if a.uncompared {
			writeUncompared(lang, &t, in, a)
			break
		}
		t.Headline = say(lang,
			fmt.Sprintf("It held. Nothing broke %s.", upTo(lang, a.Peak)),
			fmt.Sprintf("버텼어요. %s 무너진 단계가 없어요.", upTo(lang, a.Peak)))
		t.Why = heldWhy(lang, a)
		t.Next = []string{heldBack(lang, in, a, say(lang,
			"To find the limit, push further.",
			"한계를 찾고 싶으면 부하를 더 올려 보세요."))}
	case OutcomeStopped:
		t.Headline = say(lang, "Stopped before any load was sent.", "부하를 보내기 전에 멈췄어요.")
		if a.Peak.RPS > 0 {
			t.Headline = say(lang,
				fmt.Sprintf("Stopped early. Nothing had broken %s.", upTo(lang, a.Peak)),
				fmt.Sprintf("중간에 멈췄어요. %s 무너진 단계가 없었어요.", upTo(lang, a.Peak)))
			t.Why = heldWhy(lang, a)
		}
		t.Next = []string{say(lang,
			"Let it run to the end to see what breaks first.",
			"무엇이 먼저 무너지는지 보려면 끝까지 돌려 보세요.")}
	default:
		if missed := hardlySeen(a.Steps); len(missed) > 0 {
			writeThin(lang, &t, in, a, missed)
			break
		}
		calls, most := 0, 0
		for _, s := range a.Steps {
			calls, most = calls+s.Crowd.Calls+s.Before.Calls, max(most, s.Crowd.Calls)
		}
		t.Headline = say(lang,
			"Not enough traffic to tell yet.",
			"아직은 판단하기에 요청이 너무 적어요.")
		t.Why = say(lang,
			fmt.Sprintf("It sent only %s.", plural(calls, "request")),
			fmt.Sprintf("보낸 요청이 %s건뿐이에요.", comma(calls)))
		if calls >= 2*thinCalls {
			t.Why = say(lang,
				fmt.Sprintf("While the load climbed, no step got more than %s.", plural(most, "request")),
				fmt.Sprintf("부하를 올리는 동안 어느 단계에도 요청이 %s건 넘게 가지 않았어요.", comma(most)))
		}
		t.Next = []string{say(lang, "Push further or run longer.", "부하를 더 올리거나 더 오래 돌려 보세요.")}
		if calls == 0 && a.NotSent > 0 {
			t.Headline = say(lang, "No request could be sent.", "요청을 하나도 보내지 못했어요.")
			t.Why = say(lang,
				"This computer could not open a single connection. It may have too many open already.",
				"이 컴퓨터가 연결을 하나도 열지 못했어요. 이미 열린 연결이 너무 많아서일 수 있어요.")
			t.Next = []string{say(lang, "Close what uses many connections, or wait a minute, and run it again.", "연결을 많이 쓰는 프로그램을 닫거나 잠시 뒤에 다시 돌려 보세요.")}
		}
	}
	if lost := mostUnprepared(a.Steps); lost != nil {
		if a.Peak.RPS == 0 && a.Outcome == OutcomeThin {
			t.Headline = say(lang,
				lost.Label+" could not be sent, so nothing was tested.",
				lost.Label+" 단계를 보내지 못해서 아무것도 시험하지 못했어요.")
		}
		t.Why += " " + say(lang,
			fmt.Sprintf("%s could not be sent %s, because it needs a value that no step before it had given.", lost.Label, timesOver(lost.unprepared)),
			fmt.Sprintf("%s 단계는 %s번 보내지 못했어요. 이 단계에 필요한 값을 앞에서 준 단계가 없었어요.", lost.Label, comma(lost.unprepared)))
		t.Next = append([]string{say(lang,
			fmt.Sprintf("See in the scenario where the values of %s come from.", lost.Label),
			fmt.Sprintf("%s 단계에 필요한 값이 어디에서 오는지 시나리오에서 확인하세요.", lost.Label))}, t.Next...)
	}
	if sent := len(in.Requests) - a.NotSent; sent > 0 && float64(a.NotSent) >= noticeableNotSent*float64(sent) {
		t.Why += " " + say(lang,
			fmt.Sprintf("This machine could not open enough connections, so %s never left it. That is not the server's doing, and they are not counted.", plural(a.NotSent, "request")),
			fmt.Sprintf("이 컴퓨터가 연결을 더 열지 못해서 요청 %s건은 보내지도 못했어요. 서버 탓이 아니라서 결과에서 뺐어요.", comma(a.NotSent)))
	}
	if a.Stood != nil && a.Outcome != OutcomeUnsure {
		t.Why += " " + say(lang,
			fmt.Sprintf("This computer stood still for %s seconds in all during the run. That time is not held against the server.", rate(a.Stood.Seconds)),
			fmt.Sprintf("시험하는 동안 이 컴퓨터가 모두 %s초 멈춰 섰어요. 그 시간은 서버 탓으로 세지 않았어요.", rate(a.Stood.Seconds)))
	}
	return t
}

// mostUnprepared is the step that could not be sent most often for want of a value, or nil
// when that hardly ever happened.
func mostUnprepared(steps []Step) *Step {
	var most *Step
	for i := range steps {
		s := &steps[i]
		if s.unprepared > 0 && float64(s.unprepared) >= noticeableNotSent*float64(s.overall().Calls) && (most == nil || s.unprepared > most.unprepared) {
			most = s
		}
	}
	return most
}

func timesOver(n int) string {
	if n == 1 {
		return "once"
	}
	return comma(n) + " times"
}

// stalledSteps names the steps that were slow while this computer stood still.
func stalledSteps(lang string, a Analysis) string {
	var labels []string
	for _, s := range a.Steps {
		if s.Stalled {
			labels = append(labels, s.Label)
		}
	}
	return names(lang, labels)
}

// noticeableNotSent is the share of requests this machine failed to send from
// which it is worth a sentence.
const noticeableNotSent = 0.01

// bugPhrase says how a bug shows, as the end of a sentence about the step.
func bugPhrase(lang string, s Step) string {
	fails, code := say(lang, "fails", "실패해요"), refusal(s.Worst)
	switch {
	case s.Symptom == SymptomSlow:
		fails = say(lang, "is slow", "느려요")
	case s.Fix == "":
	case toLogin(s.Worst):
		fails = say(lang, "ends at the login page", "로그인 화면으로 넘어가요")
	case missing(code):
		fails = say(lang, fmt.Sprintf("answers %d", code), withCode(code)+" 답해요")
	default:
		fails = say(lang, fmt.Sprintf("is refused (%d)", code), fmt.Sprintf("거절돼요(%d)", code))
	}
	switch {
	case s.amid:
		return say(lang, fails+" for "+addresses(lang, s)+", even alone", addresses(lang, s)+" 요청에서는 혼자여도 늘 "+fails)
	case len(s.OnlyURLs) > 0 && s.once > 0:
		return say(lang, fails+" for "+addresses(lang, s), addresses(lang, s)+" 요청에서 늘 "+fails)
	case len(s.OnlyURLs) > 0:
		return say(lang, fails+" only for "+addresses(lang, s), addresses(lang, s)+" 요청에서만 "+fails)
	case s.newcomers:
		return say(lang,
			fmt.Sprintf("%s %s for newcomers, even alone", fails, oneIn(lang, s.usual)),
			fmt.Sprintf("처음 온 방문자에게는 혼자여도 %s %s", oneIn(lang, s.usual), fails))
	case s.Again != nil:
		return say(lang,
			fmt.Sprintf("%s for certain visits, and for those every time", fails),
			fmt.Sprintf("어떤 방문에서는 늘 %s", fails))
	default:
		return say(lang,
			fmt.Sprintf("%s %s, even alone", fails, oneIn(lang, s.usual)),
			fmt.Sprintf("혼자여도 %s %s", oneIn(lang, s.usual), fails))
	}
}

// addresses names those that always fail, three at most. Whoever fixes what is named and
// thinks that was all may be wrong: some addresses failed the only time they were asked for.
func addresses(lang string, s Step) string {
	n, more, least := len(s.OnlyURLs), s.BrokenURLs-len(s.OnlyURLs), ""
	if s.once > 0 {
		least = say(lang, "at least ", "적어도 ")
	}
	if more <= 0 {
		return least + strings.Join(s.OnlyURLs, ", ")
	}
	such := s.OnlyURLs[n-1]
	if n > 1 {
		such = strings.Join(s.OnlyURLs[:n-1], ", ") + " and " + such
	}
	return least + say(lang,
		fmt.Sprintf("%s addresses, such as %s", comma(s.BrokenURLs), such),
		fmt.Sprintf("%s 외 주소 %s개의", strings.Join(s.OnlyURLs, ", "), comma(more)))
}

func brokeHeadline(lang string, a Analysis, s Step) string {
	if s.FromStart {
		return failsHeadline(lang, a, s)
	}
	at := *s.BrokeAt
	what := say(lang, s.Label+" breaks first", s.Label+" 단계가 가장 먼저 무너졌어요")
	switch len(a.With) {
	case 0:
	case 1:
		other := a.StepByID(a.With[0]).Label
		what = say(lang,
			fmt.Sprintf("%s and %s break together", s.Label, other),
			fmt.Sprintf("%s 단계와 %s 단계가 함께 무너졌어요", s.Label, other))
	default:
		what = say(lang,
			fmt.Sprintf("%s and %d more steps break together", s.Label, len(a.With)),
			fmt.Sprintf("%s 단계와 다른 %d단계가 함께 무너졌어요", s.Label, len(a.With)))
	}
	if s.Passed > 0 {
		where := say(lang, "at about "+rate(at.RPS)+" requests/s", "초당 "+rate(at.RPS)+"건쯤에서")
		if at.Multiple > 0 {
			where = say(lang, "at "+times(lang, at.Multiple)+" your busiest minute", "로그에서 가장 붐빈 1분의 "+times(lang, at.Multiple)+"에서")
		}
		en := strings.NewReplacer("breaks first", "broke", "break together", "broke together").Replace(what)
		ko := strings.Replace(what, "가장 먼저 ", "", 1)
		n := rate(math.Round(s.Passed))
		return say(lang,
			fmt.Sprintf("%s for %s seconds, %s.", en, n, where),
			fmt.Sprintf("%s %s초 동안 %s.", where, n, ko))
	}
	if at.Multiple > 0 {
		return say(lang,
			fmt.Sprintf("%s, at %s your busiest minute.", what, times(lang, at.Multiple)),
			fmt.Sprintf("%s. 로그에서 가장 붐빈 1분의 %s부터예요.", what, times(lang, at.Multiple)))
	}
	return say(lang,
		fmt.Sprintf("%s, at about %s requests/s.", what, rate(at.RPS)),
		fmt.Sprintf("%s. 초당 %s건쯤부터예요.", what, rate(at.RPS)))
}

// failsHeadline is for a step that went wrong from the first request on under a load that
// never rose: it didn't give way, as far as anybody can tell.
func failsHeadline(lang string, a Analysis, s Step) string {
	name, fails := s.Label+say(lang, "", " 단계가"), say(lang, "fails", "실패했어요")
	if s.Symptom == SymptomSlow {
		fails = say(lang, "is slow", "느렸어요")
	}
	if n := len(a.With); n > 0 {
		name = say(lang, s.Label+" and "+plural(n, "other step"), fmt.Sprintf("%s 단계와 다른 %d단계가", s.Label, n))
		fails = say(lang, strings.NewReplacer("fails", "fail", "is", "are").Replace(fails), fails)
	}
	at := *s.BrokeAt
	when := say(lang, "at about "+rate(at.RPS)+" requests/s", "초당 "+rate(at.RPS)+"건쯤에서")
	switch {
	case at.AtOnce == 1:
		when = say(lang, "for a single visitor", "방문자가 한 명뿐인데도")
	case at.AtOnce > 0:
		when = say(lang, "with "+plural(at.AtOnce, "visitor")+" at once", "방문자 "+comma(at.AtOnce)+"명이 한꺼번에 오자")
	case at.Multiple > 0:
		when = say(lang, "at "+times(lang, at.Multiple)+" your busiest minute", "로그에서 가장 붐빈 1분의 "+times(lang, at.Multiple)+"에서")
	}
	return say(lang, fmt.Sprintf("%s %s %s.", name, fails, when), fmt.Sprintf("%s %s %s.", when, name, fails))
}

// crowdPhrase says what a load is in people, when the log tells how long they stay.
// Requests per second mean little to somebody who has never measured them.
func crowdPhrase(lang string, at Load) string {
	if at.People < 1 || at.AtOnce > 0 {
		return ""
	}
	n := comma(int(math.Round(at.People)))
	return say(lang,
		fmt.Sprintf("At the pace of the people in your log, that is about %s of them at once.", n),
		fmt.Sprintf("로그 속 사람들의 속도라면 동시에 %s명쯤 있는 셈이에요.", n))
}

func (in Input) brokeWhy(lang string, a Analysis, s Step) string {
	at := *s.BrokeAt
	what, rps, rpsKo, more := badPhrase(lang, s, s.Worst), rate(at.RPS)+" requests/s", "초당 "+rate(at.RPS)+"건쯤", ""
	if a.followed >= noticeableRedirects {
		// The multiple of the busiest minute in the headline goes without them.
		rpsKo, more = "리다이렉트까지 "+rpsKo, ", redirects included"
	}
	lead := say(lang,
		fmt.Sprintf("From about %s on%s, %s.", rps, more, what),
		fmt.Sprintf("%s부터 %s.", rpsKo, what))
	switch {
	case s.FromStart:
		lead = what + "."
		if lang == LangEnglish {
			lead = capital(what) + "."
		}
	case s.Passed > 0:
		n := rate(math.Round(s.Passed))
		lead = say(lang,
			fmt.Sprintf("For %s seconds, at about %s%s, %s.", n, rps, more, what),
			fmt.Sprintf("%s에서 %s초 동안 %s.", rpsKo, n, what))
	case s.afterSeconds > 0:
		after := rate(math.Round(s.afterSeconds))
		lead = say(lang,
			fmt.Sprintf("After %s seconds at about %s%s, %s.", after, rps, more, what),
			fmt.Sprintf("%s으로 %s초가 지난 뒤부터 %s.", rpsKo, after, what))
	}
	if crowd := crowdPhrase(lang, at); crowd != "" {
		lead += " " + crowd
	}
	e := s.evidence
	tries, aloneBad := e.alone(), e.aloneBad()
	fine := say(lang, fmt.Sprintf("all %s times", comma(tries)), fmt.Sprintf("%s번 모두", comma(tries)))
	if aloneBad > 0 {
		fine = say(lang, fmt.Sprintf("%s of %s times", comma(tries-aloneBad), comma(tries)), fmt.Sprintf("%s번 중 %s번", comma(tries), comma(tries-aloneBad)))
	}
	switch s.Cause {
	case CauseLoad:
		if rateLimited(s.Worst) {
			return lead + " " + say(lang,
				"The server itself answered \"too many requests\" (429), so this is its rate limit speaking, not its real capacity.",
				"서버가 직접 \"요청이 너무 많다\"(429)고 답했어요. 실제 한계가 아니라 걸어 둔 호출 제한에 먼저 닿은 거예요.")
		}
		why := lead + " "
		if e.AfterCalls > 0 && e.BeforeCalls > 0 {
			why += say(lang,
				fmt.Sprintf("With one visitor at a time it worked %s, before and after. So it's the load, not a bug.", fine),
				fmt.Sprintf("부하를 주기 전과 후에 한 명씩 보냈을 때는 %s 괜찮았어요. 그래서 버그가 아니라 부하 때문이에요.", fine))
		} else {
			why += say(lang,
				fmt.Sprintf("With one visitor at a time it worked %s. So it's the load, not a bug.", fine),
				fmt.Sprintf("한 명씩 보냈을 때는 %s 괜찮았어요. 그래서 버그가 아니라 부하 때문이에요.", fine))
		}
		if a.RecoveredIn >= noticeableRecovery {
			n := comma(int(math.Round(a.RecoveredIn)))
			why += " " + say(lang,
				fmt.Sprintf("It took about %s seconds to recover once the load was gone.", n),
				fmt.Sprintf("부하가 사라진 뒤 회복하는 데 %s초쯤 걸렸어요.", n))
		}
		return why
	case CauseBoth:
		if s.Fix != "" {
			why, _ := in.refusedReason(lang, s)
			return lead + " " + say(lang,
				fmt.Sprintf("But it also goes wrong for a lone visitor (%s of %s), so it isn't the load alone.", comma(aloneBad), comma(tries)),
				fmt.Sprintf("그런데 혼자일 때도 %s번 중 %s번 잘못됐어요. 그래서 부하 때문만은 아니에요.", comma(tries), comma(aloneBad))) + " " + why
		}
		return lead + " " + say(lang,
			fmt.Sprintf("But it also goes wrong for a lone visitor (%s of %s), so there is a bug and the load makes it worse.", comma(aloneBad), comma(tries)),
			fmt.Sprintf("그런데 혼자일 때도 %s번 중 %s번 잘못됐어요. 버그가 있고, 부하가 그걸 키우는 거예요.", comma(tries), comma(aloneBad)))
	case CauseLasting:
		return lead + " " + lastingPhrase(lang, s)
	}
	if s.Passed > 0 {
		return lead + " " + say(lang,
			"After that it coped with just as much load, so it isn't simply too much of it.",
			"그 뒤로는 같은 부하를 잘 버텼어요. 그래서 단순히 부하가 넘친 건 아니에요.")
	}
	return lead + " " + unclearPhrase(lang, s)
}

func lastingPhrase(lang string, s Step) string {
	e := s.evidence
	usedUp := say(lang,
		"So the run has used something up, like the stock of a product or one-time codes, or left something half done.",
		"재고나 일회용 코드처럼 쓰면 없어지는 것이 바닥났거나, 처리하다 만 것이 남은 거예요.")
	broken := s
	if s.spoiled {
		own := s.amidst()
		broken = own[len(own)-1]
	}
	switch {
	case s.loggedOut():
		return say(lang,
			"It worked before the load. By now the server doesn't accept the login any more, not even from a single visitor. So the login has run out, or the server has lost it.",
			"부하를 주기 전에는 괜찮았는데, 지금은 혼자 와도 서버가 로그인을 받아 주지 않아요. 로그인의 기한이 지났거나, 서버가 로그인 상태를 잃어버린 거예요.")
	case len(broken.OnlyURLs) > 0:
		others := say(lang, ", and for nothing else", " 다른 요청은 괜찮아요.")
		if s.spoiled || s.once > 0 || s.otherURLs > 0 || s.others != nil {
			others = ""
		}
		return say(lang,
			fmt.Sprintf("At first everything worked. By now it always fails for %s, alone as well%s. %s", addresses(lang, broken), others, usedUp),
			fmt.Sprintf("처음에는 모두 괜찮았는데, 지금은 %s 요청이 혼자여도 늘 실패해요.%s %s", addresses(lang, broken), others, usedUp))
	case s.usedUp():
		everybody := say(lang, "everybody", "모두")
		if e.FineBad > 0 {
			everybody = say(lang, "nearly everybody", "거의 모두")
		}
		return say(lang,
			fmt.Sprintf("At first it worked for %s. The visits that went wrong still do, now that they come alone (%s of %s), and others get through. %s", everybody, comma(e.AgainBad), comma(e.AgainCalls), usedUp),
			fmt.Sprintf("처음에는 %s 괜찮았어요. 그런데 부하 중에 잘못된 방문은 혼자 다시 보내도 잘못되고(%s번 중 %s번), 다른 방문은 괜찮아요. %s", everybody, comma(e.AgainCalls), comma(e.AgainBad), usedUp))
	case e.AfterCalls == 0:
		return say(lang,
			"It worked for one visitor before the load. Now that the load is gone, not even a single visitor gets this far, so the server hasn't recovered.",
			"부하를 주기 전에는 괜찮았는데, 부하가 사라진 지금은 한 명도 여기까지 오지 못해요. 서버가 아직 회복하지 못한 거예요.")
	}
	return say(lang,
		fmt.Sprintf("It worked for one visitor before the load, but goes wrong now that the load is gone (%s of %s). Either it hasn't recovered, or the run used something up, like stock or one-time codes.", comma(e.AfterBad), comma(e.AfterCalls)),
		fmt.Sprintf("부하를 주기 전에는 괜찮았는데, 부하가 사라진 지금은 혼자여도 %s번 중 %s번 잘못돼요. 아직 회복하지 못했거나, 재고나 일회용 코드처럼 쓰면 없어지는 것이 바닥난 거예요.", comma(e.AfterCalls), comma(e.AfterBad)))
}

// usedUp reports whether only the visits that went wrong in the crowd still do.
func (s Step) usedUp() bool {
	e := s.evidence
	return s.Cause == CauseLasting && (s.spoiled || len(s.OnlyURLs) > 0 || s.Again != nil && share(e.AfterBad-e.AgainBad, e.AfterCalls-e.AgainCalls) < 0.5)
}

// loggedOut reports whether the server has stopped accepting a login that worked at first.
func (s Step) loggedOut() bool {
	return s.Cause == CauseLasting && !s.spoiled && len(s.OnlyURLs) == 0 && (mainFailure(s.Worst) == http.StatusUnauthorized || toLogin(s.Worst))
}

// inTheWay warns that the visitors may get in each other's way, because there are fewer
// logins than visitors: they put things into the same cart, for example, and one of them
// buys it. That looks just like too much load, and the server may be fine. The same goes
// for visitors who all send the very same.
func inTheWay(lang string, in Input, a Analysis, s Step) string {
	switch {
	case s.mayBeUsedUp():
		return " " + in.maybeUsedUp(lang, s)
	case s.Cause == CauseLasting, s.apart != nil:
		return ""
	case !in.shared(a.Peak) && s.collides:
		why, _ := in.sameForAll(lang)
		return " " + why
	case !in.shared(a.Peak) || !s.writes && refusal(s.Worst) == 0:
		return ""
	}
	who := say(lang, "All visitors come with the same login here.", "여기서는 방문자가 모두 같은 계정으로 들어와요.")
	if in.Logins > 1 {
		who = say(lang,
			fmt.Sprintf("There are only %s logins here for up to %s visitors at a time.", comma(in.Logins), rate(a.Peak.Visitors)),
			fmt.Sprintf("여기서는 계정 %s개를 한 번에 %s명까지 나눠 써요.", comma(in.Logins), rate(a.Peak.Visitors)))
	}
	return " " + who + " " + say(lang,
		"If they get in each other's way, as with one cart for everybody, the test itself causes this. Give each visitor a login of their own to rule that out.",
		"장바구니 하나를 함께 쓸 때처럼 서로 방해한 탓일 수도 있어요. 방문자마다 다른 계정을 주면 확인할 수 있어요.")
}

// besidesPhrase explains why there are failures of a lone visitor in the numbers that
// the answer does not speak of.
func besidesPhrase(lang string, s Step) string {
	b := s.besides
	if b.tries == 0 {
		return ""
	}
	got := say(lang, "no answer", "응답 없음")
	if b.status > 0 {
		got = strconv.Itoa(b.status)
	}
	return " " + say(lang,
		fmt.Sprintf("%s failed for another reason (%s), so that is left out here.", plural(b.tries, "lone request"), got),
		fmt.Sprintf("한 명씩 보낸 요청 중 %s번은 다른 이유(%s)로 실패해서 여기서는 세지 않았어요.", comma(b.tries), got))
}

// suspectPhrase names the address that may be why it didn't always work for a lone visitor.
func suspectPhrase(lang string, s Step) string {
	if s.suspect == "" || s.apart != nil || len(s.OnlyURLs) > 0 {
		return ""
	}
	return " " + say(lang,
		fmt.Sprintf("The only errors of a lone visitor were for %s, so that one may have a fault of its own.", s.suspect),
		fmt.Sprintf("혼자 보냈을 때 난 오류는 모두 %s 요청에서 나왔어요. 이 주소에는 따로 문제가 있을 수 있어요.", s.suspect))
}

// noticeableRecovery is the recovery time in seconds worth a sentence. Below it
// the wait is mostly our own pause between the crowd and the replays.
const noticeableRecovery = 3

func unclearPhrase(lang string, s Step) string {
	tries := s.evidence.alone()
	if s.collides {
		clean := tries - s.evidence.aloneBad()
		return say(lang,
			fmt.Sprintf("With one visitor at a time it worked %s of %s times. So it takes several at once, but that need not be the load.", comma(clean), comma(tries)),
			fmt.Sprintf("한 명씩 보냈을 때는 %s번 중 %s번 괜찮았어요. 여럿이 와야 생기는 일인데, 꼭 부하 때문은 아닐 수 있어요.", comma(tries), comma(clean)))
	}
	if s.BrokeAt != nil && s.BrokeAt.AtOnce == 1 {
		return say(lang, "Nobody else was there, so it isn't the load.", "다른 방문자가 없었으니 부하 때문은 아니에요.")
	}
	if tries == 0 {
		return say(lang,
			"Load or bug? This run can't say: it never tried the step with a single visitor.",
			"부하인지 버그인지는 이번 실행으로 알 수 없어요. 한 명만 보내 본 적이 없어서예요.")
	}
	if s.TriesLeft > 0 {
		clean, more := tries-s.evidence.aloneBad(), comma(s.TriesLeft)+" more clean tries"
		if s.TriesLeft == 1 {
			more = "1 more clean try"
		}
		return say(lang,
			fmt.Sprintf("Load or bug? Not settled: alone it worked %s of %s times, and it takes about %s to rule a bug out.", comma(clean), comma(tries), more),
			fmt.Sprintf("부하인지 버그인지는 아직 몰라요. 혼자서는 %s번 중 %s번 괜찮았는데, 버그가 아니라고 말하려면 %s번쯤 더 확인해야 해요.", comma(tries), comma(clean), comma(s.TriesLeft)))
	}
	return say(lang,
		"It happened too rarely to say whether load or a bug causes it.",
		"너무 드물게 일어나서 부하 때문인지 버그인지 말할 수 없어요.")
}

func (in Input) brokeNext(lang string, s Step) []string {
	var first string
	switch {
	case s.collides && in.Logins > 0:
		first = say(lang,
			"Give each visitor a login of their own first. "+in.testAccounts(lang)+" If it still happens then, it is the load.",
			"먼저 방문자마다 다른 계정을 주세요. "+in.testAccounts(lang)+" 그래도 생기면 부하 때문이에요.")
	case s.collides:
		_, first = in.sameForAll(lang)
	case s.Fix != "":
		_, first = in.refusedReason(lang, s)
	case s.Passed > 0 && s.Cause == CauseUnclear:
		first = say(lang,
			"Look in the server log for what happened in those seconds: a restart, new servers starting up, a cache that had to fill.",
			"그 사이 서버에 무슨 일이 있었는지 로그에서 찾아보세요. 재시작, 서버 증설, 캐시 채우기 같은 일이에요.")
	case s.Cause == CauseUnclear && s.TriesLeft > 0 && s.evidence.alone() > 0:
		first = say(lang,
			"Check longer to settle whether it is the load or a bug.",
			"더 오래 확인하면 부하인지 버그인지 가릴 수 있어요.")
	case rateLimited(s.Worst):
		first = say(lang,
			"If the limit is on purpose, raise it for this test. If not, you just found it.",
			"일부러 건 제한이면 시험하는 동안만 올려 두세요. 몰랐던 제한이면 방금 찾은 거예요.")
	case s.loggedOut():
		first = say(lang,
			"See how long a login lasts on this server. For the test it has to last longer than the run.",
			"이 서버의 로그인이 얼마나 오래가는지 확인하세요. 시험이 끝날 때까지는 끊기지 않아야 해요.")
	case s.usedUp():
		first = say(lang,
			"See what these visits need that is gone: the stock of a product, a coupon, a seat. Give the test plenty of it.",
			"이 방문들이 쓰는 것 중 무엇이 바닥났는지 보세요. 상품 재고, 쿠폰, 좌석 같은 거예요. 시험용으로는 넉넉히 채워 두세요.")
	case s.Cause == CauseLasting:
		first = say(lang,
			fmt.Sprintf("Check %s right now, while it is still in that state.", s.Label),
			fmt.Sprintf("지금 바로 %s 단계를 살펴보세요. 아직 그 상태예요.", s.Label))
	case s.Symptom == SymptomSlow || mainWay(s.Worst).class == obs.TimeoutClass:
		// Nobody writes down the visitors who gave up, so there is no error to look for.
		first = say(lang,
			fmt.Sprintf("Find what %s waits for: a slow query, a lock, a connection pool, another service.", s.Label),
			fmt.Sprintf("%s 단계가 무엇을 기다리는지 찾아보세요. 느린 쿼리, 락, 커넥션 풀, 다른 서비스 중에 있을 거예요.", s.Label))
	case toLogin(s.Worst):
		first = say(lang,
			fmt.Sprintf("Find out why %s sends people to the login page. The server log may say so.", s.Label),
			fmt.Sprintf("%s 단계가 왜 로그인 화면으로 보내는지 찾아보세요. 서버 로그에 있을 수 있어요.", s.Label))
	default:
		first = say(lang,
			fmt.Sprintf("Look in the server log for the %s errors of %s.", topStatus(lang, s.Worst), s.Label),
			fmt.Sprintf("서버 로그에서 %s 단계의 %s 오류를 찾아보세요.", s.Label, topStatus(lang, s.Worst)))
	}
	return []string{first, say(lang,
		"After the fix, run it again. The journey and the load stay the same, so the two results compare.",
		"고친 뒤 다시 돌려 보세요. 여정과 부하가 그대로라 두 결과를 바로 비교할 수 있어요.")}
}

func bugWhy(lang string, s Step) string {
	e := s.evidence
	tries, aloneBad := e.alone(), e.aloneBad()
	if s.State == StateBlocked {
		return say(lang,
			fmt.Sprintf("It failed every time for a single visitor (%s of %s).", comma(s.Before.Failed), comma(s.Before.Calls)),
			fmt.Sprintf("한 명만 보내도 매번 실패했어요(%s번 중 %s번).", comma(s.Before.Calls), comma(s.Before.Failed)))
	}
	if s.others != nil {
		return say(lang,
			fmt.Sprintf("It always fails for %s, alone or in a crowd.", addresses(lang, s)),
			fmt.Sprintf("%s 요청에서 늘 실패해요. 혼자든 여럿이든 똑같아요.", addresses(lang, s)))
	}
	if len(s.OnlyURLs) > 0 {
		rest := say(lang, "Every other request to this step is fine.", "나머지 요청은 모두 괜찮아요.")
		if s.otherURLs > 0 {
			rest = say(lang, "Nearly every other request to this step is fine.", "나머지 요청은 거의 다 괜찮아요.")
		}
		if s.once > 0 {
			more := "One more address failed the only time anybody asked for it."
			if s.once > 1 {
				more = comma(s.once) + " more addresses failed the only time anybody asked for them."
			}
			return say(lang,
				fmt.Sprintf("It always fails for %s, alone or in a crowd. %s %s", addresses(lang, s), more, rest),
				fmt.Sprintf("%s 요청에서 늘 실패해요. 혼자든 여럿이든 똑같아요. 한 번만 보냈는데 실패한 주소도 %s개 더 있어요. 이 단계의 %s", addresses(lang, s), comma(s.once), rest))
		}
		return say(lang,
			fmt.Sprintf("It fails only for %s, alone or in a crowd. %s", addresses(lang, s), rest),
			fmt.Sprintf("%s 요청에서만 실패해요. 혼자든 여럿이든 똑같아요. 이 단계의 %s", addresses(lang, s), rest))
	}
	if s.newcomers {
		wrong := say(lang, "goes wrong", "실패해요")
		if s.Symptom == SymptomSlow {
			wrong = say(lang, "is slow", "느려요")
		}
		again := tries - e.FirstCalls
		return say(lang,
			fmt.Sprintf("It %s %s for newcomers only, alone (%s of %s) as much as in a crowd (%s). Those who came a second time got through (%s of %s). So look at what happens the first time only, like making an account or filling a cache.",
				wrong, oneIn(lang, s.usual), comma(e.FirstBad), comma(e.FirstCalls), percent(share(e.CrowdBad, e.CrowdCalls)), comma(again-(aloneBad-e.FirstBad)), comma(again)),
			fmt.Sprintf("처음 온 방문자만 %s %s. 혼자 와도(%s번 중 %s번) 몰렸을 때(%s)와 다르지 않아요. 같은 방문자가 다시 오면 괜찮았어요(%s번 중 %s번). 계정 만들기나 캐시 채우기처럼 처음에만 하는 일을 살펴보세요.",
				oneIn(lang, s.usual), wrong, comma(e.FirstCalls), comma(e.FirstBad), percent(share(e.CrowdBad, e.CrowdCalls)), comma(again), comma(again-(aloneBad-e.FirstBad))))
	}
	if a := s.Again; a != nil {
		why := say(lang,
			fmt.Sprintf("It goes wrong for certain visits only (%s of all). Walked again, alone, the same ones went wrong again (%s of %s), so it depends on who comes or what they send.", percent(s.usual), comma(a.Bad), comma(a.Visits)),
			fmt.Sprintf("어떤 방문에서만 잘못돼요(전체의 %s). 그 방문을 한 명씩 다시 보내도 또 잘못됐어요(%s번 중 %s번). 누가 오는지, 무엇을 보내는지에 달렸어요.", percent(s.usual), comma(a.Visits), comma(a.Bad)))
		return why
	}
	if s.Symptom == SymptomSlow {
		return say(lang,
			fmt.Sprintf("Even for a single visitor it is now and then very slow (%s of %s took over %s).", comma(aloneBad), comma(tries), millis(lang, s.SlowAfterMs)),
			fmt.Sprintf("혼자여도 가끔 아주 느려요(%s번 중 %s번이 %s 넘게 걸렸어요).", comma(tries), comma(aloneBad), millis(lang, s.SlowAfterMs)))
	}
	if e.CrowdBad == 0 {
		// It was stopped early, or hardly anybody gets this far.
		came, cameKo := plural(e.CrowdCalls, "request"), "요청이 "+comma(e.CrowdCalls)+"건만 갔어요."
		if e.CrowdCalls == 0 {
			came, cameKo = "no request", "요청이 한 건도 가지 않았어요."
		}
		return say(lang,
			fmt.Sprintf("It failed for a single visitor (%s of %s). The crowd sent %s here.", comma(aloneBad), comma(tries), came),
			fmt.Sprintf("한 명씩 보냈을 때 %s번 중 %s번 실패했어요. 부하를 보내는 동안 이 단계에는 %s", comma(tries), comma(aloneBad), cameKo))
	}
	why := say(lang,
		fmt.Sprintf("It fails %s, for a single visitor (%s of %s) as much as in a crowd (%s).", oneIn(lang, s.usual), comma(aloneBad), comma(tries), percent(share(e.CrowdBad, e.CrowdCalls))),
		fmt.Sprintf("혼자든 몰리든 %s 실패해요(혼자일 때 %s번 중 %s번, 몰렸을 때 %s).", oneIn(lang, s.usual), comma(tries), comma(aloneBad), percent(share(e.CrowdBad, e.CrowdCalls))))
	if s.turnedDown() && s.fickle() {
		// A 401 or a 404 looks like the visitor's fault. Whoever reads the server log would
		// think so, too.
		why += " " + letInAgain(lang, s) + say(lang, ", so it isn't what they send.", " 그러니 보내는 내용 탓이 아니에요.")
	}
	return why
}

// writeUncompared is for a run in which nobody came alone and the load never rose, so that
// nobody knows how fast the server usually is. One that took eighty times as long as usual
// was said to have held.
func writeUncompared(lang string, t *Text, in Input, a Analysis) {
	failed, slowest := 0, a.Steps[0]
	for _, s := range a.Steps {
		failed += s.Crowd.Failed
		if s.Crowd.P50 > slowest.Crowd.P50 {
			slowest = s
		}
	}
	t.Headline = say(lang, "No errors "+upTo(lang, a.Peak)+".", upTo(lang, a.Peak)+" 오류가 없었어요.")
	if failed > 0 {
		t.Headline = say(lang, "Hardly any errors "+upTo(lang, a.Peak)+".", upTo(lang, a.Peak)+" 오류가 거의 없었어요.")
	}
	took := millis(lang, slowest.Crowd.P50)
	t.Why = heldWhy(lang, a) + " " + say(lang,
		fmt.Sprintf("%s was the slowest step: half of its answers took %s or longer. Whether that is slower than usual, this run can't tell, because nobody came alone.", slowest.Label, took),
		fmt.Sprintf("%s 단계가 가장 느렸어요. 답의 절반이 %s 넘게 걸렸어요. 평소보다 느린 것인지는 한 명만 보내 본 적이 없어서 알 수 없어요.", slowest.Label, took))
	t.Next = []string{heldBack(lang, in, a, say(lang,
		"Let one visitor go first and then more and more of them. That shows how fast it usually is, and what the load makes of it.",
		"한 명부터 보내고 점점 늘려 보세요. 그래야 평소 속도를 알고, 부하가 얼마나 느리게 만드는지도 알 수 있어요."))}
}

func heldWhy(lang string, a Analysis) string {
	why := say(lang,
		fmt.Sprintf("%s of %s visits went through without an error.", comma(a.Visits.Clean), comma(a.Visits.Total)),
		fmt.Sprintf("방문 %s번 중 %s번이 오류 없이 끝났어요.", comma(a.Visits.Total), comma(a.Visits.Clean)))
	if crowd := crowdPhrase(lang, a.Peak); crowd != "" {
		why = crowd + " " + why
	}
	return why + redirects(lang, a) + aside(lang, a)
}

// noticeableRedirects is the share of all requests from which they are worth a word.
const noticeableRedirects = 0.1

// redirects tells that a good part of the requests was no visitor's step. The target
// had to answer them all the same, so they count for the load, but fewer visitors came
// for it.
func redirects(lang string, a Analysis) string {
	if a.followed < noticeableRedirects {
		return ""
	}
	return " " + say(lang,
		fmt.Sprintf("%s of the requests only followed a redirect, so that many fewer visitors came.", percent(a.followed)),
		fmt.Sprintf("요청의 %s는 리다이렉트를 따라간 거라, 방문자는 그만큼 적게 왔어요.", percent(a.followed)))
}

// aside tells what else there is to know when nothing broke: which step was in trouble for
// a moment, or now and then, and which ones nobody can speak for.
func aside(lang string, a Analysis) string {
	var worst *Step
	stumbles := 0
	for i := range a.Steps {
		s := &a.Steps[i]
		if s.State != StateFailing || s.Stalled || s.ID == a.Step || s.Cause == CauseBug || s.allowed.times > 0 {
			continue
		}
		if s.stumble != nil {
			stumbles++
		}
		if worst == nil || s.stumble != nil && worst.stumble == nil ||
			(s.stumble != nil) == (worst.stumble != nil) && s.overall().Share() > worst.overall().Share() {
			worst = s
		}
	}
	text := ""
	switch {
	case worst == nil:
	case worst.stumble != nil:
		text = " " + stumbleText(lang, *worst, stumbles-1)
	case worst.failsByItself():
		text = " " + say(lang,
			fmt.Sprintf("Besides, %s %s.", worst.Label, failsPhrase(lang, *worst)),
			fmt.Sprintf("그리고 %s 단계가 %s.", worst.Label, failsPhrase(lang, *worst)))
	case worst.Cause == CauseLasting && worst.evidence.AfterBad > 0:
		bad, calls := comma(worst.evidence.AfterBad), comma(worst.evidence.AfterCalls)
		text = " " + say(lang,
			fmt.Sprintf("%s worked before the load, but went wrong %s of %s times after it.", worst.Label, bad, calls),
			fmt.Sprintf("%s 단계는 부하를 주기 전에는 괜찮았는데, 부하가 사라진 뒤에는 %s번 중 %s번 잘못됐어요.", worst.Label, calls, bad))
	default:
		part := worst.Crowd
		if part.Bad() == 0 {
			part = worst.overall()
		}
		bad, calls := comma(part.Bad()), comma(part.Calls)
		text = " " + say(lang,
			fmt.Sprintf("%s went wrong now and then (%s of %s requests), too rarely to call it broken.", worst.Label, bad, calls),
			fmt.Sprintf("%s 단계는 가끔 잘못됐지만(%s번 중 %s번) 무너졌다고 할 정도는 아니에요.", worst.Label, calls, bad))
	}
	var rare []string
	nobody := true
	for _, s := range a.Steps {
		if s.State == StateThin || s.State == StateUnseen {
			rare, nobody = append(rare, s.Label), nobody && s.State == StateUnseen
		}
	}
	if len(rare) > 0 && a.Peak.RPS > 0 && nobody {
		text += " " + say(lang,
			fmt.Sprintf("Nobody came to %s, so there is nothing to say about %s.", names(lang, rare), itOrThem(len(rare))),
			fmt.Sprintf("%s 단계에는 아무도 가지 않아서 판단할 것이 없어요.", names(lang, rare)))
	} else if len(rare) > 0 && a.Peak.RPS > 0 {
		text += " " + say(lang,
			fmt.Sprintf("Too few visitors came to %s to say anything about %s.", names(lang, rare), itOrThem(len(rare))),
			fmt.Sprintf("%s 단계는 방문자가 너무 적게 와서 판단하지 못했어요.", names(lang, rare)))
	}
	return text
}

// stumbleText tells about trouble that came once and went again. others is how many more
// steps had some.
func stumbleText(lang string, s Step, others int) string {
	st, who := s.stumble, s.Label+say(lang, "", " 단계")
	if others > 0 {
		who = say(lang, s.Label+" and "+plural(others, "more step"), fmt.Sprintf("%s 단계와 다른 %d단계", s.Label, others))
	}
	bad, n := comma(st.bad), comma(st.n)
	if st.cut {
		return say(lang,
			fmt.Sprintf("When you stopped, %s had just begun to go wrong (%s of the last %s requests). Let it run on to see whether that stays.", who, bad, n),
			fmt.Sprintf("멈추기 직전에 %s에서 문제가 생기기 시작했어요(마지막 요청 %s건 중 %s건). 계속 돌려야 그대로 무너지는지 알 수 있어요.", who, n, bad))
	}
	if st.before > 0 {
		last := rate(math.Max(1, math.Round(st.lasted)))
		return say(lang,
			fmt.Sprintf("In the last %s of the crowd %s went wrong (%s of %s requests). The same load had been fine for %s before, so it may be a coincidence. Run it again to see whether it comes back.", seconds(last), who, bad, n, seconds(rate(math.Round(st.before)))),
			fmt.Sprintf("마지막 %s초 동안 %s에서 문제가 생겼어요(요청 %s건 중 %s건). 그 전까지 같은 부하를 %s초 버텼으니 우연일 수 있어요. 다시 돌려서 또 그러는지 확인해 보세요.", last, who, n, bad, rate(math.Round(st.before))))
	}
	return say(lang,
		fmt.Sprintf("%s went wrong %s (%s of the %s requests in that time) and then coped with the same load. So it was a pause and not too much load. If it comes back in the next run, look for what causes it.", who, moment(lang, st.lasted), bad, n),
		fmt.Sprintf("%s에서 %s 문제가 생겼다가(그 사이의 요청 %s건 중 %s건) 같은 부하에서 다시 괜찮아졌어요. 부하가 넘친 게 아니라 잠깐 멈칫한 거예요. 다음 실행에서도 그러면 원인을 찾아보세요.", who, moment(lang, st.lasted), n, bad))
}

func itOrThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

func seconds(n string) string {
	if n == "1" {
		return "second"
	}
	return n + " seconds"
}

func moment(lang string, secs float64) string {
	if secs < 1.5 {
		return say(lang, "for a moment", "잠깐")
	}
	n := rate(math.Round(secs))
	return say(lang, "for about "+n+" seconds", n+"초쯤")
}

// names lists steps, three at most.
func names(lang string, labels []string) string {
	const most = 3
	if more := len(labels) - most; more > 0 {
		return strings.Join(labels[:most], ", ") + say(lang, fmt.Sprintf(" and %d more", more), fmt.Sprintf(" 외 %d개", more))
	}
	return strings.Join(labels, ", ")
}

// writeThin explains that the run was over before enough visitors had come to a step.
func writeThin(lang string, t *Text, in Input, a Analysis, missed []Step) {
	var labels []string
	for _, s := range missed {
		labels = append(labels, s.Label)
	}
	first := missed[0]
	t.Headline = say(lang,
		fmt.Sprintf("Too few visitors got to %s to tell whether it holds.", names(lang, labels)),
		fmt.Sprintf("%s 단계까지 간 방문자가 너무 적어서 버티는지 알 수 없어요.", names(lang, labels)))
	t.Why = say(lang,
		fmt.Sprintf("The run sent %s, but only %s came to %s. The other steps held %s.", plural(a.begun, "visit"), plural(first.Crowd.Calls, "request"), first.Label, upTo(lang, a.Peak)),
		fmt.Sprintf("방문 %s번을 보냈는데 %s 단계에는 요청이 %s건만 갔어요. 나머지 단계는 %s 버텼어요.", comma(a.begun), first.Label, comma(first.Crowd.Calls), upTo(lang, a.Peak)))
	t.Next = []string{heldBack(lang, in, a, say(lang,
		"Run it longer: a visit takes its time, and the last steps come late.",
		"더 오래 돌려 보세요. 방문 하나가 끝까지 가는 데 시간이 걸려서 뒤쪽 단계는 늦게 시작돼요."))}
}

// heldBack says what to do when it was the run itself that kept the load from rising any
// further, and next when it was not.
func heldBack(lang string, in Input, a Analysis, next string) string {
	switch {
	case in.piledUp(a.Visits.Total):
		return say(lang,
			fmt.Sprintf("The load could not climb any further: a run keeps at most %s visits open, and they pile up when answers take long. Pushing harder changes nothing then.", comma(in.MostAtOnce)),
			fmt.Sprintf("한 번에 열어 두는 방문은 %s개까지라 부하가 더 오르지 못했어요. 서버의 답이 느리면 이렇게 쌓여요. 그때는 부하를 더 올려도 달라지지 않아요.", comma(in.MostAtOnce)))
	case in.MostRPS > 0 && a.Peak.RPS >= nearLimit*float64(in.MostRPS):
		further := say(lang, "To go further, ask for more requests per second.", "더 보내려면 초당 요청 수를 더 높게 정하세요.")
		if in.ByMachine {
			further = say(lang, "One machine sends no more than that, so use several to go further.", "한 대로는 여기까지예요. 더 보내려면 여러 대로 나눠 보내세요.")
		}
		return say(lang,
			fmt.Sprintf("tmula's own limit of %s requests/s held the load back, so the server may take more. %s", comma(in.MostRPS), further),
			fmt.Sprintf("tmula에 걸린 상한(초당 %s건)에 닿아서 더 보내지 못했어요. 서버는 더 버틸 수도 있어요. %s", comma(in.MostRPS), further))
	}
	return next
}

// unreachableReason explains why nothing at all came back.
func unreachableReason(lang string, p Problem) (why, next string) {
	again := say(lang, "Check the address, then start again.", "주소를 확인하고 다시 시작하세요.")
	switch p {
	case ProblemRefused:
		return say(lang,
				"Nothing is listening there: the server isn't running, or the port is a different one.",
				"그 주소에서 응답하는 서버가 없어요. 서버가 꺼져 있거나 포트가 달라요."),
			say(lang, "Start the server or correct the port, then start again.", "서버를 켜거나 포트를 고친 뒤 다시 시작하세요.")
	case ProblemNotFound, ProblemInvalid:
		return say(lang, "There is no server with that name.", "그런 이름의 서버를 찾을 수 없어요."), again
	case ProblemTLS:
		return say(lang,
				"The secure connection failed: this machine doesn't trust the server's certificate, or the server doesn't speak HTTPS on that port.",
				"보안 연결을 맺지 못했어요. 이 컴퓨터가 서버의 인증서를 믿지 않거나, 그 포트가 HTTPS가 아니에요."),
			say(lang, "Use http:// if it has no certificate. If it has its own, allow it and start again.", "인증서가 없는 서버라면 http://로 적으세요. 자체 인증서라면 허용하고 다시 시작하세요.")
	case ProblemTimeout:
		return say(lang,
			"The address exists, but no answer came in time. A firewall or a VPN is the usual reason.",
			"주소는 있는데 제한 시간 안에 답이 오지 않았어요. 방화벽이나 VPN 때문일 때가 많아요."), again
	case ProblemOther:
		return say(lang,
				"Something is listening there, but it doesn't answer in HTTP. Usually the port is a different one.",
				"그 포트에 무언가 켜져 있지만 HTTP로 답하지 않아요. 포트가 다를 때가 많아요."),
			say(lang, "Correct the port, then start again.", "포트를 고친 뒤 다시 시작하세요.")
	default:
		return say(lang,
			"Every request failed before the server said anything. Usually the server isn't running, or the address or port is wrong.",
			"모든 요청이 서버의 답을 받기 전에 실패했어요. 보통은 서버가 꺼져 있거나 주소나 포트가 달라요."), again
	}
}

// brokeAt is the load at which a step gave way. For one that did so after the first, while the
// load was no higher than then, it is after how many seconds: "broke at 60 requests/s" below
// "breaks first, at 67" reads as if it had been the other way round.
func (a *Analysis) brokeAt(s Step) (rps, later float64) {
	first := a.StepByID(a.Step)
	if a.Outcome != OutcomeBroke || first == nil || first.BrokeAt == nil || s.BrokeAt.Second < first.BrokeAt.Second ||
		math.Round(s.BrokeAt.RPS) > math.Round(first.BrokeAt.RPS) {
		return s.BrokeAt.RPS, 0
	}
	if !slices.Contains(a.With, s.ID) {
		later = math.Round(s.BrokeAt.Second - first.BrokeAt.Second)
	}
	return first.BrokeAt.RPS, later
}

// stepPhrase is the few words shown next to a step on the map and in the table.
func (a *Analysis) stepPhrase(lang string, s Step) string {
	switch s.State {
	case StateUnseen:
		return say(lang, "no visitor got this far", "여기까지 온 방문자가 없어요")
	case StateThin:
		if s.Skipped > s.Crowd.Calls {
			return say(lang, "too few visits got here without an error before it", "앞에서 막힌 방문이 많아 판단하기 일러요")
		}
		if s.Crowd.Calls == 0 {
			return say(lang, "nobody got this far under load", "부하를 보낼 때는 여기까지 온 방문자가 없어요")
		}
		return say(lang, fmt.Sprintf("only %s, too few to judge", plural(s.Crowd.Calls, "request")), fmt.Sprintf("요청 %d건뿐이라 판단하기 일러요", s.Crowd.Calls))
	case StateOK:
		if s.Crowd.Calls == 0 {
			return say(lang, "fine with one visitor", "한 명일 때는 괜찮아요")
		}
		return say(lang, "fine all the way", "끝까지 괜찮아요")
	case StateBlocked:
		return say(lang, "fails every time, even alone", "혼자여도 매번 실패해요")
	}
	if s.State == StateBroken && s.BrokeAt != nil && !s.FromStart {
		rps, later := a.brokeAt(s)
		when := say(lang, "broke at "+rate(rps)+" requests/s", "초당 "+rate(rps)+"건에서 ")
		if later > 0 {
			when = say(lang, "broke "+plural(int(later), "second")+" later", rate(later)+"초 뒤에 ")
		}
		if s.Passed > 0 {
			n := rate(math.Round(s.Passed))
			when += say(lang, " for "+n+" seconds", n+"초 동안 ")
		}
		return when + say(lang, "", "무너졌어요")
	}
	if s.Stalled {
		return say(lang, "slow, but it may have been this computer", "느렸지만 이 컴퓨터 탓일 수 있어요")
	}
	if s.stumble != nil && s.stumble.cut && !s.isBug() {
		return say(lang, "began to go wrong when you stopped", "멈추기 직전에 문제가 생기기 시작했어요")
	}
	if s.stumble != nil && !s.isBug() {
		return say(lang, "went wrong "+moment(lang, s.stumble.lasted)+" only", moment(lang, s.stumble.lasted)+"만 문제가 있었어요")
	}
	if s.Cause == CauseBug {
		return bugPhrase(lang, s)
	}
	return failsPhrase(lang, s)
}

// failsPhrase says how often a step goes wrong, and when it does if that is known.
func failsPhrase(lang string, s Step) string {
	verb := say(lang, "fails", "실패해요")
	if s.Symptom == SymptomSlow {
		verb = say(lang, "is slow", "느려요")
	}
	if s.Cause == CauseLasting {
		switch {
		case s.allowed.times > 0:
			return say(lang, fmt.Sprintf("is refused by now (%d)", s.allowed.status), fmt.Sprintf("이제 거절돼요(%d)", s.allowed.status))
		case s.amid:
			return say(lang,
				fmt.Sprintf("by now %s for %s, even alone (%s)", verb, addresses(lang, s), topStatus(lang, s.Worst)),
				fmt.Sprintf("이제 %s 요청에서 혼자여도 %s(%s)", addresses(lang, s), verb, topStatus(lang, s.Worst)))
		case len(s.OnlyURLs) > 0:
			return say(lang, "by now "+verb+" for "+addresses(lang, s), "이제 "+addresses(lang, s)+" 요청에서 "+verb)
		case s.usedUp():
			return say(lang, "by now "+verb+" for certain visits", "이제 어떤 방문에서는 늘 "+verb)
		case s.Crowd.Bad() == 0:
			return say(lang, verb+" now that the load is gone", "부하가 사라진 뒤부터 "+verb)
		}
		return say(lang, "still "+verb+" now that the load is gone", "부하가 사라진 뒤에도 "+verb)
	}
	if s.Crowd.Bad() == 0 {
		return say(lang, verb+" now and then", "가끔 "+verb)
	}
	if s.Alone.Calls == 0 || s.Cause == CauseUnclear {
		bad := oneIn(lang, s.Crowd.Share())
		return say(lang, verb+" "+bad, bad+" "+verb)
	}
	bad := oneIn(lang, s.Worst.Share())
	return say(lang, fmt.Sprintf("%s %s when busy", verb, bad), fmt.Sprintf("붐비면 %s %s", bad, verb))
}

// restWhy tells what else went wrong with a step when the answer is about a few of its addresses. s
// is the step without them.
func restWhy(lang string, a Analysis, s *Step) string {
	switch {
	case s == nil:
		return ""
	case s.stumble == nil && !s.isBug():
		return " " + failsWhy(lang, a, *s, true)
	}
	why := bugWhy(lang, *s)
	if s.stumble != nil {
		why = stumbleText(lang, *s, 0)
	}
	if lang == LangEnglish && !strings.HasPrefix(why, s.Label) {
		why = strings.ToLower(why[:1]) + why[1:]
	}
	return " " + say(lang, "Apart from that, ", "그것 말고도 ") + why
}

// failsWhy is the evidence on a step that keeps failing, but too rarely to call it broken,
// and is not proven to be a plain bug. rest is set when it is about the rest of a step.
func failsWhy(lang string, a Analysis, s Step, rest bool) string {
	bad, calls, sent, sentKo := comma(s.Crowd.Failed), comma(s.Crowd.Calls), "requests", "요청"
	if rest {
		sent, sentKo = "other requests", "나머지 요청"
	}
	lead := say(lang,
		fmt.Sprintf("%s of %s %s failed, mostly with %s.", bad, calls, sent, topStatus(lang, s.Crowd)),
		fmt.Sprintf("%s %s건 중 %s건이 실패했어요(주로 %s).", sentKo, calls, bad, topStatus(lang, s.Crowd)))
	switch {
	case s.Crowd.Calls == 0:
		lead = say(lang, "No visitor of the crowd got this far.", "부하를 보내는 동안에는 여기까지 온 방문자가 없었어요.")
	case s.Crowd.Bad() == 0:
		lead = say(lang,
			fmt.Sprintf("All %s %s went through while the load lasted.", calls, sent),
			fmt.Sprintf("부하를 보내는 동안에는 %s %s건이 모두 괜찮았어요.", sentKo, calls))
	case s.Symptom == SymptomSlow:
		bad = comma(s.Crowd.Bad())
		lead = say(lang,
			fmt.Sprintf("%s of %s %s took over %s.", bad, calls, sent, millis(lang, s.SlowAfterMs)),
			fmt.Sprintf("%s %s건 중 %s건이 %s 넘게 걸렸어요.", sentKo, calls, bad, millis(lang, s.SlowAfterMs)))
	}
	if s.steady && s.evidence.Trend < -1 && s.Cause == CauseUnclear && a.failedWhenQuiet(s) {
		lead += " " + say(lang,
			"The share hardly changed as the load grew, which looks more like a bug than like too much load.",
			"부하가 커져도 그 비율은 거의 그대로였어요. 부하가 넘쳐서라기보다 버그로 보여요.")
	}
	switch s.Cause {
	case CauseUnclear:
		return lead + " " + unclearPhrase(lang, s)
	case CauseLasting:
		return lead + " " + lastingPhrase(lang, s)
	}
	if rateLimited(s.Crowd) {
		return lead + " " + say(lang,
			"The server itself says \"too many requests\", so this is its rate limit speaking.",
			"서버가 직접 \"요청이 너무 많다\"고 답한 거예요. 걸어 둔 호출 제한에 닿은 거예요.")
	}
	fine := s.evidence.alone() - s.evidence.aloneBad()
	return lead + " " + say(lang,
		fmt.Sprintf("With one visitor at a time it worked %s of %s times. So it takes several at once: look for requests that get in each other's way.", comma(fine), comma(s.evidence.alone())),
		fmt.Sprintf("한 명씩 보냈을 때는 %s번 중 %s번 괜찮았어요. 여럿이 한꺼번에 올 때만 생기니, 요청끼리 부딪치는 곳을 찾아보세요.", comma(s.evidence.alone()), comma(fine)))
}

// failedWhenQuiet reports whether the step went wrong about as often while there was hardly
// any load: for lone visitors, and up to a quarter of the peak.
func (a Analysis) failedWhenQuiet(s Step) bool {
	bad, calls := s.evidence.aloneBad(), s.evidence.alone()
	for i, l := range s.Levels {
		if i < len(a.Levels) && a.Levels[i].RPS <= a.Peak.RPS/4 {
			bad, calls = bad+l.Failed+l.Slow, calls+l.Calls
		}
	}
	return share(bad, calls) >= s.Crowd.Share()/3
}

func badPhrase(lang string, s Step, part Sample) string {
	how := oneIn(lang, part.Share())
	usual := ""
	if s.Before.Calls > 0 {
		usual = say(lang, " (alone: ", "(혼자일 때는 ") + millis(lang, s.Before.P50) + ")"
	}
	if noticeable := 0.2 * float64(part.Bad()); float64(part.Failed) >= noticeable && float64(part.Slow) >= noticeable {
		return say(lang,
			fmt.Sprintf("%s requests failed (mostly %s) or took over %s%s", howMany(how), topStatus(lang, part), millis(lang, s.SlowAfterMs), usual),
			fmt.Sprintf("%s 실패하거나(주로 %s) %s 넘게 걸렸어요%s", how, topStatus(lang, part), millis(lang, s.SlowAfterMs), usual))
	}
	if s.Symptom == SymptomSlow {
		return say(lang,
			fmt.Sprintf("%s requests took over %s%s", howMany(how), millis(lang, s.SlowAfterMs), usual),
			fmt.Sprintf("%s %s 넘게 걸렸어요%s", how, millis(lang, s.SlowAfterMs), usual))
	}
	return say(lang,
		fmt.Sprintf("%s requests failed, mostly with %s", howMany(how), topStatus(lang, part)),
		fmt.Sprintf("%s 실패했어요(주로 %s)", how, topStatus(lang, part)))
}

// howMany turns "1 in 4 times" style wording into a subject for "requests".
func howMany(oneIn string) string {
	switch oneIn {
	case "every time":
		return "all"
	case "almost every time":
		return "almost all"
	case "about half the time":
		return "half the"
	}
	return strings.TrimSuffix(strings.TrimPrefix(oneIn, "about "), " times")
}

// oneIn says a share the way people do. "1 in 12" is understood by everyone;
// "8.3%" makes half the readers stop.
func oneIn(lang string, p float64) string {
	switch {
	case p >= 0.995:
		return say(lang, "every time", "매번")
	case p >= 0.9:
		return say(lang, "almost every time", "거의 매번")
	case p >= 0.45 && p < 0.55:
		return say(lang, "about half the time", "절반쯤")
	case p >= 0.35:
		n := int(math.Round(p * 10))
		return say(lang, fmt.Sprintf("about %d in 10 times", n), fmt.Sprintf("10번에 %d번꼴로", n))
	case p <= 0:
		return say(lang, "never", "한 번도")
	default:
		n := int(math.Round(1 / p))
		return say(lang, fmt.Sprintf("about 1 in %s times", comma(n)), fmt.Sprintf("%s번에 1번꼴로", comma(n)))
	}
}

// mainWay is how most of the failures of a sample happened. Two hundred that were refused don't
// stand for three hundred that got no proper answer, one way or another. So it is the most
// common way among those of the kind that is more common, as in mainTrouble.
func mainWay(s Sample) way {
	ways := map[way]int{{class: obs.TimeoutClass}: s.Timeouts, {class: obs.IncompleteClass}: s.Incomplete, {class: obs.LoginClass}: s.Login}
	for code, n := range s.Statuses {
		if code >= 400 && code != s.fine {
			ways[way{status: code}] = n
		}
	}
	refused, dropped := 0, s.Failed
	for how, n := range ways {
		if dropped -= n; how.refused() {
			refused += n
		}
	}
	ways[way{}] = dropped
	maps.DeleteFunc(ways, func(how way, _ int) bool { return how.refused() != (2*refused > s.Failed) })
	none := func(how way) int { // those with a status can be looked up in the server log
		if how.status == 0 {
			return 1
		}
		return 0
	}
	return slices.MinFunc(slices.Collect(maps.Keys(ways)), func(a, b way) int {
		return cmp.Or(ways[b]-ways[a], none(a)-none(b), a.status-b.status, strings.Compare(a.class, b.class))
	})
}

// mainFailure is its status, 0 when there is none.
func mainFailure(s Sample) int { return mainWay(s).status }

func topStatus(lang string, s Sample) string {
	switch how := mainWay(s); {
	case how.status > 0:
		return strconv.Itoa(how.status)
	case how.class == obs.TimeoutClass:
		return say(lang, "timeouts", "시간 초과")
	case how.class == obs.IncompleteClass:
		return say(lang, "incomplete answers", "값이 빠진 답")
	case how.class == obs.LoginClass:
		return say(lang, "the login page", "로그인 화면으로 넘어감")
	}
	return say(lang, "dropped connections", "연결 끊김")
}

// upTo says how far a run went without a break.
func upTo(lang string, l Load) string {
	if l.AtOnce == 1 {
		return say(lang, "for a single visitor", "방문자 한 명일 때는")
	}
	if l.AtOnce > 0 {
		return say(lang, "with "+plural(l.AtOnce, "visitor")+" at once", "방문자 "+comma(l.AtOnce)+"명이 한꺼번에 와도")
	}
	return say(lang, "up to "+loadPhrase(lang, l), loadPhrase(lang, l)+"까지")
}

func loadPhrase(lang string, l Load) string {
	base := say(lang, rate(l.RPS)+" requests/s", "초당 "+rate(l.RPS)+"건")
	if l.Multiple > 0 {
		return base + say(lang, ", "+times(lang, l.Multiple)+" your busiest minute", ", 로그에서 가장 붐빈 1분의 "+times(lang, l.Multiple))
	}
	return base
}

// withCode is a status code with the Korean particle for "with", which follows from
// how the last digit is read aloud: 400으로 and 503으로, but 401로 and 404로.
func withCode(code int) string {
	switch code % 10 {
	case 0, 3, 6:
		return strconv.Itoa(code) + "으로"
	}
	return strconv.Itoa(code) + "로"
}

func times(lang string, m float64) string { return rate(m) + say(lang, "×", "배") }

// rate writes a number the way people say it: one decimal at most, none from 10 on.
func rate(v float64) string {
	if v >= 10 {
		return comma(int(math.Round(v)))
	}
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
}

func millis(lang string, ms float64) string {
	if ms >= 1000 {
		return strings.TrimSuffix(strconv.FormatFloat(ms/1000, 'f', 1, 64), ".0") + say(lang, " s", "초")
	}
	if ms > 0 { // nothing is over in 0 ms
		ms = max(ms, 1)
	}
	return strconv.Itoa(int(math.Round(ms))) + " ms"
}

func percent(p float64) string {
	switch {
	case p > 0 && p < 0.0005: // it did happen, and 0% would deny that
		return "<0.1%"
	case p >= 0.995 && p < 1:
		return ">99%"
	case p > 0 && p < 0.1:
		return strings.TrimSuffix(strconv.FormatFloat(p*100, 'f', 1, 64), ".0") + "%"
	}
	return strconv.Itoa(int(math.Round(p*100))) + "%"
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return comma(n) + " " + noun + "s"
}

func comma(n int) string {
	s := strconv.Itoa(n)
	if n < 0 || len(s) <= 3 {
		return s
	}
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String()
}
