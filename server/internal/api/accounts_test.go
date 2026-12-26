package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
)

// club is a server that people sign up at. Its accounts have a number, and go by it.
type club struct {
	*httptest.Server
	mu      sync.Mutex
	members map[string]string // the number of everybody who has an account
	joined  int               // how many the run has brought
	walkIns int               // how many gave no name. They are called user0, user1 and so on
	asked   []string          // the addresses somebody wanted to have deleted
	came    []time.Time       // when there was a request

	known int // what somebody hears who has an account, 409 unless it is said here

	greet   func(w http.ResponseWriter, joined int) bool // answers a sign-up in place of the usual
	leaving func(*http.Request)                          // runs before an account is deleted
	refuse  func(*http.Request) bool                     // whether it isn't deleted
}

func newClub(t *testing.T, members ...string) *club {
	c := &club{members: map[string]string{}}
	for _, name := range members {
		c.members[name] = "old-" + name
	}
	who := func(r *http.Request) string {
		var in struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		return in.Name
	}
	tell := func(w http.ResponseWriter, id string) {
		_ = json.NewEncoder(w).Encode(map[string]string{"accessToken": "tok-" + id, "id": id, "invitedBy": "old-boss"})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /signup", func(w http.ResponseWriter, r *http.Request) {
		name := who(r)
		c.mu.Lock()
		defer c.mu.Unlock()
		if name == "" {
			name = fmt.Sprintf("user%d", c.walkIns)
			c.walkIns++
		}
		id, there := c.members[name]
		if !there {
			c.joined++
			id = fmt.Sprintf("new-%d", c.joined)
			c.members[name] = id
			if c.greet != nil && c.greet(w, c.joined) {
				return
			}
			w.WriteHeader(http.StatusCreated)
		} else {
			w.WriteHeader(cmp.Or(c.known, http.StatusConflict))
		}
		tell(w, id)
	})
	mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		tell(w, c.members[who(r)])
	})
	mux.HandleFunc("GET /a", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /accounts", func(w http.ResponseWriter, _ *http.Request) { // whatever it is asked for
		c.mu.Lock()
		defer c.mu.Unlock()
		all := []map[string]string{}
		for name, id := range c.members {
			all = append(all, map[string]string{"id": id, "name": name})
		}
		slices.SortFunc(all, func(a, b map[string]string) int { return cmp.Compare(b["id"], a["id"]) }) // the old ones first
		_ = json.NewEncoder(w).Encode(all)
	})
	mux.HandleFunc("DELETE /", func(w http.ResponseWriter, r *http.Request) {
		if c.leaving != nil {
			c.leaving(r)
		}
		if r.Context().Err() != nil {
			return // nobody waits for the answer any more
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.asked = append(c.asked, r.URL.Path)
		if c.refuse != nil && c.refuse(r) {
			w.WriteHeader(http.StatusConflict)
			return
		}
		how, what, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		for name, id := range c.members {
			if how == "accounts" && what == id || how == "people" && what == name {
				delete(c.members, name)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	})
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.came = append(c.came, time.Now())
		c.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(c.Close)
	return c
}

// signUp is how visitors join the club: under this name, and with a login after it or not.
func (c *club) signUp(visitors int, name, remove string, login bool) RunSpec {
	names := map[string]string{"tok": "accessToken", "account": "id"}
	flow := &domain.SignupFlow{
		Steps:    []domain.SignupStep{{ID: "register", Method: "POST", Path: "/signup", Body: `{"name":"` + name + `"}`, Extract: names}},
		Capture:  domain.SignupCapture{Token: "tok", Subject: "account"},
		Teardown: []domain.SignupStep{{ID: "remove", Method: "DELETE", Path: remove}},
	}
	if login {
		flow.Steps = append(flow.Steps, domain.SignupStep{ID: "login", Method: "POST", Path: "/login", Body: `{"name":"` + name + `"}`, Extract: names})
	}
	return specAuth(c.URL, visitors, &domain.CredentialPool{ID: "p", Strategy: domain.CredBootstrapSignup, SignupFlow: flow})
}

// numbers are the accounts that are there, old ones and new ones.
func (c *club) numbers() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var all []string
	for _, id := range c.members {
		all = append(all, id)
	}
	slices.Sort(all)
	return all
}

// says reports whether one of the remarks has all of these words in it.
func says(notes []domain.Text, lang string, words ...string) bool {
	return slices.ContainsFunc(notes, func(n domain.Text) bool {
		return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(n[lang], w) })
	})
}

