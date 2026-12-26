package api

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/runspec"
	"github.com/chordpli/tmula/server/internal/store"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// withLogin puts a login in front of the shop: every visitor has to send
// POST /login first.
func withLogin(spec RunSpec, scope domain.LoginScope) RunSpec {
	spec.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredLogin, LoginFlowID: idp("login"), LoginScope: scope}
	spec.LoginFlow = loginFlowSpecFor()
	t := spec.LoginFlow.Templates["tlogin"]
	t.PayloadTemplate = `{"user":"kim","password":"hunter2"}`
	spec.LoginFlow.Templates["tlogin"] = t
	return spec
}

// token makes a 200 of the shop an answer a login can use.
func token(shop *testShop) {
	next := shop.Config.Handler
	shop.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			w = &answered{ResponseWriter: w, body: `{"access_token":"abc123","user":"kim"}`}
		}
		next.ServeHTTP(w, r)
	})
}

type answered struct {
	http.ResponseWriter
	body string
}

func (a *answered) WriteHeader(code int) {
	a.ResponseWriter.WriteHeader(code)
	if code == http.StatusOK {
		_, _ = a.Write([]byte(a.body))
	}
}

// TestNobodyComesWithAnAccountInUse: the lone visitors go the way of some of the crowd, and
// once they came with the same accounts, too. Where everybody may book one table, five of
// the crowd were turned away for that, and the answer blamed what they sent. Only a visit
// that is walked again has the account of the first time: a fault may well stick to that.
func TestNobodyComesWithAnAccountInUse(t *testing.T) {
	for _, c := range []struct {
		strategy domain.CredentialStrategy
		faulty   bool // every third account is broken, but none of the first
	}{{domain.CredPool, false}, {domain.CredLogin, false}, {domain.CredBootstrapSignup, false}, {domain.CredPool, true}} {
		t.Run(fmt.Sprintf("%s, faulty %v", c.strategy, c.faulty), func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			came, booked, twice := make(map[string]string), make(map[string]int), 0 // the account of every visit, and the tables of every account
			shop := &testShop{Server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/enter" {
					who, _ := io.ReadAll(r.Body)
					_, _ = fmt.Fprintf(w, `{"accessToken":%q}`, who)
					return
				}
				who := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				mu.Lock()
				defer mu.Unlock()
				came[r.Header.Get(load.HeaderSessionID)] = who
				if r.URL.Path != "/cart" {
					return
				}
				booked[who]++
				if n, _ := strconv.Atoi(who); c.faulty && n > soloTries && n%3 == 0 {
					w.WriteHeader(http.StatusInternalServerError)
				} else if !c.faulty && booked[who] > 1 {
					if !strings.HasPrefix(r.Header.Get(load.HeaderSessionID), "replay-") { // for those, see below
						twice++
					}
					w.WriteHeader(http.StatusConflict)
				}
			}))}
			t.Cleanup(shop.Close)
			spec := shop.spec(domain.Probe{PeakRPS: 150, ReplaySeconds: 6})
			spec.Workload.Arrival.PeakRate = 70
			for id, tmpl := range spec.Templates {
				tmpl.Headers = map[string]string{"Authorization": "Bearer {{.token}}"}
				spec.Templates[id] = tmpl
			}
			if c.strategy == domain.CredLogin {
				spec = withLogin(spec, domain.LoginPerUser)
				enter := domain.APITemplate{ID: "tlogin", Protocol: domain.ProtocolREST, Method: "POST", Path: "/enter", PayloadTemplate: "{{.username}}"}
				enter.Extract = map[string]string{"token": "accessToken"}
				spec.LoginFlow.Templates["tlogin"], spec.LoginFlow.SubjectVar = enter, ""
			} else {
				spec.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: c.strategy}
			}
			if c.strategy == domain.CredBootstrapSignup {
				spec.CredentialPool.KeepAccounts = true
				spec.CredentialPool.SignupFlow = &domain.SignupFlow{Steps: []domain.SignupStep{{ID: "up", Method: "POST", Path: "/enter", Body: "{{.userIndex}}"}}}
			} else {
				for i := range 2000 {
					name := strconv.Itoa(i)
					spec.CredentialPool.Entries = append(spec.CredentialPool.Entries, domain.Credential{Subject: name, Secret: name})
				}
			}
			// Nor is a number left out: maybe there are just enough of them. When this computer
			// stands still, some visits are over before they begin.
			var v *verdict.Analysis
			var missing []int
			for try := 1; try == 1 || len(missing) > 0 && try <= 3; try++ {
				v = runProbe(t, spec, func() {
					mu.Lock()
					defer mu.Unlock()
					clear(came)
					clear(booked)
					twice = 0
				}).Verdict
				accounts := make(map[string]bool)
				for _, who := range came {
					accounts[who] = true
				}
				missing = nil
				for i := range len(accounts) {
					if !accounts[strconv.Itoa(i)] {
						missing = append(missing, i)
					}
				}
			}
			if len(missing) > 0 && v.Stood == nil {
				t.Errorf("%d visits, and no account %v", len(came), missing)
			}
			st := v.StepByID("cart")
			if twice > 0 {
				t.Errorf("%d came with an account that had booked before: %+v", twice, st)
			}
			if c.faulty && st.Cause != verdict.CauseBug {
				t.Errorf("it takes a certain account and no load, but the cause is %q: %+v", st.Cause, st)
			}
			// Visitors of the crowd go by their number, and whoever is one of them come again.
			account, visitor, again := make(map[string]string), make(map[string]string), 0
			for visit, who := range came {
				name := visit
				if number, crowd := strings.CutPrefix(visit, "user-s"); crowd {
					name = number
				} else if number, replay := strings.CutPrefix(visit, "replay-"); replay {
					name, _, _ = strings.Cut(number, "-")
					again++
				}
				if other := cmp.Or(account[name], who); other != who {
					t.Errorf("visitor %s came as %s and as %s", name, who, other)
				}
				if other := cmp.Or(visitor[who], name); other != name {
					t.Errorf("visitors %s and %s both came as %s", name, other, who)
				}
				account[name], visitor[who] = who, name
			}
			if c.faulty && again == 0 {
				t.Error("nobody came again")
			}
		})
	}
}

