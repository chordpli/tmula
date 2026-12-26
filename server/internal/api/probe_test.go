package api

import (
	"context"
	"fmt"
	"io"
	"log"
	"maps"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// testShop is a target whose behavior each test decides: home -> cart -> checkout.
type testShop struct {
	*httptest.Server
	// answer returns the status for a request to path while busy others are being
	// served on the same path.
	answer func(path string, busy int64) int
	busy   sync.Map // path -> *atomic.Int64
	hits   sync.Map
}

func newTestShop(t *testing.T, answer func(path string, busy int64) int) *testShop {
	t.Helper()
	s := &testShop{answer: answer}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gauge, _ := s.busy.LoadOrStore(r.URL.Path, new(atomic.Int64))
		hits, _ := s.hits.LoadOrStore(r.URL.Path, new(atomic.Int64))
		hits.(*atomic.Int64).Add(1)
		busy := gauge.(*atomic.Int64).Add(1)
		defer gauge.(*atomic.Int64).Add(-1)
		code := s.answer(r.URL.Path, busy)
		time.Sleep(20 * time.Millisecond)
		w.WriteHeader(code)
		if code >= 400 {
			_, _ = io.WriteString(w, `{"error":"sku is required","requestId":"0123456789abcdef0123"}`)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *testShop) hitsOn(path string) int64 {
	if h, ok := s.hits.Load(path); ok {
		return h.(*atomic.Int64).Load()
	}
	return 0
}

func (s *testShop) spec(p domain.Probe) RunSpec {
	tmpl := func(method, path string) domain.APITemplate {
		return domain.APITemplate{ID: domain.ID(path), Protocol: domain.ProtocolREST, Method: method, Path: path}
	}
	return RunSpec{
		TargetEnv: domain.TargetEnv{BaseURL: s.URL},
		Start:     "home",
		Graph: domain.ScenarioGraph{
			Nodes: []domain.Node{{ID: "home", APITemplateID: "/"}, {ID: "cart", APITemplateID: "/cart"}, {ID: "checkout", APITemplateID: "/checkout"}, {ID: "exit"}},
			Edges: []domain.Edge{
				{From: "home", To: "cart", Weight: 0.8}, {From: "home", To: "exit", Weight: 0.2},
				{From: "cart", To: "checkout", Weight: 0.8}, {From: "cart", To: "exit", Weight: 0.2},
				{From: "checkout", To: "exit", Weight: 1},
			},
		},
		Templates: map[domain.ID]domain.APITemplate{"/": tmpl("GET", "/"), "/cart": tmpl("POST", "/cart"), "/checkout": tmpl("POST", "/checkout")},
		// Visits without long pauses, so a crowd of a few seconds reaches the end.
		Workload: &domain.WorkloadModel{
			Kind:            domain.WorkloadOpen,
			Arrival:         domain.ArrivalProfile{Shape: domain.RateRamp, StartRate: 8, PeakRate: 140, RampSeconds: 5},
			DurationSeconds: 5, ThinkTime: domain.ThinkTime{MinMs: 10, MaxMs: 40},
		},
		Probe: &p,
	}
}

// runProbe does what the answer advises: when this computer was too busy to tell, it runs the
// same thing again. before puts the server back as it was.
func runProbe(t *testing.T, spec RunSpec, before ...func()) Report {
	t.Helper()
	for try := 1; ; try++ {
		for _, f := range before {
			f()
		}
		s := NewServer(load.NewRESTAdapter(10 * time.Second))
		rep := finish(t, s, begin(t, s, spec))
		if rep.Verdict.Outcome != verdict.OutcomeUnsure || try == 3 {
			return rep
		}
	}
}

// nothingBroke reports whether a server without a fault got through a run. The servers of these
// tests are on the same computer, so they are slow when it is busy, or it can't tell.
func nothingBroke(v *verdict.Analysis) bool {
	return v.Outcome == verdict.OutcomeHeld || v.Outcome == verdict.OutcomeUnsure || onlySlow(v)
}

func onlySlow(v *verdict.Analysis) bool {
	return v.Outcome == verdict.OutcomeBroke && v.StepByID(v.Step).Symptom == verdict.SymptomSlow
}

func begin(t *testing.T, s *Server, spec RunSpec) domain.ID {
	t.Helper()
	id, err := s.CreateExperiment(spec)
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.StartRun(id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func finish(t *testing.T, s *Server, run domain.ID) Report {
	t.Helper()
	s.mu.Lock()
	rs := s.runs[run]
	s.mu.Unlock()
	select {
	case <-rs.done:
	case <-time.After(60 * time.Second):
		t.Fatal("the run did not end")
	}
	rep, _ := s.reportFor(run)
	if rep.Verdict == nil {
		t.Fatalf("no verdict; status %q reason %q", rep.Run.Status, rep.Run.KillReason)
	}
	t.Logf("%s\n%s", rep.Verdict.Text["en"].Headline, rep.Verdict.Text["en"].Why)
	return rep
}

func quick() domain.Probe { return domain.Probe{PeakRPS: 300, ReplaySeconds: 10} }

func TestProbeBlamesLoadForAnOverload(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(path string, busy int64) int {
		if path == "/checkout" && busy > 1 {
			return http.StatusServiceUnavailable
		}
		return http.StatusOK
	})
	rep := runProbe(t, shop.spec(quick()))
	v := rep.Verdict
	st := v.StepByID("checkout")
	if v.Outcome != verdict.OutcomeBroke || v.Step != "checkout" || st.Cause != verdict.CauseLoad {
		t.Fatalf("want checkout broken by load, got %q %q %+v", v.Outcome, v.Step, st)
	}
	if st.Before.Calls < soloTries || st.After.Calls == 0 || st.After.Failed > 0 {
		t.Errorf("the answer must rest on solo tries before and after, got %+v / %+v", st.Before, st.After)
	}
	// These tests run on whatever is at hand, and a busy computer makes home look slow.
	if home := v.StepByID("home"); home.State != verdict.StateOK && home.Symptom != verdict.SymptomSlow {
		t.Errorf("home is fine, got %+v", home)
	}
	if f := rep.Findings; len(f) != 1 || f[0].Category != domain.FindingBreaks || f[0].Where != "checkout" || f[0].Cause != string(verdict.CauseLoad) || f[0].RunID != rep.Run.ID {
		t.Errorf("one thing is wrong, so there is one thing to fix, got %+v", f)
	}
	if rep.Stats.Total != v.StepByID("home").Crowd.Calls+v.StepByID("cart").Crowd.Calls+st.Crowd.Calls {
		t.Errorf("the run's stats must describe the crowd only, got %d", rep.Stats.Total)
	}
}

func TestProbeCallsABugABug(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	rng := rand.New(rand.NewSource(1))
	shop := newTestShop(t, func(path string, _ int64) int {
		mu.Lock()
		defer mu.Unlock()
		if path == "/cart" && rng.Float64() < 0.15 {
			return http.StatusInternalServerError
		}
		return http.StatusOK
	})
	v := runProbe(t, shop.spec(quick())).Verdict
	if st := v.StepByID("cart"); st.Cause != verdict.CauseBug || v.Outcome != verdict.OutcomeBug {
		t.Fatalf("a failure that needs no load is a bug, got %q %+v", v.Outcome, st)
	}
}

func TestProbeFindsTheOneBrokenProductNextToABreak(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(path string, busy int64) int {
		if path == "/items/7" || path == "/checkout" && busy > 1 {
			return http.StatusInternalServerError
		}
		return http.StatusOK
	})
	spec := shop.spec(quick())
	item := domain.APITemplate{ID: "/items", Protocol: domain.ProtocolREST, Method: "GET", Path: "/items/1", Seen: make(map[string]int)}
	for i := 1; i <= 20; i++ {
		item.Seen[fmt.Sprintf("/items/%d", i)] = 5
	}
	spec.Templates["/cart"] = item
	rep := runProbe(t, spec)
	v := rep.Verdict
	if v.Outcome != verdict.OutcomeBroke || v.Step != "checkout" || v.StepByID("checkout").Cause != verdict.CauseLoad {
		t.Errorf("want checkout broken by the load, got %q %q %+v", v.Outcome, v.Step, v.StepByID("checkout"))
	}
	// On a busy computer the step may have got slow as well.
	if st := v.StepByID("cart"); !st.AlwaysFails("/items/7") || !strings.Contains(v.Text[verdict.LangEnglish].Why, "GET /items/1 has a bug") {
		t.Errorf("one item in twenty is broken for everybody, got cause %q, only %v: %+v\n%s", st.Cause, st.OnlyURLs, st, v.Text[verdict.LangEnglish].Why)
	}
}

func TestProbeStopsAtAStepNobodyCanPass(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(path string, _ int64) int {
		if path == "/cart" || path == "/login" {
			return http.StatusUnauthorized
		}
		return http.StatusOK
	})
	began := time.Now()
	v := runProbe(t, shop.spec(quick())).Verdict
	if v.Outcome != verdict.OutcomeBlocked || v.Step != "cart" || v.Fix != verdict.FixLogin {
		t.Fatalf("want blocked at cart, got %q %q", v.Outcome, v.Step)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("took %v to notice that the first visitor cannot get through", took)
	}
	// Three times is enough to see that it is not bad luck.
	if n := shop.hitsOn("/cart"); n != stuckTries {
		t.Errorf("%d requests were sent to a step that nobody can pass", n)
	}
	if f := v.StepByID("cart").Failures; len(f) != 1 || f[0].Status != 401 || f[0].Count != v.StepByID("cart").Before.Failed ||
		f[0].Answer != `{"error":"sku is required","requestId":"…"}` || f[0].URL != "/cart" || f[0].Session == "" || f[0].At.IsZero() {
		t.Errorf("what the server said is the way out of here, got %+v", f)
	}

	// The same journey without that step runs to the end.
	spec := shop.spec(quick())
	spec.Skip = []domain.ID{"cart"}
	v = runProbe(t, spec).Verdict
	if v.Outcome != verdict.OutcomeHeld || v.StepByID("cart") != nil || v.StepByID("checkout").Crowd.Calls == 0 {
		t.Errorf("skipping the step must open the way to checkout, got %q %+v", v.Outcome, v.Steps)
	}

	// A log doesn't tell the password of a login. That isn't a step for the signed in.
	spec = shop.spec(quick())
	login := spec.Templates["/cart"]
	login.Path = "/login"
	spec.Templates["/cart"] = login
	v = runProbe(t, spec).Verdict
	if why := v.Text[verdict.LangEnglish].Why; v.Outcome != verdict.OutcomeBlocked || v.Fix != verdict.FixRequest || !strings.Contains(why, "This login is sent empty") {
		t.Errorf("%s, fix %q: %s", v.Outcome, v.Fix, why)
	}
}

func TestProbeSaysWhenNobodyIsHome(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	spec := shop.spec(quick())
	shop.Close()
	began := time.Now()
	v := runProbe(t, spec).Verdict
	if v.Outcome != verdict.OutcomeUnreachable {
		t.Fatalf("want unreachable, got %q", v.Outcome)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("took %v to notice that nothing is listening", took)
	}
}

func TestProbeCallsTheCrowdOffWhenTheTargetIsDown(t *testing.T) {
	t.Parallel()
	var down atomic.Bool
	shop := newTestShop(t, func(_ string, busy int64) int {
		if busy > 1 {
			down.Store(true) // it falls over at the first crowd and stays down
		}
		if down.Load() {
			return http.StatusBadGateway
		}
		return http.StatusOK
	})
	spec := shop.spec(quick())
	spec.Workload.DurationSeconds = 30
	v := runProbe(t, spec).Verdict
	last := 0.0
	for _, l := range v.Levels {
		last = max(last, l.Second)
	}
	// Usually it is called off. It may also be over even sooner, because all is clear by then.
	if last > 20 || !v.StoppedEarly && last >= hopelessSeconds {
		t.Errorf("%.0f s of load were sent at a target that was down, stopped early: %v", last, v.StoppedEarly)
	}
	if st := v.StepByID(v.Step); st == nil || st.Cause != verdict.CauseLasting {
		t.Errorf("a target that stays down after the load is lasting damage, got %q %+v", v.Outcome, st)
	}
}

func TestAProbeThatWasStoppedDoesNotClaimToHaveHeld(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	spec := shop.spec(quick())
	spec.Workload.DurationSeconds, spec.Workload.Arrival.RampSeconds = 60, 60
	stopped := func() *verdict.Analysis {
		s := NewServer(load.NewRESTAdapter(10 * time.Second))
		run, before := begin(t, s, spec), shop.hitsOn("/")
		for wait := time.Now().Add(40 * time.Second); shop.hitsOn("/") < before+60; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(wait) {
				t.Fatal("no crowd came")
			}
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://localhost/runs/"+string(run)+"/kill", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("kill: %d %s", rec.Code, rec.Body)
		}
		return finish(t, s, run).Verdict
	}
	v := stopped()
	// Too busy to tell, as for runProbe: nothing gets slow in this shop.
	for try := 1; (v.Outcome == verdict.OutcomeUnsure || onlySlow(v)) && try < 3; try++ {
		v = stopped()
	}
	if text := v.Text["en"]; v.Outcome != verdict.OutcomeStopped || !strings.HasPrefix(text.Headline, "Stopped early. Nothing had broken up to ") {
		t.Errorf("stopped on its way up, but the result is %q: %s", v.Outcome, text.Headline)
	}
}