// TestOnlyWhatARunHasMadeIsDeleted: user0 and user1 were there before. A server that says so
// with a 409 often sends their token along, one that hands them out as if they were new says
// 200, and both used to lose the accounts for it.
func TestOnlyWhatARunHasMadeIsDeleted(t *testing.T) {
	for _, known := range []int{http.StatusConflict, http.StatusOK} {
		t.Run(fmt.Sprint(known), func(t *testing.T) {
			t.Parallel()
			c := newClub(t, "user0", "user1", "boss")
			c.known = known
			rep := runBootstrapE2E(t, c.signUp(4, "", "/accounts/{{.subject}}", false))
			if rep.Run.Status != domain.RunCompleted {
				t.Fatalf("%s: %s", rep.Run.Status, rep.Run.KillReason)
			}
			if got, want := c.numbers(), []string{"old-boss", "old-user0", "old-user1"}; !slices.Equal(got, want) {
				t.Errorf("%v are there afterwards, want %v", got, want)
			}
			if !says(rep.Notes, "en", "2 sign-ups may have got accounts that were there before the run (old-user0, old-user1), so those were left alone.", "{{.visitor}}") ||
				!says(rep.Notes, "ko", "가입 2건은 전부터 있던 계정을 받았을 수 있어서, 그 계정(old-user0, old-user1)은 지우지 않았어요.", "{{.visitor}}") {
				t.Errorf("notes: %v", rep.Notes)
			}
		})
	}
}

// TestDeletingCountsWithTheRest: the last requests of the visitors and the first ones that
// delete their accounts arrive in the same second. There were 117 in it once, with a limit
// of 75. A busy computer may hold some up on their way, but not three times in a row.
func TestDeletingCountsWithTheRest(t *testing.T) {
	t.Parallel()
	for try := 1; ; try++ {
		c := newClub(t)
		spec := c.signUp(30, "{{.visitor}}", "/accounts/{{.subject}}", false)
		spec.TargetEnv.RateCap.MaxRPS = 40
		runBootstrapE2E(t, spec)
		if len(c.came) != 90+2*tried || len(c.numbers()) > 0 {
			t.Fatalf("%d requests, and %d accounts are left", len(c.came), len(c.numbers()))
		}
		most := 0
		for i, j := 0, 0; i < len(c.came); i++ {
			for c.came[i].Sub(c.came[j]) >= time.Second {
				j++
			}
			most = max(most, i-j+1)
		}
		if most <= 40 {
			return
		}
		if t.Logf("try %d: %d requests in one second", try, most); try == 3 {
			t.Fatal("the limit was not kept")
		}
	}
}

// TestAnAccountThatNobodyCanNameIsLeft: a request to delete it would have gone to the whole
// list.
func TestAnAccountThatNobodyCanNameIsLeft(t *testing.T) {
	t.Parallel()
	c := newClub(t, "boss")
	c.greet = func(w http.ResponseWriter, joined int) bool {
		if joined != tried+3 {
			return false
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("<html>Welcome!</html>"))
		return true
	}
	rep := runBootstrapE2E(t, c.signUp(3, "{{.visitor}}", "/accounts/{{.subject}}", false))
	if got, want := c.numbers(), []string{"new-5", "old-boss"}; !slices.Equal(got, want) {
		t.Errorf("%v are there afterwards, want %v", got, want)
	}
	if slices.Contains(c.asked, "/accounts/") {
		t.Errorf("the whole list was to be deleted: %v", c.asked)
	}
	if !says(rep.Notes, "en", "1 of the 3 accounts", "did not say which account it is") || !says(rep.Notes, "ko", "3개 중 1개", "어느 계정인지") {
		t.Errorf("notes: %v", rep.Notes)
	}
}