// TestFewAccountsForManyVisitors: everybody books once, and forty accounts have to do for
// all of them. The answer names the accounts, and what gives way next to that is not hidden:
// not at the same step, and not at the one behind it, which nobody reaches without having
// been turned away any more once the crowd has left. Where everybody may do it once for each
// of several things, it is about the accounts just the same.
func TestFewAccountsForManyVisitors(t *testing.T) {
	for _, c := range []struct {
		weak     domain.ID
		accounts int
		things   int // one of which stands in the address
	}{{"", 40, 1}, {"cart", 40, 1}, {"checkout", 200, 1}, {"", 20, 10}} {
		weak, accounts := c.weak, c.accounts
		t.Run(fmt.Sprintf("weak: %s, things: %d", weak, c.things), func(t *testing.T) {
			t.Parallel()
			var came atomic.Int64
			play := func() *verdict.Analysis {
				var mu sync.Mutex
				var busy atomic.Int64
				booked := make(map[string]bool)
				came.Store(0)
				shop := &testShop{Server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/" {
						came.Add(1)
					}
					n := int64(0)
					if r.URL.Path == "/"+string(weak) {
						n = busy.Add(1)
						defer busy.Add(-1)
						time.Sleep(40 * time.Millisecond)
					}
					if time.Sleep(20 * time.Millisecond); weak != "" && n > 2 {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					who := r.Header.Get("Authorization")
					mu.Lock()
					defer mu.Unlock()
					if !strings.HasPrefix(r.URL.Path, "/cart") {
						return
					}
					if booked[who+r.URL.Path] {
						w.WriteHeader(http.StatusConflict)
					}
					booked[who+r.URL.Path] = true
				}))}
				defer shop.Close()
				spec := withHeader(shop.spec(quick()), "Bearer {{.token}}", "")
				if cart := spec.Templates["/cart"]; c.things > 1 {
					cart.Seen = make(map[string]int)
					for i := range c.things {
						cart.Seen[fmt.Sprintf("/cart/%d", i)] = 5
					}
					cart.Path = "/cart/0"
					spec.Templates["/cart"] = cart
				}
				spec.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredPool}
				for i := range accounts {
					name := strconv.Itoa(i)
					spec.CredentialPool.Entries = append(spec.CredentialPool.Entries, domain.Credential{Subject: name, Secret: name})
				}
				s := NewServer(load.NewRESTAdapter(10 * time.Second))
				return finish(t, s, begin(t, s, spec)).Verdict
			}
			v := play()
			for try := 1; v.Outcome == verdict.OutcomeUnsure && try < 3; try++ { // too busy to tell, as for runProbe
				v = play()
			}
			share := fmt.Sprintf("visitors share %d logins. ", accounts)
			usedUp := share + "Each login got through once, and whoever came with it after that was turned down."
			all := usedUp
			if c.things > 1 {
				usedUp = share + "The same request got through once with each login, and was turned down after that."
				all = share + fmt.Sprintf("Each login got through %d times, and", c.things) // if it went on for so long
			}
			text := v.Text["en"]
			if !strings.Contains(text.Why, usedUp) && !strings.Contains(text.Why, all) {
				t.Errorf("nobody says that the accounts are used up: %s", text.Why)
			}
			if weak != "" {
				if st := v.StepByID(weak); v.Outcome != verdict.OutcomeBroke || v.Step != weak || st.Cause != verdict.CauseLoad {
					t.Errorf("%s gives way when three come at once, but it is %q at %q: %+v", weak, v.Outcome, v.Step, st)
				}
				if v.RecoveredIn == 0 {
					t.Error("it works for whoever comes alone, and nobody noticed")
				}
				return
			}
			if st := v.StepByID("cart"); v.Outcome != verdict.OutcomeBug || v.Step != "cart" || v.Fix != verdict.FixLogins || st.Cause != verdict.CauseLasting {
				t.Errorf("it is about the accounts, but it is %q at %q, fix %q: %+v", v.Outcome, v.Step, v.Fix, st)
			}
			_, number, _ := strings.Cut(strings.Join(text.Next, " "), "This load takes about ")
			number, _, _ = strings.Cut(number, " test accounts.")
			// The server has also met those who came once the crowd had gone, and the look at the
			// target before it all.
			visitors := came.Load() - int64(v.StepByID("home").After.Calls) - 1
			if enough, _ := strconv.ParseInt(strings.ReplaceAll(number, ",", ""), 10, 64); enough < visitors || enough > 2*visitors {
				t.Errorf("%d came, and the advice is to have %d accounts: %q", visitors, enough, text.Next)
			}
		})
	}
}