// TestNobodyRecoversWithoutAnAnswer: after the crowd the server only took requests and never
// answered one. Somebody stopped the run, the visitor who was still waiting had nothing to
// complain about, and the answer said that it took about 5 seconds to recover.
func TestNobodyRecoversWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	var busy atomic.Int64
	var hangs atomic.Bool
	shop := testShop{Server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hangs.Load() {
			<-r.Context().Done()
			return
		}
		n := busy.Add(1)
		defer busy.Add(-1)
		if r.URL.Path == "/checkout" {
			if time.Sleep(20 * time.Millisecond); n > 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		}
	}))}
	t.Cleanup(shop.Close)
	s := NewServer(load.NewRESTAdapter(10 * time.Second))
	run := begin(t, s, shop.spec(quick()))
	s.mu.Lock()
	rs := s.runs[run]
	s.mu.Unlock()
	for rs.live.snapshot().Phase != phaseRecover {
		select {
		case <-rs.done:
			t.Skip("this computer was too busy to send a crowd that breaks anything")
		case <-time.After(5 * time.Millisecond):
		}
	}
	hangs.Store(true)
	time.Sleep(recoverPause + 300*time.Millisecond) // by now somebody waits for an answer
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://localhost/runs/"+string(run)+"/kill", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("kill: %d %s", rec.Code, rec.Body)
	}
	if v := finish(t, s, run).Verdict; v.RecoveredIn != 0 {
		t.Errorf("nothing was answered since the crowd left, but it recovered in %.1f s", v.RecoveredIn)
	}
}