// TestAListThatShowsSomebodyElse: a teardown looked for its account in a list. The server ignored
// what it was asked for, as many do, and the first one on the list was deleted.
func TestAListThatShowsSomebodyElse(t *testing.T) {
	t.Parallel()
	c := newClub(t, "boss")
	spec := c.signUp(3, "{{.visitor}}", "/accounts/{{.no}}", false)
	flow := spec.CredentialPool.SignupFlow
	flow.Teardown = slices.Insert(flow.Teardown, 0, domain.SignupStep{ID: "find", Method: "GET", Path: "/accounts?name={{.visitor}}", Extract: map[string]string{"no": "0.id"}})
	rep := runBootstrapE2E(t, spec)
	if got, want := c.numbers(), []string{"new-1", "new-2", "old-boss"}; !slices.Equal(got, want) || len(c.asked) > 0 {
		t.Errorf("%v are there afterwards, want %v, and somebody wanted to delete %v", got, want, c.asked)
	}
	if why := []domain.Text{rep.Run.KillText}; rep.Run.Status != domain.RunFailed ||
		!says(why, "en", "GET /accounts: the visitor's e-mail address or login isn't next to what it has found") || !says(why, "ko", "GET /accounts: 찾은 값 옆에 방문자의 이메일이나 아이디가 없어서") {
		t.Errorf("%s: %v", rep.Run.Status, why)
	}
}

// TestARunThatCannotDeleteItsAccounts: hundreds of them were still there after a run, because the
// address in the teardown was an old one. Now two are made and deleted before anybody comes.
func TestARunThatCannotDeleteItsAccounts(t *testing.T) {
	var since time.Time
	for name, c := range map[string]struct {
		remove  string
		refuse  func(asked int, path string) bool // whether the server refuses to delete, the asked-th time
		starts  bool
		left    []string
		en, ko  string // why it does not start
		visits  int
		members []string
	}{
		"it can":            {"/accounts/{{.subject}}", nil, true, nil, "", "", 3, nil},
		"at an old address": {"/v1/accounts/{{.subject}}", nil, false, []string{"new-1", "new-2"}, "DELETE /v1/accounts/{subject} answered 404. To leave all of them there, use --keep-accounts", "DELETE /v1/accounts/{subject} 요청에 서버가 이렇게 답했어요: 404. 계정을 모두 남겨 둬도 되면 --keep-accounts를", 0, nil},
		"it needs a moment": {"/accounts/{{.subject}}", func(asked int, _ string) bool {
			if asked == 1 {
				since = time.Now()
			}
			return time.Since(since) < 700*time.Millisecond
		}, true, nil, "", "", 3, nil},
		"one of the first stays": {"/accounts/{{.subject}}", func(_ int, path string) bool { return path == "/accounts/new-1" }, true, []string{"new-1"}, "", "", 3, nil},
		"later it can't":         {"/accounts/{{.subject}}", func(asked int, _ string) bool { return asked > 2 }, true, []string{"new-3", "new-4", "new-5"}, "", "", 3, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			club, asked := newClub(t), 0
			club.refuse = func(r *http.Request) bool {
				asked++
				return c.refuse != nil && c.refuse(asked, r.URL.Path)
			}
			rep := runBootstrapE2E(t, club.signUp(3, "{{.visitor}}", c.remove, false))
			if got := club.numbers(); !slices.Equal(got, c.left) || rep.Stats.Total != c.visits {
				t.Errorf("%v are there after %d visits, want %v after %d", got, rep.Stats.Total, c.left, c.visits)
			}
			if started := rep.Run.Status == domain.RunCompleted; started != c.starts || !started && rep.Run.Status != domain.RunFailed {
				t.Fatalf("%s: %s", rep.Run.Status, rep.Run.KillReason)
			}
			if why := []domain.Text{rep.Run.KillText}; !c.starts && (!says(why, "en", "it could not delete the accounts it makes, so no visitors were sent", c.en) || !says(why, "ko", "방문자를 보내지 않았어요", c.ko)) {
				t.Errorf("it says %v", why)
			}
			if len(c.left) > 0 != says(rep.Notes, "en", fmt.Sprintf("could not be deleted and %s still there (%s).", map[bool]string{true: "is", false: "are"}[len(c.left) == 1], strings.Join(c.left, ", "))) {
				t.Errorf("notes: %v", rep.Notes)
			}
			if says(rep.Notes, "en", "The first one because of") != (c.starts && len(c.left) > 0) {
				t.Errorf("the reason belongs to one of the two: %v", rep.Notes)
			}
		})
	}
}

