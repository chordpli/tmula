package verdict

import (
	"fmt"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// TestWhatTheServerRefusesIsNoBug: visitors of a test come without what the real ones had,
// a login, a body of their own, an address that exists. A shop that was fine was said to
// have a bug, and its developer went looking for it.
func TestWhatTheServerRefusesIsNoBug(t *testing.T) {
	address := func(n int64) func(domain.ID, int64) string {
		return func(s domain.ID, visitor int64) string { return fmt.Sprintf("/%s/%d", s, visitor%n) }
	}
	every := func(n int64) func(int64) bool { return func(v int64) bool { return v%n == 0 } }
	butOne := func(v int64) bool { return v != 1 }
	const noLogin, page = 401, 200
	for name, c := range map[string]struct {
		status int
		class  string
		hit    func(visitor int64) bool
		url    func(domain.ID, int64) string
		step   StepInfo
		signed bool

		fix                 Fix
		headline, why, next string
		headlineKo, whyKo   string
	}{
		"some skip the login": {status: noLogin, hit: every(40), fix: FixLogin,
			headline: "but the server refuses GET /product about 1 in ", why: "some come without a login", next: "Copy as cURL",
			headlineKo: "대신 서버가 GET /product 단계를 ", whyKo: "로그인하지 않은 방문도 여기로 와요"},
		"some end at the login page": {status: page, class: obs.LoginClass, hit: every(40), fix: FixLogin,
			headline: "but the server sends GET /product to its login page about 1 in ", why: "some come without a login", next: "Copy as cURL",
			headlineKo: "로그인 화면으로 보내요.", whyKo: "로그인하지 않은 방문도 여기로 와요"},
		"some logins are not accepted": {status: noLogin, hit: every(20), signed: true, fix: FixLogin,
			headline: "(401).", why: "The login that some visitors come with is not accepted here", next: "Check the token",
			headlineKo: "거절해요(401).", whyKo: "일부 방문자가 가져온 로그인 정보를"},
		"some accounts can't sign in": {status: noLogin, hit: every(20), step: StepInfo{SignIn: true}, signed: true, fix: FixLogin,
			headline: "(401).", why: "doesn't accept some of the logins", next: "the test accounts",
			headlineKo: "거절해요(401).", whyKo: "일부 계정의 로그인 정보를"},
		"what belongs to others": {status: 403, hit: func(v int64) bool { return v%20 != 7 }, url: address(20), signed: true, fix: FixRequest,
			headline: "almost every time (403).", why: "they may belong to other people (such as /product/", next: "an address of the account you test with",
			headlineKo: "거의 매번 거절해요(403).", whyKo: "로그에 있던 다른 사람의 주소(예: /product/"},
		"all send the same": {status: 409, hit: butOne, step: StepInfo{Writes: true, Same: true}, fix: FixRequest,
			headline: "(409).", why: "Every visitor sends the very same body", next: "user-{{.visitor}}@example.com",
			headlineKo: "거절해요(409).", whyKo: "모든 방문자가 똑같은 본문을 보내서"},
		"nobody has a body": {status: 400, hit: every(3), step: StepInfo{Writes: true, Empty: true}, fix: FixRequest,
			headline: "(400).", why: "access logs don't record bodies", next: "sample body",
			headlineKo: "거절해요(400).", whyKo: "액세스 로그에는 본문이 남지 않아서"},
		"nobody has a password": {status: noLogin, hit: every(1), step: StepInfo{Writes: true, Login: true, Empty: true}, fix: FixRequest,
			headline: "(401).", why: "This login is sent empty", next: "Sign in with a test account",
			headlineKo: "거절해요(401).", whyKo: "로그인 요청을 빈 채로 보낸 거예요"},
		"some of the passwords are wrong": {status: noLogin, hit: every(20), step: StepInfo{Writes: true, Login: true}, fix: FixRequest,
			headline: "(401).", why: "doesn't accept some of the logins", next: "the test accounts",
			headlineKo: "거절해요(401).", whyKo: "일부 계정의 로그인 정보를"},
		"some send what it doesn't like": {status: 422, hit: every(3), step: StepInfo{Writes: true}, fix: FixRequest,
			headline: "(422).", why: "doesn't accept what these visits send", next: "what the server says about it",
			headlineKo: "거절해요(422).", whyKo: "보내는 내용을 서버가 받아 주지 않아요"},
		"some of it is not there": {status: 404, hit: every(20), url: address(20), fix: FixRequest,
			headline: "but the server doesn't have everything that GET /product asks for (404).", why: "the data there is different", next: "Use IDs that exist on this server",
			headlineKo: "이 서버에 없는 것이 있어요(404).", whyKo: "데이터가 달라서"},
		"the path is wrong for some": {status: 404, hit: every(3), fix: FixRequest,
			headline: "but the server answers GET /product with 404 about 1 in 3 times.", why: "Every visit asks for the same address", next: "special about these visits",
			headlineKo: "404로 답해요.", whyKo: "누가 오는지에 달렸을 수 있어요"},
		"an error of the server": {status: 500, hit: every(20), fix: "",
			headline: "but GET /product has a bug.", why: "", next: "Fix this one first",
			headlineKo: "GET /product 단계에 버그가 있어요.", whyKo: ""},
	} {
		w := newWorld(5, healthy)
		w.refusing, w.class, w.url = c.status, c.class, c.url
		w.broken = func(s domain.ID, visitor int64) bool { return s == "product" && c.hit(visitor) }
		c.step.ID, c.step.Label = "product", "GET /product"
		w.steps[1] = c.step
		w.settle(5, 30, 60)
		in := Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, CrowdSent: true, CrowdSeconds: 40, SignedIn: c.signed}
		a := Analyze(in)
		en, ko := a.Text[LangEnglish], a.Text[LangKorean]
		if a.Outcome != OutcomeBug || a.Step != "product" || a.Fix != c.fix || a.StepByID("product").Fix != c.fix {
			t.Errorf("%s: %s at %q, fix %q: %s", name, a.Outcome, a.Step, a.Fix, en.Headline)
			continue
		}
		if !strings.Contains(en.Headline, c.headline) || !strings.Contains(en.Why, c.why) || !strings.Contains(en.Next[0], c.next) {
			t.Errorf("%s: %s %s %s", name, en.Headline, en.Why, en.Next)
		}
		if !strings.Contains(ko.Headline, c.headlineKo) || !strings.Contains(ko.Why, c.whyKo) {
			t.Errorf("%s: %s %s %s", name, ko.Headline, ko.Why, ko.Next)
		}
		if c.fix == "" {
			continue
		}
		said := strings.Join(slices.Concat(en.Next, ko.Next, []string{en.Headline, en.Why, ko.Headline, ko.Why, en.Steps["product"], ko.Steps["product"]}), " ")
		if strings.Contains(said, "bug") || strings.Contains(said, "버그") {
			t.Errorf("%s: that may be the test's own fault, but it says %s", name, said)
		}
	}
}

