package verdict

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// lets makes it a server that lets every login do something at a step only so many times.
func (w *world) lets(step domain.ID, times, status int) {
	w.letsEach(step, 1, times, status)
}

// letsEach is the same for each of so many things. Every visitor has picked one of them.
func (w *world) letsEach(step domain.ID, things, times, status int) {
	w.sent = func(s domain.ID, visitor int64) uint64 { return uint64(thingOf(visitor, things)) }
	done := make(map[string]int)
	w.deal = func(s domain.ID, visitor int64, got int) int {
		what := fmt.Sprint(w.login(visitor), " ", thingOf(w.walk, things))
		if s != step || got != 200 {
			return got
		}
		if done[what]++; done[what] > times {
			return status
		}
		return got
	}
}

func thingOf(visitor int64, things int) int64 {
	return 1 + rand.New(rand.NewSource(visitor)).Int63n(int64(things))
}

// TestEveryLoginOnlyOnce: a server gives everybody one seat, and there are fewer logins than
// visitors. From some point on it refuses whoever comes. That is where the logins begin
// again, and it was called the load at which the server breaks.
func TestEveryLoginOnlyOnce(t *testing.T) {
	t.Parallel()
	const own = "Give each visitor a login of their own. This load takes about 700 test accounts. List them under auth in a scenario file."
	const ownKo = "방문자마다 다른 계정을 주세요. 이 부하라면 시험용 계정이 700개쯤 필요해요. 시나리오 파일의 auth에 적으면 돼요."
	for _, c := range []struct {
		at, status, logins, times int
		same                      bool
		why, whyKo                string
	}{
		{0, 409, 3, 1, true, "The 615 visitors share 3 logins. Each login got through once, and", "방문자 615명이 계정 3개를 나눠 써요. 계정마다 한 번만 통과했고"},
		{0, 409, 40, 1, false, "The 615 visitors share 40 logins. Each login got through once, and", "방문자 615명이 계정 40개를 나눠 써요. 계정마다 한 번만 통과했고"},
		{0, 400, 40, 2, false, "The 615 visitors share 40 logins. Each login got through twice, and", "계정마다 두 번만 통과했고"},
		{0, 403, 300, 1, true, "The 615 visitors share 300 logins. Each login got through once, and", "계정마다 한 번만 통과했고"},
		{2, 410, 100, 1, false, "The 615 visitors share 100 logins. Each login got through once, and", "계정마다 한 번만 통과했고"},
		{0, 409, 1, 1, false, "Every visitor comes with the same login. It got through once, and", "방문자가 모두 같은 계정으로 들어와요. 이 계정은 한 번만 통과했고"},
		{0, 409, 1, 1, true, "", ""}, // or once with this body
		{2, 409, 5000, 1, true, "", ""},
	} {
		w := newWorld(19, healthy)
		w.logins = c.logins
		w.steps[c.at].Writes, w.steps[c.at].Same = true, c.same
		w.lets(w.steps[c.at].ID, c.times, c.status)
		in := w.input(5, 30, 0)
		in.Expected = 691
		a := w.settleOn(in, 60)
		st, en, ko := a.StepByID(w.steps[c.at].ID), a.Text[LangEnglish], a.Text[LangKorean]
		if c.logins == 5000 {
			if a.Outcome != OutcomeHeld {
				t.Errorf("%+v: %s: %s", c, a.Outcome, en.Headline)
			}
			continue
		}
		fix := FixLogins
		if c.why == "" {
			fix = FixRequest
		}
		if a.Outcome != OutcomeBug || a.Step != st.ID || a.Fix != fix || st.State != StateFailing || st.BrokeAt != nil {
			t.Errorf("%+v: %s at %q, fix %q, %s: %s", c, a.Outcome, a.Step, a.Fix, st.State, en.Headline)
			continue
		}
		if !strings.HasPrefix(en.Headline, "Nothing broke up to ") || !strings.Contains(en.Headline, "but the server ") || !strings.Contains(en.Headline, st.Label) ||
			!strings.Contains(ko.Headline, "부하로 무너진 단계는 없어요. 대신 서버가 "+st.Label+" 단계") {
			t.Errorf("%+v: %s %s", c, en.Headline, ko.Headline)
		}
		if c.why == "" {
			if !strings.Contains(en.Why, "comes with the same login and sends the very same body") || !strings.Contains(en.Next[0], "about 700 test accounts. List them under auth in a scenario file. tmula init writes one from your log. If the body has to differ") || !strings.Contains(ko.Next[0], "tmula init으로 만들 수 있어요. 본문이 달라야 한다면") {
				t.Errorf("%+v: %s %s", c, en.Why, en.Next)
			}
			continue
		}
		init, initKo := "", "" // whoever has a list of logins has a file already
		if c.logins == 1 {
			init, initKo = " tmula init writes one from your log.", " 이 파일은 로그에서 tmula init으로 만들 수 있어요."
		}
		if !strings.HasPrefix(en.Why, c.why+" whoever came with it after that was turned down. To the server it is the same person again.") || en.Next[0] != own+init {
			t.Errorf("%+v: %s %s", c, en.Why, en.Next)
		}
		if strings.Contains(en.Why, "Separately") || strings.Contains(ko.Why, "이와 별개로") {
			t.Errorf("%+v: nothing else is wrong: %s %s", c, en.Why, ko.Why)
		}
		if !strings.Contains(ko.Why, c.whyKo+" 그다음부터는 거절됐어요. 서버가 보기에는 같은 사람이 또 온 거예요.") ||
			ko.Next[0] != ownKo+initKo {
			t.Errorf("%+v: %s %s", c, ko.Why, ko.Next)
		}
		if by, now := en.Steps[string(st.ID)], ko.Steps[string(st.ID)]; by != fmt.Sprintf("is refused by now (%d)", c.status) || now != fmt.Sprintf("이제 거절돼요(%d)", c.status) {
			t.Errorf("%+v: next to the step: %q %q", c, by, now)
		}
		if f := Findings("run", &a, obs.Stats{}, nil); len(f) != 1 || f[0].Category != domain.FindingFails || f[0].Where != string(st.ID) {
			t.Errorf("%+v: %+v", c, f)
		}
	}
}