// lounge is a server that keeps the id of a session when somebody else logs in with it, as many do.
// It never tells who is logged in.
type lounge struct {
	*httptest.Server
	mu       sync.Mutex
	people   map[string]bool
	sessions map[string]string
}

func newLounge(t *testing.T) *lounge {
	l := &lounge{people: map[string]bool{"kim": true}, sessions: map[string]string{}}
	l.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		defer l.mu.Unlock()
		sid := ""
		if ck, err := r.Cookie("sid"); err == nil {
			sid = ck.Value
		}
		var in struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch who := l.sessions[sid]; r.Method + " " + r.URL.Path {
		case "POST /signup":
			sid = fmt.Sprintf("s-%d", len(l.sessions)+1)
			l.people[in.Name], l.sessions[sid] = true, in.Name
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: sid, Path: "/"})
			w.WriteHeader(http.StatusCreated)
		case "POST /login/id":
			l.sessions[sid] = in.Name
		case "DELETE /me":
			if !l.people[who] {
				w.WriteHeader(http.StatusUnauthorized)
			}
			delete(l.people, who)
		case "POST /mails/stop":
			w.WriteHeader(http.StatusForbidden)
		case "GET /me":
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(l.Close)
	return l
}

func (l *lounge) signUp(teardown ...domain.SignupStep) RunSpec {
	return specAuth(l.URL, 3, &domain.CredentialPool{ID: "p", Strategy: domain.CredBootstrapSignup, SignupFlow: &domain.SignupFlow{
		Steps:    []domain.SignupStep{{ID: "register", Method: "POST", Path: "/signup", Body: `{"name":"{{.visitor}}"}`}},
		Teardown: teardown,
	}})
}

// TestLoggedInOnTheJourney: everybody logs in as kim there, and kim has their sessions from then on. As
// this server doesn't tell who is logged in, nobody even sets out.
func TestLoggedInOnTheJourney(t *testing.T) {
	for _, as := range []string{"kim", "{{.visitor}}"} {
		l := newLounge(t)
		spec := l.signUp(domain.SignupStep{ID: "leave", Method: "DELETE", Path: "/me"})
		for id := range spec.Templates {
			spec.Templates[id] = domain.APITemplate{ID: id, Method: "POST", Path: "/login/id", PayloadTemplate: `{"name":"` + as + `"}`}
		}
		rep := runBootstrapE2E(t, spec)
		own, why := as != "kim", rep.Run.KillText
		if !l.people["kim"] || (len(l.people) == 1) != own || (rep.Run.Status == domain.RunCompleted) != own || own == says([]domain.Text{why}, "en", "because of POST /login/id") {
			t.Errorf("as %s: %v are there. %s: %v", as, l.people, rep.Run.Status, why)
		}
	}
}