func TestTheLoneVisitorIsNoCrowd(t *testing.T) {
	t.Parallel()
	// The target serves 20 requests/s, and three more in a pinch. A lone visitor who
	// asks again the moment the answer is there gets beyond that, and everything would
	// look like a bug.
	const perSecond, burst = 20, 3
	var mu sync.Mutex
	left, last := float64(burst), time.Now()
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		left, last = min(burst, left+perSecond*now.Sub(last).Seconds()), now
		if left < 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		left--
	}))
	t.Cleanup(busy.Close)
	shop := testShop{Server: busy}
	v := runProbe(t, shop.spec(domain.Probe{PeakRPS: 50, ReplaySeconds: 10})).Verdict
	if st := v.StepByID(v.Step); v.Outcome != verdict.OutcomeBroke || st.Cause != verdict.CauseLoad {
		t.Errorf("one visitor at a time gets through and a crowd does not, so it is the load; got %q %+v", v.Outcome, st)
	}
}

// phases follows a run and lists the phases it goes through.
func phases(s *Server, run domain.ID) []string {
	s.mu.Lock()
	rs := s.runs[run]
	s.mu.Unlock()
	var seen []string
	for {
		if p := rs.live.snapshot().Phase; p != "" && (len(seen) == 0 || seen[len(seen)-1] != p) {
			seen = append(seen, p)
		}
		select {
		case <-rs.done:
			return seen
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestTheLoadIsHeldAtTheTopWhileThatTellsSomething(t *testing.T) {
	t.Parallel()
	play := func(climb, hold int, answer func(string, int64) int) ([]string, verdict.Analysis) {
		spec := newTestShop(t, answer).spec(quick())
		spec.Workload.Arrival.RampSeconds, spec.Workload.DurationSeconds = climb, climb+hold
		s := NewServer(load.NewRESTAdapter(10 * time.Second))
		run := begin(t, s, spec)
		went := phases(s, run)
		return went, *finish(t, s, run).Verdict
	}
	t.Run("nothing broke", func(t *testing.T) {
		t.Parallel()
		went, v := play(2, 3, func(string, int64) int { return http.StatusOK })
		if !slices.Contains(went, phaseHold) || slices.Index(went, phaseHold) != slices.Index(went, "crowd")+1 {
			t.Errorf("went through %v, want the crowd to be held at the top", went)
		}
		last := 0.0
		for _, l := range v.Levels {
			last = max(last, l.Second)
		}
		if last > 2 {
			t.Errorf("the levels describe the climb, but one is at second %.1f of a climb of 2", last)
		}
	})
	t.Run("broken for long", func(t *testing.T) {
		t.Parallel()
		began := time.Now()
		went, v := play(9, 60, func(path string, busy int64) int {
			if path == "/cart" && busy > 1 {
				return http.StatusServiceUnavailable
			}
			return http.StatusOK
		})
		if v.Outcome != verdict.OutcomeBroke || slices.Contains(went, phaseHold) && time.Since(began) > 50*time.Second {
			t.Errorf("went through %v in %v with %q, although it was clear long before the top", went, time.Since(began), v.Outcome)
		}
		if v.StoppedEarly {
			t.Error("the climb was finished, so nothing was called off early")
		}
	})
}

// TestTheLoadStaysUntilTheTroubleIsClear: the server stands still just before the load is
// to end. Whether that passes shows only if the load stays a little longer.
func TestTheLoadStaysUntilTheTroubleIsClear(t *testing.T) {
	t.Parallel()
	const climb, hold, pause = 2, 6, 2500 * time.Millisecond
	var crowd atomic.Int64 // when it came, in nanoseconds
	shop := newTestShop(t, func(_ string, _ int64) int {
		if in := time.Since(time.Unix(0, crowd.Load())); in > (climb+hold)*time.Second-1500*time.Millisecond && in < (climb+hold)*time.Second-1500*time.Millisecond+pause {
			return http.StatusServiceUnavailable
		}
		return http.StatusOK
	})
	spec := shop.spec(quick())
	spec.Workload.Arrival.RampSeconds, spec.Workload.DurationSeconds = climb, climb+hold
	var v *verdict.Analysis
	longest := 0.0
	// A computer that is too busy to time anything can't tell, which is no break either.
	passed := func() bool {
		return v.Outcome == verdict.OutcomeUnsure || v.Outcome == verdict.OutcomeHeld && strings.Contains(v.Text["en"].Why, "and then coped with the same load")
	}
	// When this computer is busy, the pause and the load may miss each other.
	for try := 1; try == 1 || !passed() && try <= 3; try++ {
		crowd.Store(0)
		longest = 0
		s := NewServer(load.NewRESTAdapter(10 * time.Second))
		run := begin(t, s, spec)
		s.mu.Lock()
		rs := s.runs[run]
		s.mu.Unlock()
		for stop := false; !stop; {
			switch l := rs.live.snapshot(); l.Phase {
			case string(verdict.Crowd):
				crowd.CompareAndSwap(0, time.Now().UnixNano())
			case phaseHold:
				longest = max(longest, l.Planned)
			}
			select {
			case <-rs.done:
				stop = true
			case <-time.After(5 * time.Millisecond):
			}
		}
		v = finish(t, s, run).Verdict
	}
	if !passed() {
		t.Errorf("a pause of %v is no break, but the result is %q: %s", pause, v.Outcome, v.Text["en"].Why)
	}
	if want := (hold*time.Second + moreHold).Seconds(); longest != want {
		t.Errorf("whoever watches was told that this takes %v s at the most, want %v", longest, want)
	}
}

// TestTheWrongServer: a server that sends its one page for every address is not the one
// that does the work, and there is no point in putting load on it.
func TestTheWrongServer(t *testing.T) {
	t.Parallel()
	page := "<!doctype html><html><body><div id=root></div></body></html>"
	var hits atomic.Int64
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_, _ = io.WriteString(w, page)
	}))
	t.Cleanup(app.Close)
	spec := (&testShop{Server: app}).spec(quick())
	for id, tmpl := range spec.Templates {
		if id == "/cart" {
			tmpl.Method = http.MethodGet
			spec.Templates[id] = tmpl
		}
	}
	v := runProbe(t, spec).Verdict
	if v.Outcome != verdict.OutcomeBlocked || v.Fix != verdict.FixAddress || hits.Load() > 100 {
		t.Errorf("%q, fix %q, after %d requests", v.Outcome, v.Fix, hits.Load())
	}
}