// TestEveryLoginOnceForEach: everybody likes a post only once, but there are many posts. How
// often a login got through says nothing then, and a server that did what it should was said
// to break under a third of the load.
func TestEveryLoginOnceForEach(t *testing.T) {
	t.Parallel()
	const again, againKo = "again.", "또 온 거예요."
	for _, c := range []struct {
		logins, things, status int
		same                   bool
		why, whyKo             string
		orElse, orElseKo       string
	}{
		{40, 30, 409, true, "visitors share 40 logins. The same request got through once with each login", "계정 40개를 나눠 써요. 계정마다 같은 요청은 한 번만 통과했고", again, againKo},
		{40, 10, 400, false, "visitors share 40 logins. The same request got through once with each login", "계정 40개를 나눠 써요. 계정마다 같은 요청은 한 번만 통과했고", again, againKo},
		{3, 100, 409, true, "visitors share 3 logins. The same request got through once with each login", "계정 3개를 나눠 써요. 계정마다 같은 요청은 한 번만 통과했고", again, againKo},
		// Nobody can tell this one from thirty seats.
		{1, 30, 409, true, "Every visitor comes with the same login. The same request got through once with it", "방문자가 모두 같은 계정으로 들어와요. 이 계정으로 보낸 같은 요청은 한 번만 통과했고",
			"again, or there is only one of what they ask for, such as a seat.", "또 왔거나, 좌석처럼 하나뿐인 것이 벌써 나간 거예요."},
	} {
		for seed := int64(0); seed < 20; seed++ {
			w := newWorld(seed, healthy)
			w.logins, w.steps[0].Writes, w.steps[0].Same = c.logins, true, c.same
			w.letsEach("browse", c.things, 1, c.status)
			a := w.settle(5, 30, 60)
			en, ko := a.Text[LangEnglish], a.Text[LangKorean]
			if a.Outcome != OutcomeBug || a.Step != "browse" || a.Fix != FixLogins || a.StepByID("browse").BrokeAt != nil || !strings.HasPrefix(en.Headline, "Nothing broke up to ") ||
				!strings.Contains(en.Why, c.why+", and was turned down after that. To the server it is the same person "+c.orElse) || !strings.HasPrefix(en.Next[0], "Give each visitor a login of their own. ") ||
				!strings.Contains(ko.Why, c.whyKo+" 그다음부터는 거절됐어요. 서버가 보기에는 같은 사람이 "+c.orElseKo) {
				t.Errorf("%+v, seed %d: %s, fix %q: %s %s\n%s", c, seed, a.Outcome, a.Fix, en.Headline, en.Why, ko.Why)
				break
			}
		}
	}
}