// TestWhyTheFirstTryFailed: it has deleted the accounts and got stuck after that, so the second one
// can't even log in. People have to hear what was wrong at first.
func TestWhyTheFirstTryFailed(t *testing.T) {
	rep := runBootstrapE2E(t, newLounge(t).signUp(
		domain.SignupStep{ID: "leave", Method: "DELETE", Path: "/me"},
		domain.SignupStep{ID: "stop", Method: "POST", Path: "/mails/stop", Body: `{"all":true}`}))
	if !says([]domain.Text{rep.Run.KillText}, "en", "POST /mails/stop answered 403") {
		t.Errorf("%s: %v", rep.Run.Status, rep.Run.KillText)
	}
}

// TestStoppedBeforeAnybodyCame: the accounts that are made to try the teardown go, too.
func TestStoppedBeforeAnybodyCame(t *testing.T) {
	t.Parallel()
	c := newClub(t)
	made := make(chan struct{}, 9)
	c.greet = func(http.ResponseWriter, int) bool {
		made <- struct{}{}
		time.Sleep(100 * time.Millisecond)
		return false
	}
	s := NewServer(load.NewRESTAdapter(20 * time.Second))
	run := begin(t, s, c.signUp(3, "{{.visitor}}", "/accounts/{{.subject}}", false))
	<-made
	stop := httptest.NewRecorder()
	s.Handler().ServeHTTP(stop, httptest.NewRequest(http.MethodPost, "http://localhost/runs/"+string(run)+"/kill", nil))
	<-s.runs[run].done
	rep, _ := s.reportFor(run)
	if left := c.numbers(); len(left) > 0 || c.joined > tried || rep.Run.Status != domain.RunKilled || strings.Contains(rep.Run.KillReason, "could not delete") {
		t.Errorf("%v of %d are left, %s: %s", left, c.joined, rep.Run.Status, rep.Run.KillReason)
	}
}

// TestTryingTakesNoLongerThanItMay: a server that never answers a DELETE.
func TestTryingTakesNoLongerThanItMay(t *testing.T) {
	t.Parallel()
	c := newClub(t)
	c.leaving = func(r *http.Request) { <-r.Context().Done() }
	spec := c.signUp(4, "{{.visitor}}", "/accounts/{{.subject}}", false)
	boot, err := NewServer(load.NewRESTAdapter(time.Minute)).bootstrapAuthFor(aRun(newGuardFor(t, spec)), spec)
	if err != nil {
		t.Fatal(err)
	}
	boot.patience = time.Second
	began := time.Now()
	err = boot.tryOut(context.Background())
	if took := time.Since(began); took > 10*time.Second || err == nil || !strings.Contains(err.Error(), "it took longer than 1 seconds") {
		t.Errorf("%v after %v", err, took)
	}
}

// TestOneAccountForEverybody: some servers answer 201 (Created) to whatever comes, and hand out
// the account that was there. The first visitor took it for a new one, and it was deleted.
func TestOneAccountForEverybody(t *testing.T) {
	t.Parallel()
	c := newClub(t, "boss")
	c.known = http.StatusCreated
	rep := runBootstrapE2E(t, c.signUp(1, "boss", "/accounts/{{.subject}}", false)) // the only one after the two that try it
	if got := c.numbers(); !slices.Equal(got, []string{"old-boss"}) || len(c.asked) > 0 {
		t.Errorf("%v are there afterwards, and somebody wanted to delete %v", got, c.asked)
	}
	if !says(rep.Notes, "en", "3 sign-ups may have got accounts that were there before the run (old-boss), so those were left alone. If the run did make some of them, they are still there.") ||
		!says(rep.Notes, "ko", "가입 3건은 전부터 있던 계정을 받았을 수 있어서, 그 계정(old-boss)은 지우지 않았어요. 이번 실행이 만든 계정이 있다면 그대로 남아 있어요.") {
		t.Errorf("notes: %v", rep.Notes)
	}
}