// TestARefusalNextToABreak: the answer is about the load, and what the server refuses must
// neither be called a bug there nor go under.
func TestARefusalNextToABreak(t *testing.T) {
	w := newWorld(5, overloaded(0.4))
	w.refusing = 401
	w.broken = func(s domain.ID, visitor int64) bool { return s == "product" && visitor%20 == 0 }
	a := w.settle(5, 30, 90)
	en, ko := a.Text[LangEnglish], a.Text[LangKorean]
	if a.Outcome != OutcomeBroke || a.Step != "checkout" || a.Fix != "" || a.StepByID("product").Fix != FixLogin {
		t.Fatalf("%s at %q, fix %q: %s", a.Outcome, a.Step, a.Fix, en.Headline)
	}
	if !strings.Contains(en.Why, "Separately, the server refuses GET /product about 1 in ") || !strings.Contains(ko.Why, "이와 별개로 서버가 GET /product 단계를 ") {
		t.Errorf("%s %s", en.Why, ko.Why)
	}
	for lang, text := range a.Text {
		if n := len(text.Next); n != 3 || !strings.HasPrefix(text.Next[n-1], "GET /product: ") || strings.Contains(text.Why, "버그가 있어요") {
			t.Errorf("%s: %s %q", lang, text.Why, text.Next)
		}
	}
	// A real bug is the better answer, however rare it is.
	w = newWorld(5, healthy)
	w.refusing = 401
	w.broken = func(s domain.ID, visitor int64) bool { return s == "product" && visitor%3 == 0 }
	w.answer = func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "browse" && rng.Float64() < 0.15 {
			status = 500
		}
		return ms, status
	}
	if a := w.settle(5, 30, 90); a.Step != "browse" || a.Fix != "" || !strings.Contains(a.Text[LangEnglish].Why, "Separately, the server refuses GET /product") {
		t.Errorf("%s: %s", a.Text[LangEnglish].Headline, a.Text[LangEnglish].Why)
	}
}

// TestOneLoginForAll: whoever pastes a login shares it among all visitors, and a person can
// have one reservation only. That the body has to differ was no help at all: it had a
// restaurant, a day and a time.
func TestOneLoginForAll(t *testing.T) {
	for _, same := range []bool{true, false} {
		w := newWorld(5, healthy)
		w.refusing = 409
		w.broken = func(s domain.ID, visitor int64) bool { return s == "product" && visitor != 1 }
		w.steps[1] = StepInfo{ID: "product", Label: "POST /reservations", Writes: true, Same: same}
		in := w.input(5, 30, 20)
		in.SignedIn, in.Logins = true, 1
		a := Analyze(in)
		for lang, want := range map[string][]string{
			LangEnglish: {"Every visitor comes with the same login", "If one person can do this only once, give each visitor a login of their own."},
			LangKorean:  {"방문자가 모두 같은 계정으로 들어와", "한 사람이 한 번만 할 수 있는 일이라면 방문자마다 다른 계정을 주세요."},
		} {
			text := a.Text[lang]
			why := strings.ReplaceAll(text.Why, "모든 방문자가 같은", "방문자가 모두 같은")
			if a.Fix != FixRequest || !strings.Contains(why, want[0]) || !strings.Contains(text.Next[0], want[1]) || strings.Contains(text.Next[0], "{{.visitor}}") != same {
				t.Errorf("same body %v, fix %q: %s %s", same, a.Fix, text.Why, text.Next)
			}
		}
	}
}