// TestWhatOnePersonCanDo: everybody has twenty points, and what they do costs one to five.
// Nothing proves that the logins are used up then, but it may well be.
func TestWhatOnePersonCanDo(t *testing.T) {
	t.Parallel()
	for logins, want := range map[int][2]string{
		40: {" visitors share 40 logins. So that may also be all that one person can do. Give each visitor a login of their own to rule that out.",
			"명이 계정 40개를 나눠 썼어요. 그래서 한 사람이 할 수 있는 만큼을 다 채운 것일 수도 있어요. 방문자마다 다른 계정을 주면 확인할 수 있어요."},
		1: {" Every visitor comes with the same login, which got through 7 times. So that may also be all that one person can do. Give each visitor a login of their own to rule that out.",
			" 방문자가 모두 같은 계정으로 들어왔고, 그 계정은 7번 통과했어요. 그래서 한 사람이 할 수 있는 만큼을 다 채운 것일 수도 있어요. 방문자마다 다른 계정을 주면 확인할 수 있어요."},
	} {
		for _, writes := range []bool{true, false} {
			w := newWorld(1, healthy)
			w.logins, w.steps[2].Writes = logins, writes
			points := make(map[int]int64)
			w.deal = func(s domain.ID, visitor int64, got int) int {
				who, costs := w.login(visitor), 1+w.walk%5
				if s != "cart" || got != 200 {
					return got
				}
				if points[who]+costs > 20 {
					return 409
				}
				points[who] += costs
				return got
			}
			a := w.settle(5, 30, 100)
			en, ko := a.Text[LangEnglish].Why, a.Text[LangKorean].Why
			if a.Step != "cart" || a.StepByID("cart").Cause != CauseLasting || strings.HasSuffix(en, want[0]) != (writes || logins == 1) || strings.HasSuffix(ko, want[1]) != (writes || logins == 1) {
				t.Errorf("%d logins, changes something: %v: %s: %s\n%s", logins, writes, a.Outcome, en, ko)
			}
		}
	}

	// A login that has run out is another thing, and so is a server that gives no answer.
	for _, status := range []int{401, 503} {
		w := newWorld(1, nil)
		w.logins, w.steps[2].Writes = 40, true
		over := false
		w.answer = func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, _ := healthy(rng, s, v, after)
			if over = over || v > 20; over && s == "cart" {
				return ms, status
			}
			return ms, 200
		}
		a := w.settle(5, 30, 100)
		if why := a.Text[LangEnglish].Why; a.StepByID("cart").Cause != CauseLasting || strings.Contains(why, "one person can do") {
			t.Errorf("%d: %s: %s", status, a.Outcome, why)
		}
	}

	// Nor is there anything to guess when it is certain what the logins are to blame for, and
	// from some load on a firewall is in the way as well.
	w := newWorld(1, nil)
	w.logins, w.steps[2].Writes = 100, true
	shut := false
	w.answer = func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, _ := healthy(rng, s, v, after)
		if shut = shut || v > 20; shut && s == "cart" && rng.Float64() < 0.6 {
			return ms, 403
		}
		return ms, 200
	}
	w.lets("cart", 1, 409)
	a := w.settle(5, 30, 200)
	st, why := a.StepByID("cart"), a.Text[LangEnglish].Why
	if st.State != StateBroken || st.Cause != CauseLasting || st.apart == nil || !strings.Contains(why, "Each login got through once") || strings.Contains(why, "one person can do") {
		t.Errorf("%s, the cart is %s, %s: %s", a.Outcome, st.State, st.Cause, why)
	}
}