// A login that gives way keeps people out. The visitors who got in find everything in
// order, so without the login the run would say that it held.
func TestALoginThatGivesWayIsWhatBrokeFirst(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(path string, busy int64) int {
		if path == "/login" && busy > 1 {
			return http.StatusServiceUnavailable
		}
		return http.StatusOK
	})
	token(shop)
	rep := runProbe(t, withLogin(shop.spec(quick()), ""))
	v := rep.Verdict
	if v.Outcome != verdict.OutcomeBroke || v.Step != runspec.SignInID("login") {
		t.Fatalf("got %q at %q, want the login to break", v.Outcome, v.Step)
	}
	st := v.StepByID(v.Step)
	if st.Cause != verdict.CauseLoad || st.Label != "POST /login" {
		t.Errorf("the login gave way: cause %q, label %q", st.Cause, st.Label)
	}
	if rep.Journey.Start != v.Step || len(rep.Journey.Nodes) != 5 {
		t.Errorf("the login is not on the map: it starts at %q", rep.Journey.Start)
	}
	if rep.Stats.StatusCounts[http.StatusServiceUnavailable] == 0 {
		t.Error("the refused logins are missing in the numbers")
	}
	for _, n := range rep.Notes {
		if strings.Contains(n["en"], "could not sign in") {
			t.Errorf("a refused login is a result, not a problem of the setup: %q", n)
		}
	}
}