// TestTheCrowdNeverCameHere: somebody stopped the run early, or hardly anybody gets to the
// step. What it told a lone visitor is all there is to go by then, and a 409 is no bug.
func TestTheCrowdNeverCameHere(t *testing.T) {
	for _, came := range []int{0, 2} {
		for status, fix := range map[int]Fix{409: FixRequest, 401: FixLogin, 500: ""} {
			w := newWorld(5, healthy)
			w.refusing = status
			w.broken = func(s domain.ID, visitor int64) bool { return s == "product" && visitor > 1 && visitor <= 5 }
			w.steps[1] = StepInfo{ID: "product", Label: "POST /product", Writes: true, Same: true}
			in := w.input(5, 30, 0)
			n := 0
			in.Requests = slices.DeleteFunc(in.Requests, func(r Request) bool {
				if r.Phase != Crowd || r.Step == "browse" {
					return false
				}
				n++
				return r.Step != "product" || n > came
			})
			in.CutShort = true
			a := Analyze(in)
			en, ko := a.Text[LangEnglish], a.Text[LangKorean]
			if a.Outcome != OutcomeBug || a.Step != "product" || a.Fix != fix {
				t.Errorf("%d, %d came: %s at %q, fix %q: %s", status, came, a.Outcome, a.Step, a.Fix, en.Headline)
			}
			if strings.Contains(en.Why, "(0%)") || strings.Contains(ko.Why, "0%") || !strings.Contains(en.Why, "It failed for a single visitor (4 of 5). The crowd sent ") {
				t.Errorf("%d, %d came: %s %s", status, came, en.Why, ko.Why)
			}
		}
	}
}

// TestRefusedNowAndThen: one bad server out of twelve turns away what the others take. The
// visitors all did the same and were told that they had come without a login, or asked for
// something that isn't there. Whoever repairs the test after that never finds the bug.
func TestRefusedNowAndThen(t *testing.T) {
	t.Parallel()
	const seeds = 20
	for name, c := range map[string]struct {
		status int
		class  string
	}{
		"401": {status: 401}, "403": {status: 403}, "404": {status: 404}, "409": {status: 409}, "422": {status: 422},
		"the login page": {status: 200, class: obs.LoginClass},
	} {
		for _, often := range []float64{0.083, 0.3, 0.6} {
			bugs, blamed := 0, 0
			for seed := int64(1); seed <= seeds; seed++ {
				w := newWorld(seed, healthy)
				w.refusing, w.class = c.status, c.class
				w.broken = func(s domain.ID, _ int64) bool { return s == "cart" && w.rng.Float64() < often }
				a := w.settle(5, 30, 400)
				en, ko := a.Text[LangEnglish], a.Text[LangKorean]
				if a.Outcome == OutcomeBlocked {
					continue // it was turned away five times in a row, alone
				}
				if a.Outcome != OutcomeBug || a.Step != "cart" {
					t.Fatalf("%s, %v: %s", name, often, en.Headline)
				}
				if a.Fix != "" {
					blamed++
				}
				if a.Fix != "" || !a.StepByID("cart").isBug() {
					continue // it may be too rare to be settled
				}
				bugs++
				if a.StepByID("cart").newcomers {
					continue // one coincidence in twenty is allowed for
				}
				if !strings.Contains(en.Headline, "but POST /cart has a bug.") || !strings.Contains(en.Why, "let through when they came again") || strings.Contains(en.Why, "login.") || !strings.Contains(en.Next[0], "Fix this one first") ||
					!strings.Contains(ko.Headline, "대신 POST /cart 단계에 버그가 있어요.") || !strings.Contains(ko.Why, "보내는 내용 탓이 아니에요") {
					t.Fatalf("%s, %v: %s %s %s\n%s %s", name, often, en.Headline, en.Why, en.Next, ko.Headline, ko.Why)
				}
			}
			if bugs < seeds*7/10 || blamed > seeds/20 {
				t.Errorf("%s in %.0f%% of all requests: a bug %d times of %d, the test's own fault %d times", name, 100*often, bugs, seeds, blamed)
			}
		}
	}
}

// TestNewEachTime: a visit that comes again may order something else than the first time,
// if that comes from an earlier answer. That it gets through then clears nobody: neither
// what it sent at first nor the server. A bug in one server of twelve was put down to the
// requests, only because they had an ID of their own.
func TestNewEachTime(t *testing.T) {
	for _, status := range []int{409, 401} {
		w := newWorld(3, healthy)
		w.refusing = status
		w.steps[2].Writes, w.steps[2].Fresh = true, true
		w.broken = func(s domain.ID, _ int64) bool { return s == "cart" && w.rng.Float64() < 0.3 }
		a := w.settle(5, 30, 400)
		if a.Outcome != OutcomeBug || a.Fix != FixRequest {
			t.Errorf("%d: %s, fix %q", status, a.Outcome, a.Fix)
		}
		for lang, want := range map[string][3]string{
			LangEnglish: {"but the server refuses POST /cart about 1 in 3 times", "were let through when they came again. But they sent something new then, so it may be what they send, or a bug in the server.", "If they don't, look for a bug."},
			LangKorean:  {"대신 서버가 POST /cart 단계를 3번에 1번꼴로 거절해요", "통과했어요. 다만 그때는 새 값을 보냈으니, 보내는 값 탓일 수도 있고 서버의 버그일 수도 있어요.", "없다면 서버의 버그를 찾아보세요."},
		} {
			text := a.Text[lang]
			if !strings.Contains(text.Headline, want[0]) || !strings.HasSuffix(text.Why, want[1]) || !strings.HasSuffix(text.Next[0], want[2]) {
				t.Errorf("%d: %s %s %s", status, text.Headline, text.Why, text.Next)
			}
		}
	}

	// Some visits never get through, whatever they send. That is not for the server to answer.
	w := newWorld(3, healthy)
	w.refusing = 422
	w.steps[2].Writes, w.steps[2].Fresh = true, true
	w.broken = func(s domain.ID, visitor int64) bool { return s == "cart" && visitor%3 == 0 }
	if a := w.settle(5, 30, 400); a.Fix != FixRequest || strings.Contains(a.Text[LangEnglish].Why, "let through") || !strings.Contains(a.Text[LangEnglish].Why, "doesn't accept what these visits send") {
		t.Errorf("fix %q: %s %s", a.Fix, a.Text[LangEnglish].Headline, a.Text[LangEnglish].Why)
	}
}