// TestUsedUpLoginsHideNothing: the logins are used up, and something else is wrong as well.
// It was all put down to the logins, and a server that could not take the load was said to
// be fine.
func TestUsedUpLoginsHideNothing(t *testing.T) {
	const runs = 20
	busy := func(share float64) func(*world) {
		return func(w *world) {
			w.lets("cart", 1, 409)
			w.answer = func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
				ms, status := healthy(rng, s, v, after)
				if s == "cart" && v > 15 && rng.Float64() < share {
					status = 503
				}
				return ms, status
			}
		}
	}
	for name, c := range map[string]struct {
		logins  int
		server  func(*world)
		outcome Outcome
		step    domain.ID
		cause   Cause
		says    string // about the step in the headline
		besides bool   // whether it tells of the logins, too
	}{
		"1 in 5 fail when it is busy": {40, busy(0.2), OutcomeBroke, "cart", CauseLoad, "mostly with 503", true},
		"half fail when it is busy":   {40, busy(0.5), OutcomeBroke, "cart", CauseLoad, "mostly with 503", true},
		"nearly all fail when busy":   {40, busy(0.9), OutcomeBroke, "cart", CauseLoad, "mostly with 503", true},
		"1 in 5 fail, busy or not":    {40, func(w *world) { busy(0.2)(w); w.answer = always("cart", 0.2) }, OutcomeBug, "cart", CauseBug, "", true},
		"a firewall shuts everybody out": {40, func(w *world) {
			w.lets("cart", 1, 409)
			shut := false
			w.answer = func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
				ms, status := healthy(rng, s, v, after)
				if shut = shut || v > 22; shut {
					status = 403
				}
				return ms, status
			}
		}, OutcomeBroke, "browse", CauseLasting, "mostly with 403", true},
		"1 in 5 are refused for something else": {40, func(w *world) {
			w.lets("cart", 1, 409)
			w.refusing, w.steps[2].Writes = 400, true
			w.broken = func(s domain.ID, visitor int64) bool { return s == "cart" && visitor%5 == 0 }
		}, OutcomeBug, "cart", CauseBug, "The server doesn't accept what these visits send.", true},
		"one product is broken": {40, func(w *world) {
			w.lets("cart", 1, 409)
			w.url = func(_ domain.ID, visitor int64) string { return fmt.Sprintf("/things/%d", visitor%30) }
			w.broken = func(s domain.ID, visitor int64) bool { return s == "cart" && visitor%30 == 7 }
		}, OutcomeBug, "cart", CauseBug, "It fails only for /things/7, alone or in a crowd.", true},
		// Of five lone visitors only one got an answer that isn't a refusal.
		"one login, and slow when busy": {1, func(w *world) {
			w.lets("cart", 1, 409)
			w.answer = func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
				ms, status := healthy(rng, s, v, after)
				if s == "cart" && v > 15 {
					ms += 900
				}
				return ms, status
			}
		}, OutcomeBroke, "cart", CauseLoad, "took", true},
		// From some moment on, everybody is refused, however often they were there before.
		"a lock is never released": {40, func(w *world) {
			stuck := false
			w.answer = func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
				ms, status := healthy(rng, s, v, after)
				if stuck = stuck || v > 14; stuck && s == "cart" {
					status = 409
				}
				return ms, status
			}
		}, OutcomeBroke, "cart", CauseLasting, "mostly with 409", false},
		"the seats run out": {300, func(w *world) {
			w.lets("cart", 1, 409)
			once, seats := w.deal, 70
			w.deal = func(s domain.ID, visitor int64, got int) int {
				if got = once(s, visitor, got); s == "cart" && got == 200 {
					if seats--; seats < 0 {
						return 409
					}
				}
				return got
			}
		}, OutcomeBroke, "cart", CauseLasting, "or the run used something up, like stock", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			wrong, why := 0, ""
			for seed := int64(0); seed < runs; seed++ {
				w := newWorld(seed, healthy)
				w.logins = c.logins
				w.steps[2].Writes = true
				c.server(w)
				a := w.settle(5, 30, 100)
				st, en, ko := a.StepByID(c.step), a.Text[LangEnglish], a.Text[LangKorean]
				// How often they were turned down has nothing to do with what else went wrong.
				var done, refused int
				byStep, _, _ := Input{Requests: w.reqs}.judgeable(nil)
				for _, r := range byStep["cart"] {
					if r.Phase != Replay && (r.Status == 200 || r.Status == 409) {
						done, refused = done+1, refused+r.Status/409
					}
				}
				often := share(refused, done)
				who, whoKo := "share 40 logins. Each login got through once", "계정마다 한 번만 통과했고"
				if c.logins == 1 {
					who, whoKo = "Every visitor comes with the same login. It got through once", "이 계정은 한 번만 통과했고"
				}
				logins := strings.Contains(en.Why, " Separately, the server refuses POST /cart "+oneIn(LangEnglish, often)) && strings.Contains(en.Why, who) &&
					strings.Contains(ko.Why, " 이와 별개로 서버가 POST /cart 단계를 "+oneIn(LangKorean, often)) && strings.Contains(ko.Why, whoKo) &&
					slicesHas(en.Next, "POST /cart: Give each visitor a login of their own.")
				fix := Fix("")
				if strings.Contains(c.says, "doesn't accept") {
					fix = FixRequest
				}
				if a.Outcome != c.outcome || a.Step != c.step || st.Cause != c.cause || a.Fix != fix || !strings.Contains(en.Why, c.says) || logins != c.besides {
					wrong++
					why = fmt.Sprintf("seed %d: %s at %q, %s, fix %q: %s %s %s", seed, a.Outcome, a.Step, st.Cause, a.Fix, en.Headline, en.Why, en.Next)
				}
			}
			if wrong > runs/20 {
				t.Errorf("%d of %d were wrong: %s", wrong, runs, why)
			}
		})
	}
}