// TestSignUpsWithoutAClearAnswer: the server made an account and then said 500. By the name
// of the visitor it can be deleted all the same, otherwise somebody has to hear of it.
func TestSignUpsWithoutAClearAnswer(t *testing.T) {
	for remove, left := range map[string]int{"/people/{{.visitor}}": 0, "/accounts/{{.subject}}": 1} {
		t.Run(remove, func(t *testing.T) {
			t.Parallel()
			c := newClub(t)
			c.greet = func(w http.ResponseWriter, joined int) bool {
				if joined == 1 {
					w.WriteHeader(http.StatusInternalServerError)
				}
				return joined == 1
			}
			rep := runBootstrapE2E(t, c.signUp(1, "{{.visitor}}", remove, false))
			if rep.Run.Status != domain.RunCompleted { // the second try finds the account of the first
				t.Fatalf("%s: %s", rep.Run.Status, rep.Run.KillReason)
			}
			if got := c.numbers(); len(got) != left {
				t.Errorf("%v are there afterwards, want %d", got, left)
			}
			if got := says(rep.Notes, "en", "It isn't clear whether 1 sign-up made an account") && says(rep.Notes, "ko", "가입 1건은 계정이 만들어졌는지"); got != (left > 0) {
				t.Errorf("notes: %v", rep.Notes)
			}
		})
	}
}

// TestHalfASignUpIsNotForgotten: the account was made, and then the token failed. In three
// rounds the next visitor with that number is somebody else, with an account of their own.
func TestHalfASignUpIsNotForgotten(t *testing.T) {
	t.Parallel()
	c := newClub(t)
	c.greet = func(w http.ResponseWriter, joined int) bool {
		if (joined-tried)%7 != 0 { // none of the lone visitors
			return false
		}
		w.WriteHeader(http.StatusCreated)
		return true
	}
	spec := c.signUp(1, "{{.visitor}}", "/people/{{.visitor}}", false)
	spec.Probe = &domain.Probe{PeakRPS: 40, CrowdSeconds: 2, HoldSeconds: 1, AloneSeconds: 1, ReplaySeconds: 2}
	s := NewServer(load.NewRESTAdapter(5 * time.Second))
	finish(t, s, begin(t, s, spec))
	if got := c.numbers(); c.joined < 20 || len(got) > 0 {
		t.Errorf("of %d accounts %v are still there", c.joined, got)
	}
}

// TestDeletingIsPartOfTheRun: the visitors are gone, but nobody may start another run, and
// the report is not finished.
func TestDeletingIsPartOfTheRun(t *testing.T) {
	t.Parallel()
	c := newClub(t)
	let, free := make(chan struct{}), tried+1 // those before the run, and the first after it
	c.leaving = func(*http.Request) {
		c.mu.Lock()
		free--
		waits := free < 0
		c.mu.Unlock()
		if waits {
			<-let
		}
	}
	s := NewServer(load.NewRESTAdapter(20 * time.Second))
	spec := c.signUp(3, "{{.visitor}}", "/accounts/{{.subject}}", false)
	run := begin(t, s, spec)
	report := func() Report { rep, _ := s.reportFor(run); return rep }
	for wait := time.Now().Add(20 * time.Second); s.runs[run].live.snapshot().Deleted < 1; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(wait) {
			t.Fatalf("it never came to that: %+v", report().Run)
		}
	}
	if live := s.runs[run].live.snapshot(); live.Phase != phaseCleanup || live.Accounts != 3 || live.Deleted != 1 {
		t.Errorf("%+v", live)
	}
	if rep := report(); !rep.Going || rep.Run.Status != domain.RunRunning {
		t.Errorf("going %v, %s", rep.Going, rep.Run.Status)
	}
	if runs, err := s.Runs(5); err != nil || len(runs) != 1 || !runs[0].Going {
		t.Errorf("the list: %+v, %v", runs, err)
	}
	id, err := s.CreateExperiment(spec)
	if err != nil {
		t.Fatal(err)
	}
	var busy *busyError
	if _, err := s.StartRun(id); !errors.As(err, &busy) || busy.run != run || !strings.Contains(domain.InAnyWords(err)["ko"], "아직 지우고 있어요") {
		t.Errorf("another run at the same time: %v", err)
	}
	stop := httptest.NewRecorder()
	s.Handler().ServeHTTP(stop, httptest.NewRequest(http.MethodPost, "http://localhost/runs/"+string(run)+"/kill", nil))
	if stop.Code != http.StatusConflict {
		t.Errorf("there is nothing to stop any more, but it says %d %s", stop.Code, stop.Body)
	}
	close(let)
	<-s.runs[run].done
	if rep := report(); rep.Going || rep.Run.Status != domain.RunCompleted || len(c.numbers()) > 0 {
		t.Errorf("going %v, %s, %v left", rep.Going, rep.Run.Status, c.numbers())
	}
	if runs, err := s.Runs(5); err != nil || len(runs) != 1 || runs[0].Going {
		t.Errorf("the list: %+v, %v", runs, err)
	}
	if run, err := s.StartRun(id); err != nil {
		t.Errorf("now another one can start, but: %v", err)
	} else {
		<-s.runs[run].done
	}
}