// TestOneLoginThatIsTurnedDownEveryTime: a coupon can be had once, and whoever pasted the login
// has it already. So does everybody in a list of accounts when the same run starts again. The
// body was blamed for that, if there was one.
func TestOneLoginThatIsTurnedDownEveryTime(t *testing.T) {
	const (
		theirs, theirsKo = "give each visitor a login of their own. List test accounts under auth in a scenario file.", "방문자마다 다른 계정을 주세요. 시험용 계정들을 시나리오 파일의 auth에 적으면 돼요."
		look, lookKo     = "Check this step on the server, or leave the step out.", "서버에서 이 단계를 확인하거나, 단계를 빼고 시작하세요."
		back, backKo     = "or use logins that haven't done this yet.", "아직 이 일을 하지 않은 계정을 쓰세요."
	)
	for logins, want := range map[int][4]string{
		1: {"It answered 409 (Conflict) every time. Every visitor comes with the same login, so it may be what an earlier one did.", theirs + " tmula init writes one from your log.",
			"답했어요. 방문자가 모두 같은 계정으로 들어와서, 앞선 방문이 한 일과 부딪쳤을 수 있어요.", theirsKo + " 이 파일은 로그에서 tmula init으로 만들 수 있어요."},
		4: {"It answered 409 (Conflict) every time. The 5 visitors share 4 logins, so it may be what an earlier one did.", theirs,
			"답했어요. 방문자 5명이 계정 4개를 나눠 써서, 앞선 방문이 한 일과 부딪쳤을 수 있어요.", theirsKo},
		5: {"It answered 409 (Conflict) every time. If one person can do this only once, these logins may have done it in an earlier run.", back,
			"답했어요. 한 사람이 한 번만 할 수 있는 일이라면, 이 계정들은 앞선 실행에서 이미 했을 수 있어요.", backKo}, // one for each
		0: {"It answered 409 (Conflict) every time.", look, "매번 이렇게 답했어요: 409 (Conflict).", lookKo},
	} {
		w := newWorld(1, healthy)
		w.broken, w.refusing = func(s domain.ID, _ int64) bool { return s == "cart" }, 409
		w.steps[2].Writes = true
		for i := range 5 {
			w.visit(Alone, w.t0.Add(time.Duration(i)*time.Second), 0, len(w.steps)-1)
		}
		a := Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, Logins: logins, SignedIn: logins > 0})
		en, ko := a.Text[LangEnglish], a.Text[LangKorean]
		if a.Outcome != OutcomeBlocked || !strings.HasSuffix(en.Why, want[0]) || !strings.HasSuffix(en.Next[0], want[1]) ||
			!strings.HasSuffix(ko.Why, want[2]) || !strings.HasSuffix(ko.Next[0], want[3]) {
			t.Errorf("%d logins: %s\n%s %s\n%s %s", logins, a.Outcome, en.Why, en.Next, ko.Why, ko.Next)
		}
		if w.steps[2].Same = true; logins == 5 {
			if again := Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, Logins: logins, SignedIn: true}); again.Text[LangEnglish].Why != en.Why {
				t.Errorf("the accounts are used up, but the body is blamed: %s", again.Text[LangEnglish].Why)
			}
		}
	}
}

// TestNobodySharesALogin: every visitor has one of their own, and some are refused for good.
// Those who come again bring the login of the first time.
func TestNobodySharesALogin(t *testing.T) {
	for short, share := range map[int]bool{0: false, 1: true} {
		w := newWorld(3, healthy)
		w.refusing = 409
		w.steps[2].Writes = true
		w.broken = func(s domain.ID, visit int64) bool { return s == "cart" && visit%3 == 0 }
		w.settle(5, 30, 400)
		visitors := map[string]bool{}
		for _, r := range w.reqs {
			if r.Phase != Replay {
				visitors[r.Session] = true
			}
		}
		logins := len(visitors) - short
		a := Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, CrowdSent: true, CrowdSeconds: 40, Logins: logins, SignedIn: true})
		en, ko := a.Text[LangEnglish], a.Text[LangKorean]
		if a.Step != "cart" || a.Fix != FixRequest || strings.Contains(en.Why, "login") != share || strings.Contains(ko.Why, "계정") != share {
			t.Errorf("%d logins for %d visitors: %s, fix %q: %s\n%s", logins, len(visitors), a.Outcome, a.Fix, en.Why, ko.Why)
		}
	}
}