// TestEveryTurnOfALoginCounts: what comes behind an error says nothing about its step, but the
// server has met it all the same. With an earlier step that fails now and then, or under the
// load, it looked as if some logins were turned down who had never got through.
func TestEveryTurnOfALoginCounts(t *testing.T) {
	for name, c := range map[string]struct {
		logins int
		from   float64 // the load from which on the step before fails
		share  float64 // and how often
		empty  bool    // whoever met that error is turned down behind it as well, for the same status
	}{
		"now and then":                 {40, 0, 0.08, false},
		"now and then, and then empty": {40, 0, 0.08, true},
		"under load":                   {40, 12, 0.6, false},
		"under load, and then empty":   {40, 12, 0.6, true},
		"many logins":                  {200, 12, 0.6, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for seed := int64(0); seed < 10; seed++ {
				w := newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
					ms, status := healthy(rng, s, v, after)
					if s == "browse" && v > c.from && rng.Float64() < c.share {
						status = 503
					}
					return ms, status
				})
				w.logins = c.logins
				w.lets("cart", 1, 409)
				if c.empty {
					once, failed := w.deal, false
					w.deal = func(s domain.ID, visitor int64, status int) int {
						if s == "browse" {
							failed = status != 200
						}
						if s == "cart" && failed {
							return 409 // and this login has not had its turn
						}
						return once(s, visitor, status)
					}
				}
				a := w.settle(5, 20, 60)
				why := a.Text[LangEnglish].Why
				if broke := a.Outcome == OutcomeBroke; broke && a.Step != "browse" || !broke && c.from > 0 ||
					!strings.Contains(why, fmt.Sprintf("visitors share %d logins. Each login got through once", c.logins)) {
					t.Errorf("seed %d: got %q at %q: %s", seed, a.Outcome, a.Step, why)
				}
			}
		})
	}
}

func always(step domain.ID, share float64) func(*rand.Rand, domain.ID, float64, bool) (float64, int) {
	return func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == step && rng.Float64() < share {
			status = 500
		}
		return ms, status
	}
}

func slicesHas(texts []string, beginning string) bool {
	for _, text := range texts {
		if strings.HasPrefix(text, beginning) {
			return true
		}
	}
	return false
}

// TestBehindUsedUpLogins: with forty logins that may book once, everybody after the first
// forty is turned away, and what they do then is left out. The checkout gives way while it is
// busy, but whoever counts was there before that. It was called fine all the way.
func TestBehindUsedUpLogins(t *testing.T) {
	for seed := int64(0); seed < 20; seed++ {
		w := newWorld(seed, func(rng *rand.Rand, s domain.ID, load float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, load, after)
			if s == "checkout" && load > 40 && rng.Float64() < 0.8 {
				status = 503
			}
			return ms, status
		})
		w.logins, w.steps[2].Writes = 40, true
		w.lets("cart", 1, 409)
		a := w.settle(5, 30, 100)
		st, why := a.StepByID("checkout"), a.Text[LangEnglish].Why
		if a.Step != "cart" || st.State != StateThin || !strings.Contains(why, "Too few visitors came to POST /checkout to say anything about it.") {
			t.Fatalf("seed %d: at %q, and the checkout is %s: %s", seed, a.Step, st.State, why)
		}
	}

	// Where enough came while it was busy, that is known, however many were left out.
	w := newWorld(1, always("cart", 0.6))
	a := w.settle(5, 30, 100)
	if st := a.StepByID("checkout"); st.State != StateOK || st.Skipped <= st.Crowd.Calls {
		t.Errorf("%d came in order, and it is %s: %+v", st.Crowd.Calls, st.State, st)
	}
	// And where nobody was left out, a few will do as ever.
	few := 0
	for seed := int64(0); seed < 40; seed++ {
		a := newWorld(seed, healthy).settle(5, 6, 0)
		if st := a.StepByID("checkout"); st.Crowd.Calls >= thinCalls && st.Crowd.Calls < thinCalls+5 {
			if few++; st.State != StateOK {
				t.Errorf("seed %d: %d came, and all is well, but it is %s", seed, st.Crowd.Calls, st.State)
			}
		}
	}
	if few == 0 {
		t.Error("there was no run like that")
	}
}