// TestASignUpRecoversToo: whoever has an account does not sign up again. Asking the same
// visitors whether it works again took all the time there is, and showed nothing.
func TestASignUpRecoversToo(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(path string, busy int64) int {
		if path == "/signup" && busy > 1 {
			return http.StatusServiceUnavailable
		}
		return http.StatusOK
	})
	var accounts atomic.Int64
	next := shop.Config.Handler
	shop.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/signup" {
			n := accounts.Add(1)
			w = &answered{ResponseWriter: w, body: fmt.Sprintf(`{"accessToken":"tok-%d","id":"%d"}`, n, n)}
		}
		next.ServeHTTP(w, r)
	})
	spec := shop.spec(quick())
	spec.CredentialPool = signupPool(true)
	v := runProbe(t, spec).Verdict
	if v.Outcome != verdict.OutcomeBroke || v.Step != runspec.SignInID("register") {
		t.Fatalf("got %q at %q, want the sign-up to break", v.Outcome, v.Step)
	}
	if v.RecoveredIn <= 0 {
		t.Error("the sign-up worked again at once, but nobody noticed")
	}
}

func TestAWrongPasswordIsAStepNobodyCanPass(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(path string, _ int64) int {
		if path == "/login" {
			return http.StatusUnauthorized
		}
		return http.StatusOK
	})
	started := time.Now()
	rep := runProbe(t, withLogin(shop.spec(quick()), ""))
	v := rep.Verdict
	if v.Outcome != verdict.OutcomeBlocked || v.Step != runspec.SignInID("login") {
		t.Fatalf("got %q at %q, want the login to stop the run", v.Outcome, v.Step)
	}
	if shop.hitsOn("/") != 0 || shop.hitsOn("/login") > 2*stuckTries {
		t.Errorf("%d visits and %d logins were sent although nobody can get in", shop.hitsOn("/"), shop.hitsOn("/login"))
	}
	if f := v.StepByID(v.Step).Failures; len(f) != 1 || !strings.Contains(f[0].Answer, "sku is required") {
		t.Errorf("the words of the server are missing: %+v", f)
	}
	if v.Fix != verdict.FixLogin || len(rep.Notes) > 0 {
		t.Errorf("fix %q: the answer is about the login, so there is no need to say it again in %v", v.Fix, rep.Notes)
	}
	if took := time.Since(started); took > 20*time.Second {
		t.Errorf("it took %s to say so", took)
	}
}

func TestALoginThatWorksIsPartOfTheLoad(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	token(shop)
	history := t.TempDir()
	keep := func() *Server {
		st, err := store.OpenHistory(history, 10)
		if err != nil {
			t.Fatal(err)
		}
		return NewServer(load.NewRESTAdapter(10*time.Second), WithStore(st))
	}
	s := keep()
	run := begin(t, s, withLogin(shop.spec(quick()), ""))
	rep := finish(t, s, run)
	if !nothingBroke(rep.Verdict) {
		t.Fatalf("got %q for a healthy shop", rep.Verdict.Outcome)
	}
	// Every visitor logs in, also the ones who had walked alone before.
	login := rep.Verdict.StepByID(runspec.SignInID("login"))
	home := rep.Verdict.StepByID("home")
	if login == nil || login.Crowd.Calls < home.Crowd.Calls || login.Before.Calls != home.Before.Calls {
		t.Errorf("logins %+v, visits %+v", login, home)
	}

	// The result that was kept shows the login too, and nothing of what was sent for it.
	old, ok := keep().reportFor(run)
	if !ok || old.Journey == nil || old.Journey.Start != login.ID {
		t.Errorf("the login is gone from the kept result: %+v", old.Journey)
	}
	kept, err := keep().SpecOf(run)
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(kept); strings.Contains(string(raw), "hunter2") {
		t.Errorf("the password was written to the disk: %s", raw)
	}
}

func TestOneLoginForEverybodyIsNoStep(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	token(shop)
	spec := withLogin(shop.spec(domain.Probe{PeakRPS: 60}), domain.LoginShared)
	spec.Workload.DurationSeconds, spec.Workload.Arrival.RampSeconds = 2, 2
	s := NewServer(load.NewRESTAdapter(10 * time.Second))
	rep := finish(t, s, begin(t, s, spec))
	if n := shop.hitsOn("/login"); n != 1 {
		t.Errorf("%d logins for one shared token", n)
	}
	if len(rep.Verdict.Steps) != 3 || rep.Journey.Start != "home" {
		t.Errorf("%d steps, starting at %q", len(rep.Verdict.Steps), rep.Journey.Start)
	}
}