func TestSamePage(t *testing.T) {
	const page, other = "<!doctype html><p>app", "<!doctype html><p>shop"
	saw := func(o obs.RequestObservation, body string) func(*samePage) {
		return func(s *samePage) { s.saw(o, []byte(body)) }
	}
	at := func(step, url string, status int) obs.RequestObservation {
		return obs.RequestObservation{APIID: domain.ID(step), URL: url, StatusCode: status}
	}
	for name, c := range map[string]struct {
		answers []func(*samePage)
		want    bool
	}{
		"one page for all":      {[]func(*samePage){saw(at("a", "/", 200), page), saw(at("b", "/cart", 200), page), saw(at("a", "/", 200), page)}, true},
		"different pages":       {[]func(*samePage){saw(at("a", "/", 200), page), saw(at("b", "/cart", 200), other)}, false},
		"only one step":         {[]func(*samePage){saw(at("a", "/items/1", 200), page), saw(at("a", "/items/2", 200), page)}, false},
		"only one address":      {[]func(*samePage){saw(at("a", "/", 200), page), saw(at("b", "/?tab=2", 200), page)}, false},
		"the same JSON":         {[]func(*samePage){saw(at("a", "/a", 200), "{}"), saw(at("b", "/b", 200), "{}")}, false},
		"nothing at all":        {[]func(*samePage){saw(at("a", "/a", 204), ""), saw(at("b", "/b", 204), "")}, false},
		"one of them is an API": {[]func(*samePage){saw(at("a", "/", 200), page), saw(at("b", "/b", 200), page), saw(at("c", "/api", 200), `{"items":[]}`)}, false},
		"one of them fails":     {[]func(*samePage){saw(at("a", "/", 200), page), saw(at("b", "/b", 200), page), saw(at("c", "/c", 500), page)}, false},
	} {
		var s samePage
		for _, a := range c.answers {
			a(&s)
		}
		if got := s.everywhere(); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// withHeader has the visitors sign in with a header. login is the body of the step that
// hands out the token, "" if there is none.
func withHeader(spec RunSpec, header, login string) RunSpec {
	spec.Templates = maps.Clone(spec.Templates)
	spec.Templates["/cart"] = domain.APITemplate{Method: "POST", Path: "/cart", Headers: map[string]string{"Authorization": header}}
	if login != "" {
		spec.Templates["/"] = domain.APITemplate{Method: "POST", Path: "/", PayloadTemplate: login, Extract: map[string]string{"token": "token"}}
	}
	return spec
}

func TestSignedIn(t *testing.T) {
	with := func(change func(*RunSpec)) RunSpec {
		spec := (&testShop{Server: &httptest.Server{}}).spec(quick())
		change(&spec)
		return spec
	}
	header := func(name string) RunSpec {
		return with(func(s *RunSpec) {
			s.Templates["/cart"] = domain.APITemplate{Method: "POST", Path: "/cart", Headers: map[string]string{name: "x"}}
		})
	}
	sends := func(header, login string) RunSpec { return withHeader(with(func(*RunSpec) {}), header, login) }
	for name, c := range map[string]struct {
		spec RunSpec
		want bool
	}{
		"nothing":            {with(func(*RunSpec) {}), false},
		"a language":         {header("Accept-Language"), false},
		"a token":            {header("authorization"), true},
		"a cookie":           {header("Cookie"), true},
		"a token of nobody":  {sends("Bearer {{.token}}", ""), false},
		"a token of a login": {sends("Bearer {{.token}}", `{"user":"kim"}`), true},
		"accounts":           {with(func(s *RunSpec) { s.CredentialPool = signupPool(true) }), true},
		"users with a token": {with(func(s *RunSpec) { s.Users = []load.VirtualUser{{Cred: domain.Credential{Secret: "t"}}} }), true},
	} {
		if got := signedIn(c.spec); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestLogins(t *testing.T) {
	plain := (&testShop{Server: &httptest.Server{}}).spec(quick())
	pool := func(strategy domain.CredentialStrategy, scope domain.LoginScope, entries int) RunSpec {
		spec := withLogin(plain, scope)
		spec.CredentialPool.Strategy, spec.CredentialPool.Entries = strategy, make([]domain.Credential, entries)
		return spec
	}
	perUser := pool(domain.CredLogin, domain.LoginPerUser, 0)
	login := perUser.LoginFlow.Templates["tlogin"]
	login.PayloadTemplate = `{"user":"load-{{.userIndex}}"}`
	perUser.LoginFlow.Templates["tlogin"] = login
	header := (&testShop{Server: &httptest.Server{}}).spec(quick())
	header.Templates["/cart"] = domain.APITemplate{Method: "POST", Path: "/cart", Headers: map[string]string{"Cookie": "sid=1"}}
	// The server sends a cookie, and nothing in the journey shows it.
	first := func(body string) RunSpec {
		spec := (&testShop{Server: &httptest.Server{}}).spec(quick())
		spec.Templates["/"] = domain.APITemplate{Method: "POST", Path: "/", PayloadTemplate: body}
		return spec
	}
	guest := withHeader(plain, "Bearer {{.token}}", "x")
	guest.Templates["/"] = domain.APITemplate{Method: "POST", Path: "/", Extract: map[string]string{"token": "token"}}
	withKey := first(`{"email":"{{.visitor}}@example.com","password":"pw"}`)
	withKey.Templates["/cart"] = domain.APITemplate{Method: "POST", Path: "/cart", Headers: map[string]string{"X-Api-Key": "of the app"}}
	without := first(`{"email":"kim@example.com","password":"pw"}`)
	without.Skip, without.TargetEnv.BaseURL = []domain.ID{"home"}, "http://shop"
	without, err := without.Ready()
	if err != nil {
		t.Fatal(err)
	}
	renewed := func(login string) RunSpec {
		spec := withHeader(plain, "Bearer {{.token}}", login)
		spec.Templates["/checkout"] = domain.APITemplate{Method: "POST", Path: "/checkout", PayloadTemplate: `{"refresh":"{{.refresh}}"}`, Extract: map[string]string{" token ": "token"}}
		return spec
	}
	for _, c := range []struct {
		name string
		spec RunSpec
		want int
	}{
		{"nobody signs in", plain, 0},
		{"with a token that nobody hands out", withHeader(plain, "Bearer {{.token}}", ""), 0},
		{"with a key of their own", withHeader(plain, "key-{{.userIndex}}", ""), 0},
		{"at a step, all as kim", withHeader(plain, "Bearer {{.token}}", `{"user":"kim"}`), 1},
		{"at a step, each as somebody else", withHeader(plain, "Bearer {{.token}}", `{"user":"{{.visitor}}"}`), 0},
		{"a cookie that all of them send", header, 1},
		{"at a step, all as kim, by cookie", first(`{"email":"kim@example.com","password":"pw"}`), 1},
		{"the same as a form", first(`email=kim%40example.com&password=pw`), 1},
		{"at a step, each with a name of their own", first(`{"email":"{{.visitor}}@example.com","password":"pw"}`), 0},
		{"that step is left out", without, 0},
		{"each with a name of their own, and all with the key of the app", withKey, 0},
		{"an address that is no login", first(`{"email":"kim@example.com","seats":2}`), 0},
		{"as a guest", guest, 0},
		{"all as kim, and it is renewed later", renewed(`{"user":"kim","password":"pw"}`), 1},
		{"each as somebody else, and it is renewed later", renewed(`{"user":"{{.visitor}}","password":"pw"}`), 0},
		{"a list", pool(domain.CredPool, "", 7), 7},
		{"one login for everybody", pool(domain.CredLogin, domain.LoginShared, 0), 1},
		{"everybody signs in as kim", pool(domain.CredLogin, domain.LoginPerUser, 0), 1},
		{"with a list of accounts", pool(domain.CredLogin, domain.LoginPerUser, 3), 3},
		{"everybody has a name of their own", perUser, 0},
		{"everybody signs up", pool(domain.CredBootstrapSignup, "", 0), 0},
	} {
		for range 20 { // the order of a map is another one each time
			if got := logins(c.spec); got != c.want {
				t.Errorf("%s: %d logins, want %d", c.name, got, c.want)
				break
			}
		}
	}
}

// TestNobodyGetsPastAnEmptyStock: by the end the stock is gone, and the cart turns everybody
// away. The checkout behind it gave way to the crowd and works for whoever comes alone. It was
// said not to have recovered, because nobody got there in order any more.
func TestNobodyGetsPastAnEmptyStock(t *testing.T) {
	t.Parallel()
	var sold atomic.Int64
	shop := newTestShop(t, func(path string, busy int64) int {
		switch {
		case path == "/cart" && sold.Add(1) > 200:
			return http.StatusConflict
		case path == "/checkout" && busy > 1:
			return http.StatusServiceUnavailable
		}
		return http.StatusOK
	})
	v := runProbe(t, shop.spec(quick()), func() { sold.Store(0) }).Verdict
	if st := v.StepByID("checkout"); v.Step != "checkout" || st.Cause != verdict.CauseLoad || v.RecoveredIn == 0 {
		t.Errorf("the load broke the checkout, and it works again, but it is %q at %q, back after %v s: %+v", st.Cause, v.Step, v.RecoveredIn, st)
	}
}

// TestArrivals: the advice says how many logins the load takes. Too few would be no help.
func TestArrivals(t *testing.T) {
	for _, c := range []struct {
		shape      domain.RateShape
		up, length int
		from, to   float64
		want       int // the average, and twice its square root for good luck
	}{
		{domain.RateRamp, 5, 5, 8, 140, 409},
		{domain.RateRamp, 40, 60, 0, 10, 440},
		{domain.RateRamp, 40, 80, 1, 5, 356},
		{domain.RateConstant, 0, 30, 0, 4, 142},
	} {
		got := arrivals(&domain.WorkloadModel{
			Kind: domain.WorkloadOpen, DurationSeconds: c.length,
			Arrival: domain.ArrivalProfile{Shape: c.shape, StartRate: c.from, PeakRate: c.to, RampSeconds: c.up},
		})
		if got != c.want {
			t.Errorf("%+v: %d come", c, got)
		}
	}
}

// TestAFaultThatOnlyNewVisitorsMeet: whoever puts something in the cart for the first time
// fails one time in three, however busy the shop is. Sending the same visitors once more
// showed nothing, and the load was blamed.
func TestAFaultThatOnlyNewVisitorsMeet(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	var mu sync.Mutex
	visits := make(map[string]int)
	next := shop.Config.Handler
	shop.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cart" {
			next.ServeHTTP(w, r)
			return
		}
		name, _ := io.ReadAll(r.Body)
		mu.Lock()
		visits[string(name)]++
		// The lone visitors before the crowd are lucky, after them it is every third.
		unlucky := visits[string(name)] == 1 && len(visits) > soloTries && len(visits)%3 == 0
		mu.Unlock()
		if unlucky {
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	spec := shop.spec(quick())
	cart := spec.Templates["/cart"]
	cart.PayloadTemplate = "{{.visitor}}"
	spec.Templates["/cart"] = cart
	v := runProbe(t, spec).Verdict
	if st := v.StepByID("cart"); st.Cause != verdict.CauseBug {
		t.Errorf("it takes a new visitor and no load, but the cause is %q: %+v", st.Cause, st)
	}
	for name, n := range visits {
		if n > 1 {
			t.Errorf("%q came %d times, so nobody could tell a new visitor from an old one", name, n)
			break
		}
	}
}

// TestAMessStaysWithItsAccount: a cart that failed in the crowd is locked for good. Whoever comes
// again with that account finds it locked, and somebody else on the same walk doesn't. The two
// were taken for the same person, and then half of those who came again were fine.
func TestAMessStaysWithItsAccount(t *testing.T) {
	t.Parallel()
	var locked sync.Map
	var mu sync.Mutex
	var came []time.Time
	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	next := shop.Config.Handler
	shop.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cart" {
			next.ServeHTTP(w, r)
			return
		}
		account := r.Header.Get("Authorization")
		// How many come in half a second doesn't depend on how busy this computer is.
		mu.Lock()
		came = append(came, time.Now())
		came = slices.DeleteFunc(came, func(at time.Time) bool { return time.Since(at) > 500*time.Millisecond })
		if len(came) > 25 {
			locked.Store(account, true)
		}
		mu.Unlock()
		if _, is := locked.Load(account); is {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
	spec := withHeader(shop.spec(quick()), "Bearer {{.token}}", "")
	spec.CredentialPool = &domain.CredentialPool{ID: "p", Strategy: domain.CredPool}
	for i := range 1500 {
		spec.CredentialPool.Entries = append(spec.CredentialPool.Entries, domain.Credential{Subject: fmt.Sprint("kim-", i), Secret: fmt.Sprint("t-", i)})
	}
	v := runProbe(t, spec, locked.Clear).Verdict
	if st := v.StepByID("cart"); v.Outcome != verdict.OutcomeBroke || st.Cause != verdict.CauseLasting {
		t.Errorf("their carts stay locked, but it is %s, %q: %+v", v.Outcome, st.Cause, st)
	}
}

// TestWhoComesAlone: they walk like somebody of the crowd, but only with the same account it is
// that person. The analysis and the question that is open have to know that.
func TestWhoComesAlone(t *testing.T) {
	t.Parallel()
	p := probeAlone(t, "/?email=kim@example.com")
	p.first, p.taken, p.latest, p.logins, p.lone["before"] = 5, 40, 500, 3, 1
	for ok := true; ok; p.latest++ { // the next one won't get there
		_, ok = p.until(visit{arrival: p.latest + 2}, "checkout")
	}
	var v visit
	for ok := false; !ok; {
		v.arrival++
		v.account = p.first + int(v.arrival-1)
		v, ok = p.until(v, "checkout")
	}
	for _, c := range []struct {
		who     verdict.Comer
		account int
		visitor int64
	}{{verdict.SameVisitor, v.account, v.arrival}, {verdict.SameVisit, 40, 0}, {verdict.SomebodyElse, 41, 0}} {
		comes := p.comer(v, c.who, "checkout")
		if comes.account != c.account || (comes.arrival == v.arrival) != (c.who != verdict.SomebodyElse) || comes.arrival != v.arrival && comes.arrival <= 500 {
			t.Errorf("%d: number %d with account %d, given number %d with %d", c.who, comes.arrival, comes.account, v.arrival, v.account)
		}
		var saw []verdict.Request
		if err := p.walk(context.Background(), comes, verdict.Replay, func(r verdict.Request) { saw = append(saw, r) }); err != nil {
			t.Fatal(err)
		}
		if len(saw) == 0 || saw[len(saw)-1].Step != "checkout" {
			t.Fatalf("%d: they didn't get there: %+v", c.who, saw)
		}
		in := p.input().Requests
		if in = in[len(in)-len(saw):]; !slices.Equal(in, saw) {
			t.Errorf("%d: the question gets to know\n%+v\nand the analysis\n%+v", c.who, saw, in)
		}
		for _, r := range saw {
			if r.Visitor != c.visitor || r.Login != c.account%3+1 || strings.Contains(r.URL, "kim@") {
				t.Errorf("%d: visitor %d with login %d at %s", c.who, r.Visitor, r.Login, r.URL)
			}
		}
	}
	for session, want := range map[string][2]int64{"in the crowd": {7, 3}, "before": {0, 2}} {
		if r := p.whose(verdict.Request{Session: session, Visitor: 7}); r.Visitor != want[0] || int64(r.Login) != want[1] {
			t.Errorf("%s: visitor %d with login %d", session, r.Visitor, r.Login)
		}
	}
	if p.logins = 0; p.whose(verdict.Request{Visitor: 7}).Login != 0 {
		t.Error("everybody has a login of their own")
	}
}

// probeAlone is a run at a healthy shop of which nothing has been sent yet.
func probeAlone(t *testing.T, home string) *probeRun {
	t.Helper()
	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	spec := shop.spec(quick())
	first := spec.Templates["/"]
	first.Path = home
	spec.Templates["/"] = first
	spec, err := spec.Ready()
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(load.NewRESTAdapter(10 * time.Second))
	rs := &runState{live: newLiveView(time.Now), collector: obs.NewCollector(), guard: newGuardFor(t, spec)}
	return &probeRun{
		s: s, rs: rs, spec: spec, plan: *spec.Probe, agg: obs.NewAggregator(),
		visitors: s.visitorOptions(rs, spec, nil, nil), solo: s.soloRunner(rs, spec), lone: make(map[string]int),
	}
}

// TestEveryOtherOneIsNew: after the crowd those come again who had trouble, and in between somebody
// who hasn't been there yet.
func TestEveryOtherOneIsNew(t *testing.T) {
	t.Parallel()
	const crowd = 80
	p, at := probeAlone(t, "/"), time.Now().Add(-time.Minute)
	p.crowdSent, p.first = true, 5
	for i := range int64(crowd) {
		v, _ := p.visit(i+1, nil)
		for _, step := range v.steps {
			o := obs.RequestObservation{Phase: string(verdict.Crowd), SessionID: fmt.Sprint("c", i), UserIndex: i + 1, APIID: step, TS: at.Add(time.Duration(i) * 100 * time.Millisecond), LatencyMs: 5, StatusCode: 200}
			if step == "cart" && i > crowd/2 {
				o.StatusCode = 503
			}
			p.agg.Add(o)
		}
	}
	p.replay(context.Background())
	again, fresh := 0, make(map[int]bool)
	for _, account := range p.lone {
		if account < p.first+crowd {
			again++
		} else {
			fresh[account] = true
		}
	}
	if n := len(fresh); again < 3 || n < again-1 || again+n != len(p.lone) {
		t.Errorf("%d came again and %d were new, %v", again, len(fresh), p.lone)
	}
}

func TestOurOwnStandstillsReachTheVerdict(t *testing.T) {
	t.Parallel()
	t0 := time.Now()
	var w stallWatch
	w.woke(t0, t0.Add(stallLeast-time.Millisecond)) // what any computer does
	w.woke(t0, t0.Add(300*time.Millisecond))
	if got := w.seen(); len(got) != 1 || got[0] != (verdict.Stall{From: t0, For: 300 * time.Millisecond}) {
		t.Fatalf("got %v, want the one standstill of 300 ms", got)
	}

	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	s := NewServer(load.NewRESTAdapter(10 * time.Second))
	run := begin(t, s, shop.spec(quick()))
	s.mu.Lock()
	rs := s.runs[run]
	s.mu.Unlock()
	rs.stalls.woke(t0, t0.Add(1500*time.Millisecond))
	if v := finish(t, s, run).Verdict; v.Stood == nil || v.Stood.Seconds < 1.5 {
		t.Errorf("this computer stood still, but the result says %+v", v.Stood)
	}
}

// TestWhatTheVerdictIsTold about the journey and the limits of a run.
func TestWhatTheVerdictIsTold(t *testing.T) {
	shop := testShop{Server: &httptest.Server{URL: "http://shop"}}
	told := func(path, body string) verdict.StepInfo {
		spec := shop.spec(domain.Probe{PeakRPS: 60})
		first := spec.Templates["/"]
		first.Extract = map[string]string{"basket": "id"}
		spec.Templates["/"] = first
		spec.Templates["/cart"] = domain.APITemplate{ID: "/cart", Method: http.MethodPost, Path: path, PayloadTemplate: body}
		in := verdictInput(spec, nil, nil)
		return in.Steps[slices.IndexFunc(in.Steps, func(s verdict.StepInfo) bool { return s.ID == "cart" })]
	}
	for _, c := range []struct {
		path, body  string
		same, fresh bool
	}{
		{"/cart", `{"sku":1}`, true, false},
		{"/cart", `{"sku":1,"email":"{{.visitor}}@example.com"}`, false, true},
		{"/cart", `{"sku":1,"key":"{{uuid}}"}`, false, true},
		{"/cart", `{"sku":1,"key":"{{ printf "%.8s" uuid }}"}`, false, true},
		{"/cart", `{"sku":1,"uuid":"0b5c"}`, true, false},
		{"/cart", `{"sku":1,"key":"{{.uuid}}"}`, false, false}, // a value that has this name
		{"/cart", `{"sku":1,"basket":"{{ .basket }}"}`, false, true},
		{"/cart/{{.basket}}", `{"sku":1}`, true, false},
		{"/cart/{{.visitor}}", `{"sku":1}`, false, false},
		{"/cart", "", false, false}, // it is empty, which is another thing to say
	} {
		if s := told(c.path, c.body); s.Same != c.same || s.Fresh != c.fresh || !s.Writes {
			t.Errorf("%s with %q: %+v", c.path, c.body, s)
		}
	}

	// The limit is that of the whole run, however many machines send it.
	for _, machines := range []int{0, 1, 3} {
		for _, probe := range []bool{true, false} {
			spec := shop.spec(domain.Probe{PeakRPS: 60})
			if !probe {
				spec.Probe = nil
			}
			for i := range machines {
				spec.Workers = append(spec.Workers, fmt.Sprintf("10.0.0.%d:9090", i+1))
			}
			ready, err := spec.Ready()
			if err != nil {
				t.Fatal(err)
			}
			want := 90 // half as much again as the peak
			if !probe {
				want = 10_000 * max(1, machines)
			}
			in := verdictInput(ready, nil, nil)
			if in.MostRPS != want || in.ByMachine == probe {
				t.Errorf("%d machines, probe %v: %d requests/s, by machine %v; want %d", machines, probe, in.MostRPS, in.ByMachine, want)
			}
			// Whoever compares two results has to know whether they were to be pushed alike.
			if got := verdict.Analyze(in).Asked; probe && got != 60 || !probe && got != 0 {
				t.Errorf("probe %v: it says that %v requests/s were asked for", probe, got)
			}
		}
	}
}

// TestRedirectsAreRequests: a server that sent every visitor on got twice the load that the
// answer spoke of, and more than the limit in its busiest second.
func TestRedirectsAreRequests(t *testing.T) {
	t.Parallel()
	const peak = 60
	var mu sync.Mutex
	var came []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		came = append(came, time.Now())
		mu.Unlock()
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/home", http.StatusFound)
		}
	}))
	t.Cleanup(srv.Close)
	shop := testShop{Server: srv}
	const busy = 5 // steps/s in the busiest minute
	spec := shop.spec(domain.Probe{PeakRPS: peak, BusiestRPS: busy, CrowdSeconds: 6, HoldSeconds: 4, ReplaySeconds: 5})
	spec.Workload = nil
	var v *verdict.Analysis
	// When this computer stands still, everything that was sent meanwhile comes at once.
	for try := 1; try == 1 || v.Stood != nil && try <= 3; try++ {
		mu.Lock()
		came = nil
		mu.Unlock()
		v = runProbe(t, spec).Verdict
	}
	// The busiest four seconds, as the server saw them. runProbe may have run it twice.
	mu.Lock()
	defer mu.Unlock()
	busiest, second := 0, 0
	for i, j, k := 0, 0, 0; i < len(came); i++ {
		for ; came[i].Sub(came[j]) >= 4*time.Second; j++ {
		}
		for ; came[i].Sub(came[k]) >= 900*time.Millisecond; k++ {
		}
		busiest, second = max(busiest, i-j+1), max(second, i-k+1)
	}
	got := float64(busiest) / 4
	if v.Peak.RPS < 0.8*got || v.Peak.RPS > 1.15*got {
		t.Errorf("the server got %.0f requests/s, but the answer says %.0f", got, v.Peak.RPS)
	}
	if got > 1.3*peak || got < 0.7*peak {
		t.Errorf("the server got %.0f requests/s, and %d were asked for", got, peak)
	}
	if second > peak*3/2 && v.Stood == nil {
		t.Errorf("%d requests came in one second, with a limit of %d", second, peak*3/2)
	}
	// Nobody is another visitor for it, and a log has no redirects in its busiest minute.
	if steps := v.Peak.Multiple * busy; steps > 0.85*v.Peak.RPS || steps < 0.5*v.Peak.RPS {
		t.Errorf("%.0f steps/s made %.0f requests/s, with one redirect for every visit", steps, v.Peak.RPS)
	}
	if v.Outcome == verdict.OutcomeHeld && !strings.Contains(v.Text["en"].Why, "only followed a redirect") {
		t.Errorf("fewer visitors came than without redirects, and nobody says so: %s", v.Text["en"].Why)
	}
	if v.Outcome == verdict.OutcomeHeld && strings.Contains(strings.Join(v.Text["en"].Next, " "), "own limit") {
		t.Errorf("nothing held it back: %v", v.Text["en"].Next)
	}
}