// TestNothingIsSlowWithoutAClock: when this computer stood still for too long, nothing that it
// timed counts, and with the answers for used-up logins taken as good ones neither.
func TestNothingIsSlowWithoutAClock(t *testing.T) {
	w := newWorld(1, healthy)
	in := w.input(10, 30, 0)
	work := &stepWork{before: in.Requests[:10]}
	for _, untimed := range []bool{false, true} {
		if limit := work.within(allowance{times: 1, status: 409}, newLoadCurve(in), DefaultRules(), untimed).limit; (limit == 0) != untimed {
			t.Errorf("untimed %v, but slow is what takes %.0f ms", untimed, limit)
		}
	}
}

// TestAPageIsNotUsedUp: 40 logins for everybody, and the server turns away one request in five
// at random. Whoever only looks at something is in nobody's way, so that is a bug. Where
// something is changed it may be about what an earlier visitor did.
func TestAPageIsNotUsedUp(t *testing.T) {
	for writes, want := range map[bool]Fix{false: "", true: FixRequest} {
		w := newWorld(1, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, s, v, after)
			if s == "product" && rng.Float64() < 0.2 {
				status = 403
			}
			return ms, status
		})
		w.logins, w.steps[1].Writes = 40, writes
		a := w.settle(5, 30, 400)
		if a.Step != "product" || a.StepByID("product").Cause != CauseBug || a.Fix != want {
			t.Errorf("changes something: %v, at %q, fix %q, want %q: %s", writes, a.Step, a.Fix, want, a.Text[LangEnglish].Why)
		}
	}
}