// TestShutAfterTheCrowd: the checkout gives way, and some seconds later a firewall shuts
// everybody out, or all logins have run out. Nobody gets anything any more, so the server
// hasn't recovered. It was said to be fine with one visitor at a time, going by those before
// the load. As long as anybody gets a good answer it is up, and so it is when all that is
// left is a refusal for logins that are used up.
func TestShutAfterTheCrowd(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		after  func(w *world, s domain.ID) bool // whether it turns everybody away then
		spent  bool
		want   Cause
	}{
		"a firewall":       {403, func(*world, domain.ID) bool { return true }, false, CauseLasting},
		"no login works":   {401, func(*world, domain.ID) bool { return true }, false, CauseLasting},
		"the shop is open": {403, func(_ *world, s domain.ID) bool { return s != "browse" }, false, CauseLoad},
		"all that is left": {409, func(_ *world, s domain.ID) bool { return false }, true, CauseLoad},
		"both":             {403, func(*world, domain.ID) bool { return true }, true, CauseLasting},
	} {
		for seed := int64(0); seed < 10; seed++ {
			w := newWorld(seed, nil)
			gone := false
			w.answer = func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
				gone = after
				ms, status := healthy(rng, s, v, after)
				if s == "checkout" && v > 15 && rng.Float64() < 0.4 {
					status = 503
				}
				return ms, status
			}
			w.refusing = c.status
			w.broken = func(s domain.ID, _ int64) bool { return gone && c.after(w, s) }
			if c.spent { // the journey begins with what everybody can do once, and needs it
				w.steps = []StepInfo{{ID: "cart", Label: "POST /cart", Writes: true}, {ID: "checkout", Label: "POST /checkout"}}
				w.logins = 400
				w.lets("cart", 1, 409)
			}
			in := w.input(5, 30, 0)
			in.NeverBack = true
			at := in.Requests[len(in.Requests)-1].End
			for i := range 8 {
				at = at.Add(time.Second)
				w.visitBy(int64(i+1), fmt.Sprint("again", i), Replay, at, 0, len(w.steps)-1)
			}
			in.Requests = w.reqs
			if c.spent { // without a cart nobody gets to the checkout
				in.Requests = slices.DeleteFunc(slices.Clone(w.reqs), func(r Request) bool { return r.Phase == Replay && r.Step == "checkout" })
			}
			a := Analyze(in)
			st, why := a.StepByID("checkout"), a.Text[LangEnglish].Why
			if st.State != StateBroken || st.Cause != c.want || a.Step == "checkout" && strings.Contains(why, "the server hasn't recovered") != (c.want == CauseLasting) {
				t.Errorf("%s, seed %d: at %q, the checkout is %s, %s: %s", name, seed, a.Step, st.State, st.Cause, why)
				break
			}
		}
	}
}

// TestAskingBehindARefusal: when everybody is turned away at the cart, those who go on to the
// checkout all the same are who can tell. Without them a run would ask until its time is up.
func TestAskingBehindARefusal(t *testing.T) {
	w := newWorld(1, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "checkout" && v > 15 && rng.Float64() < 0.6 {
			status = 503
		}
		return ms, status
	})
	var q *Question
	for _, any := range Questions(w.input(5, 30, 0)) {
		if any.Step == "checkout" {
			q = any
		}
	}
	at := w.t0.Add(time.Hour)
	come := func(n, cart int) bool {
		session := again(q)
		visitor, _ := strconv.ParseInt(session[1:], 10, 64)
		var visit []Request
		for i, status := range []int{200, 200, cart, 200} {
			visit = append(visit, Request{Step: w.steps[i].ID, Phase: Replay, End: at, LatencyMs: 9, Status: status, Failed: status != 200, Session: session, Visitor: visitor})
		}
		return q.Add(visit)
	}
	for n := range minAfter {
		if q.Settled() {
			t.Errorf("settled after %d", n)
		}
		if !come(n, 409) {
			t.Errorf("number %d says nothing", n)
		}
	}
	if !q.Settled() {
		t.Error("five have been fine there, and it still asks")
	}
	// As soon as anybody comes in order, only those count. That says something as well.
	if !come(9, 200) || q.Settled() {
		t.Errorf("the first one in order: %+v", q.known())
	}
}