// A visitor who signs up on arrival does it once, and an account that is there already
// is no failure.
func TestSigningUpOnArrivalIsPartOfTheVisit(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		status int
		want   verdict.Outcome
	}{{http.StatusServiceUnavailable, verdict.OutcomeBlocked}, {http.StatusConflict, verdict.OutcomeHeld}} {
		t.Run(fmt.Sprint(c.status), func(t *testing.T) {
			t.Parallel()
			shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
			next := shop.Config.Handler
			shop.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/signup" {
					next.ServeHTTP(w, r)
					return
				}
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(`{"token":"abc123","id":"7"}`))
			})
			spec := shop.spec(domain.Probe{PeakRPS: 60})
			spec.Workload.DurationSeconds, spec.Workload.Arrival.RampSeconds = 2, 2
			spec.CredentialPool = &domain.CredentialPool{
				ID: "p", Strategy: domain.CredBootstrapSignup, KeepAccounts: true,
				SignupFlow: &domain.SignupFlow{Steps: []domain.SignupStep{{ID: "signup", Method: "POST", Path: "/signup"}}},
			}
			v := runProbe(t, spec).Verdict
			if v.Outcome != c.want && !(c.want == verdict.OutcomeHeld && nothingBroke(v)) {
				t.Fatalf("got %q, want %q", v.Outcome, c.want)
			}
			if c.want == verdict.OutcomeBlocked && v.StepByID(runspec.SignInID("signup")).Before.Calls != stuckTries {
				t.Errorf("a visitor who is turned away does not try again: %+v", v.StepByID(runspec.SignInID("signup")).Before)
			}
		})
	}
}

// A sign-up needs a name that nobody has taken. The journey that follows needs the same one,
// also when the visitor comes a second time, and so does the end of the account.
func TestSigningUpUnderANameOfOnesOwn(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	next := shop.Config.Handler
	var mu sync.Mutex
	accounts, made, strangers, taken := make(map[string]bool), 0, 0, 0
	shop.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		name := string(body)
		mu.Lock()
		switch {
		case r.URL.Path == "/signup" && accounts[name]:
			taken++
		case r.URL.Path == "/signup":
			accounts[name] = true
			made++
		case r.URL.Path != "/cart" && r.URL.Path != "/leave":
		case !accounts[name]:
			strangers++
		case r.URL.Path == "/leave":
			delete(accounts, name)
		}
		mu.Unlock()
		if r.URL.Path == "/signup" {
			w = &answered{ResponseWriter: w, body: `{"token":"abc123","id":"7"}`}
		}
		next.ServeHTTP(w, r)
	})
	spec := shop.spec(domain.Probe{PeakRPS: 60})
	spec.Workload.DurationSeconds, spec.Workload.Arrival.RampSeconds = 2, 2
	cart := spec.Templates["/cart"]
	cart.PayloadTemplate = "{{.visitor}}@example.com"
	spec.Templates["/cart"] = cart
	spec.CredentialPool = &domain.CredentialPool{
		ID: "p", Strategy: domain.CredBootstrapSignup,
		SignupFlow: &domain.SignupFlow{
			Steps:    []domain.SignupStep{{ID: "signup", Method: "POST", Path: "/signup", Body: cart.PayloadTemplate}},
			Teardown: []domain.SignupStep{{ID: "leave", Method: "POST", Path: "/leave", Body: cart.PayloadTemplate}},
		},
	}
	runProbe(t, spec)
	if made < 10 || taken > 0 || strangers > 0 || len(accounts) > 0 {
		t.Errorf("%d accounts, %d sign-ups with a name that was taken, %d requests of a stranger, %d accounts left", made, taken, strangers, len(accounts))
	}
}