// TestAllowance: that the logins are used up shows in how often each of them got through.
func TestAllowance(t *testing.T) {
	// Every login is a word, and every letter one of its requests: + got through, x was
	// refused with a 409, w with a 403, u with a 401, l was sent to the login page, 5 was
	// answered with a 500, and - was not answered at all.
	status := map[rune]int{'+': 200, 'x': 409, 'w': 403, 'u': 401, 'l': 302, '5': 500, '-': 0}
	for name, c := range map[string]struct {
		logins string
		want   allowance
		sure   bool
	}{
		"once":                       {strings.Repeat("+xx ", 20), allowance{times: 1, status: 409}, true},
		"twice":                      {strings.Repeat("++xx ", 20), allowance{times: 2, status: 409}, true},
		"twice, all but one":         {strings.Repeat("++xx ", 20) + "+++x", allowance{}, false},
		"twice, all but one of many": {strings.Repeat("++xx ", 60) + "+++x", allowance{times: 2, status: 409}, true},
		"some came only once":        {strings.Repeat("+xx ", 20) + strings.Repeat("+ ", 5), allowance{times: 1, status: 409}, true},
		"one login":                  {"+" + strings.Repeat("x", 30), allowance{times: 1, status: 409}, true},
		"nobody was refused":         {strings.Repeat("+++ ", 20), allowance{}, false},
		"nobody got through":         {strings.Repeat("xxx ", 20), allowance{}, false},
		"two got through again":      {strings.Repeat("+xx ", 30) + "+x+ ++x", allowance{}, false},
		"one did":                    {strings.Repeat("+xx ", 30) + "+x+", allowance{times: 1, status: 409}, true},
		"it stopped halfway":         {strings.Repeat("+++x ", 10) + strings.Repeat("++xx ", 10), allowance{}, false},
		"no answer, but it counted":  {strings.Repeat("+xx ", 20) + strings.Repeat("-xx ", 5), allowance{times: 1, status: 409}, true},
		"an error, but it counted":   {strings.Repeat("+xx ", 20) + strings.Repeat("5xx ", 5), allowance{times: 1, status: 409}, true},
		"a break early on":           {strings.Repeat("++xx ", 5) + strings.Repeat("+xxxxx ", 35), allowance{}, false},
		"some were refused at once":  {strings.Repeat("+xx ", 20) + strings.Repeat("xxx ", 5), allowance{}, false},
		"later on, for all":          {strings.Repeat("+xw ", 20), allowance{times: 1, status: 409}, true},
		"others may do nothing":      {strings.Repeat("+xxxxx ", 20) + "+x+ ++x " + strings.Repeat("w ", 19), allowance{}, false},
		"signed out":                 {strings.Repeat("+uu ", 20), allowance{}, false},
		"at the login page":          {strings.Repeat("+ll ", 20), allowance{}, false},
		// There may have been a break at that very moment.
		"twice, by chance":           {strings.Repeat("++xx ", 19), allowance{times: 2, status: 409}, false},
		"many times, by chance":      {strings.Repeat("+++++x ", 10), allowance{times: 5, status: 409}, false},
		"too few to tell":            {"+xx +xx +xx", allowance{times: 1, status: 409}, false},
		"one login, a lasting break": {strings.Repeat("+", 20) + strings.Repeat("x", 30), allowance{times: 20, status: 409}, false},
	} {
		w, at := newWorld(1, healthy), time.Unix(1_800_000_000, 0)
		words := strings.Fields(c.logins)
		for turn := 0; turn < 50; turn++ {
			for i, word := range words {
				if turn < len(word) {
					code, class := status[rune(word[turn])], ""
					if word[turn] == 'l' {
						class = obs.LoginClass
					}
					at = at.Add(time.Second)
					w.reqs = append(w.reqs, Request{Step: "cart", Phase: Crowd, End: at, Status: code, Class: class, Failed: code != 200, Session: fmt.Sprint(len(w.reqs)), Login: i + 1})
				}
			}
		}
		work := &stepWork{crowd: w.reqs}
		if got, sure := work.allowance(len(words), 0.05); got != c.want || sure != c.sure {
			t.Errorf("%s: %+v, sure %v, want %+v", name, got, sure, c.want)
		}
		if got, _ := work.allowance(0, 0.05); got != (allowance{}) {
			t.Errorf("%s: everybody has a login of their own", name)
		}
		for i := range w.reqs {
			w.reqs[i].Login = 0
		}
		if got, _ := work.allowance(len(words), 0.05); got != (allowance{}) {
			t.Errorf("%s: nobody knows who came with which login", name)
		}
	}
}

// TestAllowanceForEach: the same where everybody may do it once for every thing.
func TestAllowanceForEach(t *testing.T) {
	// Every login is a word again, and every letter one of its requests. The same letter is the
	// same thing: a small one got through, and a capital was refused.
	once := allowance{times: 1, status: 409, each: true}
	for name, c := range map[string]struct {
		logins string
		want   allowance
		sure   bool
	}{
		"each thing once":                 {strings.Repeat("abcABC ab abcdA bcC ", 5), once, true},
		"one login":                       {"abcdefABgCDhA", once, true},
		"nothing came twice":              {strings.Repeat("abc bcd aceg ", 10), allowance{}, false},
		"some got through again":          {strings.Repeat("abcABC ab aabcdA bcC ", 5), allowance{}, false},
		"one did":                         {strings.Repeat("abcABC ab abcdA bcC ", 6) + "aa", once, true},
		"from some moment on nobody does": {strings.Repeat("abAB aBC cAD ", 10), allowance{}, false},
		"now twice, now three times":      {strings.Repeat("aabbABaA abcabcA ", 10), allowance{}, false},
		"each thing twice":                {strings.Repeat("abcabcABC abcdabcA ", 10), allowance{times: 2, status: 409, each: true}, true},
		"two of each, and one login":      {"abcdefghijklmnopqrstabcdefghijklmnopqrstABCDEFGHIJKLMNOPQRST", allowance{times: 40, status: 409}, false},
	} {
		var reqs []Request
		words, at := strings.Fields(c.logins), time.Unix(1_800_000_000, 0)
		for turn := range 60 {
			for i, word := range words {
				if turn < len(word) {
					refused, status := unicode.IsUpper(rune(word[turn])), 200
					if refused {
						status = 409
					}
					at = at.Add(time.Second)
					reqs = append(reqs, Request{Step: "cart", Phase: Crowd, End: at, Status: status, Failed: refused, Login: i + 1, Sent: uint64(unicode.ToLower(rune(word[turn])))})
				}
			}
		}
		// Enough good answers of others, so that one moment says little.
		for i := range 20 {
			reqs = append(reqs, Request{Step: "cart", Phase: Crowd, End: at, Status: 200, Login: 1000 + i, Sent: uint64(i + 1)})
		}
		work := &stepWork{crowd: reqs}
		if got, sure := work.allowance(len(words), 0.05); got != c.want || sure != c.sure {
			t.Errorf("%s: %+v, sure %v, want %+v", name, got, sure, c.want)
		}
		for i := range reqs {
			reqs[i].Sent = 0
		}
		if got, sure := work.allowance(len(words), 0.05); sure || got.each {
			t.Errorf("%s: %+v, although nobody knows what they sent", name, got)
		}
	}
}