func TestProbeAdmitsItsOwnCap(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	spec := shop.spec(quick())
	spec.TargetEnv.RateCap = domain.RateCap{MaxRPS: 20, MaxConcurrency: 500}
	rep := runProbe(t, spec)
	v := rep.Verdict
	if took := rep.Run.EndedAt.Sub(rep.Run.StartedAt); took > 30*time.Second {
		t.Errorf("visitors queued for our own cap: that took %v; without a queue it is 8 s, or 20 if this computer is busy, and with one 40", took)
	}
	if v.Capped || !strings.Contains(v.Text["en"].Next[0], "own limit of 20 requests/s held the load back, so the server may take more. To go further, ask for more") {
		t.Errorf("held back by our own cap, but the result says %+v", v.Text["en"])
	}
}

func TestProbeOfASelfSignedTarget(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(string, int64) int { return http.StatusOK })
	secure := httptest.NewUnstartedServer(shop.Config.Handler)
	secure.Config.ErrorLog = log.New(io.Discard, "", 0) // it complains about the refused handshakes
	secure.StartTLS()
	t.Cleanup(secure.Close)

	spec := shop.spec(domain.Probe{PeakRPS: 60})
	spec.TargetEnv.BaseURL = secure.URL
	spec.Workload.DurationSeconds, spec.Workload.Arrival.RampSeconds = 2, 2
	v := runProbe(t, spec).Verdict
	if v.Outcome != verdict.OutcomeUnreachable || !strings.Contains(v.Text["en"].Why, "certificate") {
		t.Errorf("without consent: %q, %q", v.Outcome, v.Text["en"].Why)
	}
	spec.TargetEnv.SkipTLSVerify = true
	// Two seconds of load may be over before a busy computer has caught its breath.
	if v = runProbe(t, spec).Verdict; !nothingBroke(v) {
		t.Errorf("with consent: %q, %q", v.Outcome, v.Text["en"].Why)
	}
}