// TestBehindARefusal: by the end everybody is turned away at the cart, because the coupon in
// it is used up. The visitors go on to the checkout all the same, and how that does is what
// they find there. It was said not to have recovered, because nobody came through in order.
func TestBehindARefusal(t *testing.T) {
	t.Parallel()
	const runs = 60
	for name, c := range map[string]struct {
		checkout func(rng *rand.Rand, visitors float64, after bool) bool // whether it fails
		status   int                                                     // what it answers then
		empty    bool                                                    // it refuses whoever has nothing in the cart
		want     []Cause
	}{
		"the load breaks it": {func(rng *rand.Rand, v float64, _ bool) bool { return v > 15 && rng.Float64() < 0.6 }, 503, false, []Cause{CauseLoad}},
		"the load breaks it, and it needs a cart": {func(rng *rand.Rand, v float64, _ bool) bool { return v > 15 && rng.Float64() < 0.6 }, 503, true,
			[]Cause{CauseLoad, CauseUnclear}},
		"a firewall shuts them out, and it needs a cart": {func(rng *rand.Rand, v float64, _ bool) bool { return v > 15 && rng.Float64() < 0.6 }, 403, true,
			[]Cause{CauseLoad, CauseUnclear}},
		"a bug":              {func(rng *rand.Rand, _ float64, _ bool) bool { return rng.Float64() < 0.4 }, 503, false, []Cause{CauseBug, CauseUnclear}},
		"it stays broken":    {func(rng *rand.Rand, v float64, after bool) bool { return after || v > 15 && rng.Float64() < 0.6 }, 503, false, []Cause{CauseLasting}},
		"it is slow to heal": {func(rng *rand.Rand, v float64, after bool) bool { return (after || v > 15) && rng.Float64() < 0.6 }, 503, false, []Cause{CauseLasting, CauseUnclear, CauseBug, CauseBoth}},
	} {
		got, wrong, why := make(map[Cause]int), 0, ""
		for seed := int64(0); seed < runs; seed++ {
			w := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
				ms, status := healthy(rng, s, v, after)
				if s == "checkout" && c.checkout(rng, v, after) {
					status = c.status
				}
				return ms, status
			})
			w.steps[2].Writes, w.refusing = true, 409
			coupons, had := 120, make(map[int64]bool)
			w.broken = func(s domain.ID, visitor int64) bool {
				if s == "cart" && coupons > 0 && !had[visitor] {
					coupons--
					had[visitor] = true
					return false
				}
				return s == "cart"
			}
			if c.empty {
				w.knockOn = map[domain.ID]int{"checkout": 400}
			}
			in := w.input(5, 30, 0)
			in.NeverBack = true
			a := w.settleOn(in, 60)
			st := a.StepByID("checkout")
			got[st.Cause]++
			if !slices.Contains(c.want, st.Cause) {
				wrong++
				why = fmt.Sprintf("seed %d, %+v: %s %s", seed, st.After, a.Text[LangEnglish].Headline, a.Text[LangEnglish].Why)
			}
		}
		if wrong > runs/20 || got[c.want[0]] < runs*4/5 {
			t.Errorf("%s: %v, want %v; %s", name, got, c.want, why)
		}
	}

	// As soon as somebody comes through in order, that counts and nothing else does: behind a
	// refusal nearly everybody finds the checkout out of order here.
	weak := func(rng *rand.Rand, s domain.ID, v float64, _ bool) (float64, int) {
		ms, status := healthy(rng, s, v, false)
		if s == "checkout" && v > 15 && rng.Float64() < 0.6 {
			status = 503
		}
		return ms, status
	}
	w := newWorld(1, weak)
	in := w.input(5, 30, 0)
	at := in.Requests[len(in.Requests)-1].End
	for i := range 20 {
		w.deal = func(s domain.ID, _ int64, status int) int {
			switch {
			case i%2 == 0:
			case s == "cart":
				return 409
			case s == "checkout" && i > 1:
				return 503
			}
			return status
		}
		at = at.Add(5 * time.Second)
		w.visitBy(int64(9000+i), fmt.Sprintf("late%d", i), Replay, at, 0, len(w.steps)-1)
	}
	in.Requests = w.reqs
	a := Analyze(in)
	if st := a.StepByID("checkout"); a.Step != "checkout" || st.Cause != CauseLoad || st.After.Calls != 10 {
		t.Errorf("ten came through in order, and it was: %q at %q, %+v", st.Cause, a.Step, st.After)
	}

	// Two were turned away at the cart before the crowd, and found the checkout in order all the
	// same. They are no visitors who came after it.
	w = newWorld(1, weak)
	w.deal = func(s domain.ID, visitor int64, status int) int {
		if s == "cart" && visitor <= 2 {
			return 409
		}
		return status
	}
	a = Analyze(w.input(5, 30, 0))
	if st := a.StepByID("checkout"); st.State != StateBroken || st.Before.Calls != 3 || st.After.Calls != 0 {
		t.Errorf("nobody came after the crowd, and it was %s: %d before and %d after, want 3 and 0", st.State, st.Before.Calls, st.After.Calls)
	}
}

// TestNobodyBooksTwice: everybody has a login of their own and books one table. Another step
// gives way to the load, so some come again afterwards, and the server turns them away for the
// table that they have already. That was reported as a step that fails since the load has gone.
func TestNobodyBooksTwice(t *testing.T) {
	for _, weak := range []domain.ID{"browse", "checkout"} { // on the way there, and behind it
		for seed := int64(0); seed < 20; seed++ {
			w := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
				ms, status := healthy(rng, s, v, after)
				if s == weak && v > 15 && rng.Float64() < 0.6 {
					status = 503
				}
				return ms, status
			})
			w.steps[2].Writes, w.refusing = true, 409
			booked := make(map[int64]bool)
			w.broken = func(s domain.ID, visitor int64) bool {
				again := s == "cart" && booked[visitor]
				booked[visitor] = booked[visitor] || s == "cart"
				return again
			}
			a := w.settle(5, 30, 60)
			if st := a.StepByID("cart"); a.Step != weak || a.StepByID(weak).Cause != CauseLoad || st.State != StateOK || st.After.Calls == 0 || len(Findings("run", &a, obs.Stats{}, nil)) != 1 {
				t.Fatalf("%s, seed %d: broke at %s, and the cart is %s, %s: %+v", weak, seed, a.Step, st.State, st.Cause, st.After)
			}
		}
	}

	// The same goes for a question about a step that turns people away.
	judge := func(*stepWork) Step { return Step{} } // no address is to blame here
	q := &Question{Step: "cart", work: &stepWork{trouble: refused, got: map[int64]bool{7: true}}, judge: judge}
	if again := []Request{{Step: "cart", Visitor: 7, Status: 409, Failed: true}}; q.Add(again) || q.known().AfterCalls > 0 {
		t.Errorf("visitor 7 has a table, and is counted: %+v", q.known())
	}
	if other := []Request{{Step: "cart", Visitor: 8, Status: 409, Failed: true}}; !q.Add(other) || q.known().AfterBad != 1 {
		t.Errorf("visitor 8 has none, and is not counted: %+v", q.known())
	}
	// An error is one for whoever has a table, too.
	down := &Question{Step: "cart", work: &stepWork{trouble: broken, got: map[int64]bool{7: true}}, judge: judge}
	if again := []Request{{Step: "cart", Visitor: 7, Status: 503, Failed: true}}; !down.Add(again) || down.known().AfterBad != 1 {
		t.Errorf("the server is down for visitor 7, and that is not counted: %+v", down.known())
	}
	// Until visitor 7 gets another one. Then the server has turned them away for nothing.
	if another := []Request{{Step: "cart", Visitor: 7, Status: 201}}; !q.Add(another) || q.known().AfterBad != 2 || q.known().AfterCalls != 3 {
		t.Errorf("visitor 7 has two tables, and the first refusal is not counted: %+v", q.known())
	}
}