// A journey may have a step with the name of the login. They stay two steps, and a server
// with a certificate of its own can be signed in to when the run may talk to it.
func TestALoginNextToAStepOfTheSameName(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	token(shop)
	secure := httptest.NewTLSServer(shop.Config.Handler)
	t.Cleanup(secure.Close)
	rename := func(id domain.ID) domain.ID {
		if id == "home" {
			return "login"
		}
		return id
	}
	for _, trusted := range []bool{true, false} {
		spec := withLogin(shop.spec(domain.Probe{PeakRPS: 60}), "")
		spec.Workload.DurationSeconds, spec.Workload.Arrival.RampSeconds = 2, 2
		spec.TargetEnv = domain.TargetEnv{BaseURL: secure.URL, SkipTLSVerify: trusted}
		spec.Start = "login"
		for i := range spec.Graph.Nodes {
			spec.Graph.Nodes[i].ID = rename(spec.Graph.Nodes[i].ID)
		}
		for i := range spec.Graph.Edges {
			spec.Graph.Edges[i].From = rename(spec.Graph.Edges[i].From)
		}
		rep := runProbe(t, spec)
		v := rep.Verdict
		if !trusted {
			if v.Outcome != verdict.OutcomeUnreachable && v.Outcome != verdict.OutcomeBlocked {
				t.Errorf("got %q with a certificate nobody trusts: %s", v.Outcome, v.Text["en"].Headline)
			}
			continue
		}
		if !nothingBroke(v) {
			t.Fatalf("got %q: %s %s", v.Outcome, v.Text["en"].Headline, v.Text["en"].Why)
		}
		signIn, page := v.StepByID(runspec.SignInID("login")), v.StepByID("login")
		if signIn == nil || page == nil || signIn.Label != "POST /login" || page.Label != "GET /" {
			t.Fatalf("the login and the step called login should be two steps: %+v, %+v", signIn, page)
		}
		if signIn.Crowd.Calls == 0 || page.Crowd.Calls == 0 {
			t.Errorf("%d logins, %d visits", signIn.Crowd.Calls, page.Crowd.Calls)
		}
	}
}