// TestClosingWaitsForTheDeleting: nobody else knows the accounts, and some of them may be
// made at this very moment.
func TestClosingWaitsForTheDeleting(t *testing.T) {
	for _, during := range []string{"the sign-ups", "the deleting"} {
		t.Run(during, func(t *testing.T) {
			t.Parallel()
			c := newClub(t)
			there := make(chan struct{}, 3)
			slowly := func(when string) {
				if when == during {
					there <- struct{}{}
				}
				time.Sleep(400 * time.Millisecond)
			}
			c.greet = func(http.ResponseWriter, int) bool { slowly("the sign-ups"); return false }
			c.leaving = func(*http.Request) { slowly("the deleting") }
			s := NewServer(load.NewRESTAdapter(20 * time.Second))
			begin(t, s, c.signUp(3, "{{.visitor}}", "/accounts/{{.subject}}", false))
			select {
			case <-there:
			case <-time.After(20 * time.Second):
				t.Fatal("it never came to that")
			}
			soon, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
			defer cancel()
			told := 0
			if err := s.Shutdown(soon, func() { told++ }); err != nil || told != 1 {
				t.Errorf("%v, said %d times why it takes longer", err, told)
			}
			if got := c.numbers(); len(got) > 0 {
				t.Errorf("%v are still there", got)
			}
		})
	}
}

// TestDeletingGivesUp when nothing comes of it, but not only because it takes long.
func TestDeletingGivesUp(t *testing.T) {
	tidyUp := func(t *testing.T, leaving func(*http.Request)) (left int, notes []domain.Text) {
		t.Parallel()
		c := newClub(t)
		c.leaving = leaving
		spec := c.signUp(4, "{{.visitor}}", "/accounts/{{.subject}}", false)
		boot, err := NewServer(load.NewRESTAdapter(time.Minute)).bootstrapAuthFor(aRun(newGuardFor(t, spec)), spec)
		if err != nil {
			t.Fatal(err)
		}
		if err := boot.Prewarm(context.Background(), 4); err != nil {
			t.Fatal(err)
		}
		boot.patience, boot.prewarmConcurrency = 700*time.Millisecond, 1
		rs := &runState{live: newLiveView(time.Now)}
		boot.runTeardown(rs)
		return len(c.numbers()), rs.staticNotes
	}
	t.Run("no answer", func(t *testing.T) {
		left, notes := tidyUp(t, func(r *http.Request) { <-r.Context().Done() })
		if left != 4 || !says(notes, "en", "4 of the 4 accounts", "not a single one could be deleted") || !says(notes, "ko", "4개 중 4개", "하나도 지우지 못해서") {
			t.Errorf("%d left, notes: %v", left, notes)
		}
	})
	t.Run("slow", func(t *testing.T) {
		if left, notes := tidyUp(t, func(*http.Request) { time.Sleep(300 * time.Millisecond) }); left > 0 || len(notes) > 0 {
			t.Errorf("%d left, notes: %v", left, notes)
		}
	})
}