// TestNobodyBooksTwiceOnABusyComputer: this computer stood still for a good part of the time, and
// some of its visitors never heard whether they got a table. They hadn't, and got one when they
// came again. So everybody seemed to be free to book twice, and those who were turned away for
// that were taken for damage that the load had left.
func TestNobodyBooksTwiceOnABusyComputer(t *testing.T) {
	for _, down := range []bool{false, true} { // afterwards, for everybody
		for seed := int64(0); seed < 20; seed++ {
			w := newWorld(seed, healthy)
			w.steps[2].Writes, w.refusing = true, 409
			booked := make(map[int64]bool)
			w.broken = func(s domain.ID, visitor int64) bool {
				again := s == "cart" && booked[visitor]
				booked[visitor] = booked[visitor] || s == "cart"
				return again
			}
			in := w.input(5, 30, 0)
			unheard, heard := make(map[string]bool), 0
			for i := range in.Requests {
				r := &in.Requests[i]
				if r.Phase == Crowd && r.Step == "cart" && r.Visitor%9 == 0 {
					r.Status, r.Class, r.Failed = 0, obs.TimeoutClass, true
					unheard[r.Session] = true
					delete(booked, r.Visitor)
				} else if r.Phase == Crowd && r.Step == "cart" {
					heard++
				} else if unheard[r.Session] {
					r.Status, r.Failed, r.End = 400, true, r.End.Add(time.Second) // after that: there is nothing to check out
				}
			}
			freeze(&in, time.Second, 700*time.Millisecond)
			if down {
				w.deal = func(s domain.ID, _ int64, status int) int { return map[bool]int{true: 503, false: status}[s == "cart"] }
			}
			a := w.settleOn(in, 60)
			why := a.Text[LangEnglish].Why
			switch cart := a.StepByID("cart"); {
			case down && (cart.Cause != CauseLasting || !strings.Contains(why, fmt.Sprintf("All %d requests went through", heard))):
				t.Fatalf("seed %d: the cart is down for good, and %d got through before: %+v, %s", seed, heard, cart, why)
			case !down && a.Outcome != OutcomeUnsure:
				t.Fatalf("seed %d: nothing is wrong but this computer, and it is %q at %q: %s", seed, a.Outcome, a.Step, why)
			}
		}
	}
}

// TestRefusedAtRandomNextToABreak: the cart turns away a part of the visitors for nothing, and
// the checkout gives way to the load. Many of those who come again have been through the cart.
// If only their refusals were left out, the cart would seem to do better alone.
func TestRefusedAtRandomNextToABreak(t *testing.T) {
	for _, share := range []float64{0.2, 0.5} {
		const runs = 60
		bug := 0
		for seed := int64(0); seed < runs; seed++ {
			w := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
				ms, status := healthy(rng, s, v, after)
				switch {
				case s == "cart" && rng.Float64() < share:
					status = 400
				case s == "checkout" && v > 15 && rng.Float64() < 0.6:
					status = 503
				}
				return ms, status
			})
			w.steps[2].Writes = true
			a := w.settle(5, 30, 400)
			if a.Step == "checkout" && a.StepByID("checkout").Cause == CauseLoad && a.StepByID("cart").Cause == CauseBug {
				bug++
			}
		}
		if bug < runs*9/10 {
			t.Errorf("%.0f %% refused: only %d of %d runs called the cart a bug next to the break", share*100, bug, runs)
		}
	}
}