// TestAFewLoginsWithSeveralTurns: three logins got through twice each, and that was it. It may
// be all that one person can do, or the server broke just then. Nobody can tell the two apart.
func TestAFewLoginsWithSeveralTurns(t *testing.T) {
	for _, c := range []struct {
		logins int
		en, ko string
	}{
		{3, " The 587 visitors share 3 logins, and each login got through 5 times. So that may also be all that one person can do. Give each visitor a login of their own to rule that out.",
			" 방문자 587명이 계정 3개를 나눠 썼는데, 계정마다 똑같이 5번 통과했어요. 그래서 한 사람이 할 수 있는 만큼을 다 채운 것일 수도 있어요. 방문자마다 다른 계정을 주면 확인할 수 있어요."},
		{1, " Every visitor comes with the same login, which got through 5 times. So that may also be all that one person can do. Give each visitor a login of their own to rule that out.",
			" 방문자가 모두 같은 계정으로 들어왔고, 그 계정은 5번 통과했어요. 그래서 한 사람이 할 수 있는 만큼을 다 채운 것일 수도 있어요. 방문자마다 다른 계정을 주면 확인할 수 있어요."},
	} {
		w := newWorld(1, healthy)
		w.logins = c.logins
		w.lets("cart", 5, 409)
		a := w.settle(5, 30, 100)
		if en, ko := a.Text[LangEnglish].Why, a.Text[LangKorean].Why; a.Outcome != OutcomeBroke || a.StepByID("cart").Cause != CauseLasting || !strings.HasSuffix(en, c.en) || !strings.HasSuffix(ko, c.ko) {
			t.Errorf("%d logins: %s: %s\n%s", c.logins, a.Outcome, en, ko)
		}
	}
}

// TestNothingToAskAboutUsedUpLogins: no lone visitor has to come for them after the crowd. If
// there is more to find out about the step, whoever is turned down for that has shown that it
// is in order.
func TestNothingToAskAboutUsedUpLogins(t *testing.T) {
	w := newWorld(1, healthy)
	w.logins = 40
	w.lets("cart", 1, 409)
	if q := Questions(w.input(5, 30, 0)); len(q) > 0 {
		t.Errorf("there is a question about %s", q[0].Step)
	}
	w = newWorld(1, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		if s == "cart" && v > 15 && rng.Float64() < 0.5 {
			status = 503
		}
		return ms, status
	})
	w.logins = 40
	w.lets("cart", 1, 409)
	questions := Questions(w.input(5, 30, 0))
	if len(questions) != 1 {
		t.Fatalf("%d questions, want one about the 503", len(questions))
	}
	refused, broken := Request{Step: "cart", Status: 409, Failed: true}, Request{Step: "cart", Status: 503, Failed: true}
	if q := questions[0]; q.Bad(refused) || !q.Bad(broken) || !q.Add([]Request{refused}) || q.known().AfterBad > 0 {
		t.Errorf("a login that is used up is no 503: %+v", q.known())
	}
}

func TestRoundUp(t *testing.T) {
	for n, want := range map[int]int{1: 1, 99: 99, 100: 100, 101: 110, 754: 760, 999: 1000, 1201: 1300, 48_100: 49_000} {
		if got := roundUp(n); got != want {
			t.Errorf("%d: %d, want %d", n, got, want)
		}
	}
}