// TestALoginWithAnOldSession: whoever copies a login out of a browser copies the session along
// with it. Some servers go on with that one, and so all visitors were in the same session, each
// of them as whoever had come last. Others start a new one, and may need the old one for it.
func TestALoginWithAnOldSession(t *testing.T) {
	keeps := func(http.ResponseWriter, string) {}
	repeats := func(w http.ResponseWriter, sid string) {
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: sid, Path: "/"})
	}
	renews := func(w http.ResponseWriter, sid string) { repeats(w, sid+"-new") }
	for name, c := range map[string]struct {
		answer func(w http.ResponseWriter, sid string)
		signUp bool
		scope  domain.LoginScope
		body   string
		ok     bool
	}{
		"the server keeps it":              {keeps, false, "", "", false},
		"the server sends it back":         {repeats, false, "", "", false},
		"the server starts a new one":      {renews, false, "", "", true},
		"a token comes, too":               {repeats, false, "", `{"token":"t-1"}`, true},
		"one login for all, sent back":     {repeats, false, domain.LoginShared, "", true},
		"one login for all, and no answer": {keeps, false, domain.LoginShared, "", false},
		"a sign-up, and it is kept":        {keeps, true, "", "", false},
		"a sign-up, and it comes back":     {repeats, true, "", "", false},
		"a sign-up and a new one":          {renews, true, "", "", true},
		"a sign-up and a token":            {repeats, true, "", `{"token":"t-1"}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			got := make(map[string]int) // the requests of the visitors, by who sends them
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sid := ""
				if ck, err := r.Cookie("sid"); err == nil {
					sid = ck.Value
				}
				if r.URL.Path == "/enter" {
					if sid != "s-old" {
						w.WriteHeader(http.StatusForbidden)
					} else if c.answer(w, sid); c.body != "" {
						_, _ = io.WriteString(w, c.body)
					}
					return
				}
				mu.Lock()
				got[r.Method+" "+sid+r.Header.Get("Authorization")]++
				mu.Unlock()
			}))
			defer srv.Close()
			const old = "lang=ko; sid=s-old"
			spec := specAuth(srv.URL, 3, nil)
			if c.signUp {
				spec.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredBootstrapSignup, SignupFlow: &domain.SignupFlow{
					Steps:    []domain.SignupStep{{ID: "in", Method: "POST", Path: "/enter", Headers: map[string]string{"Cookie": old}, Body: `{"email":"{{.visitor}}@example.com","password":"pw-1"}`}},
					Teardown: []domain.SignupStep{{ID: "out", Method: "DELETE", Path: "/me"}},
				}}
			} else {
				spec = withLogin(spec, c.scope)
				spec.LoginFlow = &runspec.LoginFlowSpec{Start: "in", MaxSteps: 1,
					Graph:     domain.ScenarioGraph{ID: "login", Nodes: []domain.Node{{ID: "in", APITemplateID: "in"}}},
					Templates: map[domain.ID]domain.APITemplate{"in": {Method: "POST", Path: "/enter", Headers: map[string]string{"Cookie": old}}}}
			}
			rep := runInProcess(t, spec, 20*time.Second)
			if ok := rep.Run.Status == domain.RunCompleted; ok != c.ok {
				t.Fatalf("%s: %s", rep.Run.Status, rep.Run.KillReason)
			}
			mu.Lock()
			defer mu.Unlock()
			if c.scope != domain.LoginShared {
				for who := range got {
					if strings.Contains(who, "s-old") && !strings.Contains(who, "s-old-new") {
						t.Errorf("%d times %s", got[who], who)
					}
				}
			}
			if c.ok {
				if len(got) == 0 {
					t.Error("nobody has come")
				}
				return
			}
			block := map[bool]string{false: "auth.login", true: "auth.signup"}[c.signUp]
			for lang, want := range map[string]string{
				"en": "the visitor got no session of their own. The request has one in it already (the cookie sid), and everybody would share that. Take only that cookie out of the request under " + block,
				"ko": "이미 다른 세션이 적혀 있어서(sid 쿠키), 이대로면 모두가 그 세션을 함께 써요. " + block + "에 적은 요청에서 그 쿠키만 지우세요",
			} {
				if said := rep.Run.KillText[lang]; !strings.Contains(said, want) || strings.Contains(said, "s-old") {
					t.Errorf("in %s: %q, want %q", lang, said, want)
				}
			}
		})
	}
}

// A login that lets everybody in without giving them a token is a gap in the scenario. The
// answer to it is what to add, and not a verdict on a server that was never asked.
func TestALoginThatGivesNothingBack(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	next := shop.Config.Handler
	shop.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&answered{ResponseWriter: w, body: `{"ok":true,"data":{"user":{"id":7},"pass":"s3cret"}}`}, r)
	})
	for _, c := range []struct {
		name  string
		flow  func(*runspec.LoginFlowSpec, *domain.APITemplate)
		wants []string
	}{
		{"no name", func(f *runspec.LoginFlowSpec, t *domain.APITemplate) {
			f.TokenVar, f.SubjectVar, t.Extract = "", "", nil
		},
			[]string{"signing in worked", "extract: { token: <name> }", "auth.login", "has data.pass"}},
		{"the wrong name", func(*runspec.LoginFlowSpec, *domain.APITemplate) {}, []string{"signing in failed", "access_token"}},
	} {
		spec := withLogin(shop.spec(quick()), "")
		login := spec.LoginFlow.Templates["tlogin"]
		c.flow(spec.LoginFlow, &login)
		spec.LoginFlow.Templates["tlogin"] = login
		rep := runInProcess(t, spec, 20*time.Second)
		if rep.Run.Status != domain.RunFailed || rep.Verdict != nil {
			t.Fatalf("%s: status %q, verdict %+v", c.name, rep.Run.Status, rep.Verdict)
		}
		for _, want := range append(c.wants, "data.pass, data.user.id, ok") {
			if !strings.Contains(rep.Run.KillReason, want) {
				t.Errorf("%s: %q is missing in %q", c.name, want, rep.Run.KillReason)
			}
		}
		if strings.Contains(rep.Run.KillReason, "s3cret") {
			t.Errorf("%s: only the names may be told: %q", c.name, rep.Run.KillReason)
		}
	}
}