// TestAnEarlierOneWasInTheWay: a server that takes the same order only once in two seconds
// refuses the next visitor, who sends the very same, and takes it a little later. It was said
// to have a bug that is not about what they send. That a visit gets through later proves
// nothing if an earlier one can have been in its way.
func TestAnEarlierOneWasInTheWay(t *testing.T) {
	const either, bug = "or it is a bug", "a bug"
	notTheirs := [2]string{"so it isn't what they send", "보내는 내용 탓이 아니에요"}
	for name, c := range map[string]struct {
		status int
		class  string
		reads  bool // the step changes nothing
		same   bool
		logins int
		want   string // what the answer says about a bug
		why    [2]string
		next   string
	}{
		"the same conflicts": {status: 409, same: true, want: either,
			why:  [2]string{"were let through when they came again. But every visitor sends the very same body, so an earlier one may have been in the way. Or it is a bug in the server.", "통과했어요. 다만 모든 방문자가 똑같은 본문을 보내니, 앞선 방문이 한 일과 부딪쳤을 수도 있고 서버의 버그일 수도 있어요."},
			next: "Write {{.visitor}} where every visitor needs a value of their own"},
		"the same is refused in other words": {status: 400, same: true, want: either,
			why: [2]string{"But every visitor sends the very same body, so an earlier one", "다만 모든 방문자가 똑같은 본문을 보내니, 앞선 방문이"}, next: "See what the server says"},
		"one login conflicts": {status: 409, logins: 1, want: either,
			why: [2]string{"But every visitor comes with the same login, so an earlier one", "다만 방문자가 모두 같은 계정으로 들어오니, 앞선 방문이"}, next: "give each visitor a login of their own"},
		"one login, and the cart is gone": {status: 404, logins: 1, want: either,
			why: [2]string{"But every visitor comes with the same login, so an earlier one", "다만 방문자가 모두 같은 계정으로 들어오니, 앞선 방문이"}, next: "See what the server says"},
		"a few logins conflict": {status: 409, logins: 7, want: either,
			why: [2]string{"visitors share 7 logins, so an earlier one", "명이 계정 7개를 나눠 쓰니, 앞선 방문이"}, next: "give each visitor a login of their own"},
		"one login that only looks": {status: 404, logins: 1, reads: true, want: bug, why: notTheirs},
		"more logins than visits":   {status: 409, logins: 100_000, want: bug, why: notTheirs},
		"nothing in common":         {status: 409, want: bug, why: notTheirs},
		"the login itself":          {status: 401, same: true, logins: 1, want: bug, why: notTheirs},
		"the login page":            {status: 200, class: obs.LoginClass, same: true, logins: 1, want: bug, why: notTheirs},
		"an error of the server":    {status: 500, same: true, logins: 1, want: bug, why: [2]string{"for a single visitor", "혼자든"}},
	} {
		w := newWorld(3, healthy)
		w.refusing, w.class = c.status, c.class
		w.steps[2].Writes, w.steps[2].Same = !c.reads, c.same
		w.broken = func(s domain.ID, _ int64) bool { return s == "cart" && w.rng.Float64() < 0.3 }
		w.settle(5, 30, 400)
		a := Analyze(Input{Target: "http://shop", Steps: w.steps, Requests: w.reqs, CrowdSent: true, CrowdSeconds: 40, Logins: c.logins, SignedIn: c.logins > 0})
		en, ko := a.Text[LangEnglish], a.Text[LangKorean]
		if a.Outcome != OutcomeBug || a.Step != "cart" || (a.Fix == "") != (c.want == bug) {
			t.Errorf("%s: %s at %q, fix %q: %s", name, a.Outcome, a.Step, a.Fix, en.Headline)
			continue
		}
		if !strings.Contains(en.Why, c.why[0]) || !strings.Contains(ko.Why, c.why[1]) {
			t.Errorf("%s: %s\n%s", name, en.Why, ko.Why)
		}
		said := strings.ToLower(en.Headline + " " + en.Why)
		if strings.Contains(said, bug) != (c.want != "") || strings.Contains(said, either) != (c.want == either) {
			t.Errorf("%s: %s %s", name, en.Headline, en.Why)
		}
		if looks := strings.HasSuffix(en.Next[0], "look for a bug.") && strings.HasSuffix(ko.Next[0], "버그를 찾아보세요."); looks != (c.want == either) || !strings.Contains(en.Next[0], c.next) {
			t.Errorf("%s: %s %s", name, en.Next[0], ko.Next[0])
		}
	}
}

// TestTheOnlyStepCannotBeLeftOut: a run that asks for one page was told to go on without it.
func TestTheOnlyStepCannotBeLeftOut(t *testing.T) {
	only := StepInfo{ID: "a", Label: "POST /a"}
	for name, c := range map[string]struct {
		steps []StepInfo
		some  bool // whether something is left without it
	}{
		"one step":               {[]StepInfo{only}, false},
		"one step after a login": {[]StepInfo{{ID: "in", SignIn: true}, only}, false},
		"two steps":              {[]StepInfo{only, {ID: "b"}}, true},
	} {
		for _, code := range []int{400, 404, 409, 422, 451, 500} {
			for _, empty := range []bool{true, false} {
				s := Step{ID: "a", Label: "POST /a", State: StateBlocked, empty: empty, Before: Sample{Calls: 5, Failed: 5, Statuses: map[int]int{code: 5}}}
				in := Input{Steps: c.steps}
				_, en := in.blockedReason(LangEnglish, s)
				_, ko := in.blockedReason(LangKorean, s)
				if strings.HasSuffix(en, ", or leave the step out.") != c.some || strings.HasSuffix(ko, "거나, 단계를 빼고 시작하세요.") != c.some ||
					strings.HasSuffix(en, ", then run it again.") == c.some || strings.HasSuffix(ko, "고 다시 실행하세요.") == c.some {
					t.Errorf("%s, %d: %s %s", name, code, en, ko)
				}
			}
		}
	}
}

// TestOneThatGotThrough proves nothing: the seat that it wanted may be free again.
func TestOneThatGotThrough(t *testing.T) {
	step := Step{Label: "POST /holds", State: StateFailing, Cause: CauseBug, Worst: Sample{Calls: 200, Failed: 40, Statuses: map[int]int{200: 160, 409: 40}}}
	for bad, want := range map[int]Fix{5: FixRequest, 4: FixRequest, 3: ""} {
		step.again = Again{Visits: 5, Bad: bad}
		if got := (Input{}).refused(step); got != want {
			t.Errorf("%d of 5 were refused again: fix %q, want %q", bad, got, want)
		}
	}
}

// TestWhatMayHaveRunOut: when only a few visits were refused that had been fine at first,
// nobody can tell whether the run has emptied the shelf or these visits are wrong.
func TestWhatMayHaveRunOut(t *testing.T) {
	step := func(before, status int) Step {
		return Step{Label: "POST /checkout", Cause: CauseBug, Again: &Again{Visits: 3, Bad: 3},
			Before: Sample{Calls: 5, Failed: before}, Worst: Sample{Calls: 200, Failed: 3, Statuses: map[int]int{200: 197, status: 3}}}
	}
	for _, c := range []struct {
		step Step
		want bool
	}{{step(0, 409), true}, {step(0, 422), true}, {step(1, 409), false}, {step(0, 401), false}, {step(0, 404), false}} {
		en, _ := Input{}.refusedReason(LangEnglish, c.step)
		ko, _ := Input{}.refusedReason(LangKorean, c.step)
		if strings.Contains(en, "may also have used up what they need") != c.want || strings.Contains(ko, "다 써 버렸을 수도 있어요") != c.want {
			t.Errorf("%v: %s %s", c.want, en, ko)
		}
	}
}
