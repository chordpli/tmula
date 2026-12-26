package api

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/verdict"
)

func TestLiveViewTellsWhatIsHappeningNow(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	v := newLiveView(func() time.Time { return now })
	v.describe(domain.Probe{BusiestRPS: 5, VisitSeconds: 60}, 4)
	v.enter(string(verdict.Alone), 10*time.Second)
	v.saw(load.StepEvent{To: "cart", OK: false, LatencyMs: 9})
	v.enter(string(verdict.Crowd), 60*time.Second)
	for i := 0; i < 100; i++ { // ten requests a second for ten seconds, failing in the last three
		now = now.Add(100 * time.Millisecond)
		v.saw(load.StepEvent{To: "cart", OK: i < 70, LatencyMs: float64(i)})
	}
	v.saw(load.StepEvent{To: "exit", Terminal: true})
	v.judged(verdict.Analysis{
		Step: "cart", Levels: []verdict.Load{{RPS: 10}},
		Steps: []verdict.Step{{ID: "cart", State: verdict.StateBroken, Symptom: verdict.SymptomErrors, Cause: verdict.CauseLoad,
			BrokeAt: &verdict.Load{RPS: 10}, Levels: []verdict.Level{{Calls: 100, Failed: 30}}}},
	})

	l := v.snapshot()
	if l.Phase != "crowd" || l.Elapsed != 10 || l.Planned != 60 || len(l.Steps) != 1 {
		t.Fatalf("got %+v", l)
	}
	cart := l.Steps["cart"]
	if cart.Calls != 100 || cart.Failed != 30 {
		t.Errorf("%d of %d failed, want 30 of 100: the lone visitor before is another matter", cart.Failed, cart.Calls)
	}
	if cart.Now.RPS < 9 || cart.Now.RPS > 11 || cart.Now.FailShare < 0.9 {
		t.Errorf("right now it gets ten a second and nearly all fail, got %+v", cart.Now)
	}
	// 10 requests/s are twice the busiest minute; at 4 requests in a visit of a minute
	// they come from 150 people.
	if l.Load.Multiple < 1.8 || l.Load.Multiple > 2.2 || l.Load.People < 135 || l.Load.People > 165 {
		t.Errorf("load in words: %+v", l.Load)
	}
	if l.Broke == nil || l.Broke.Step != "cart" || cart.State != verdict.StateBroken || cart.Cause != verdict.CauseLoad || len(cart.Levels) != 1 || len(l.Levels) != 1 {
		t.Errorf("the analysis so far did not come through: %+v, broke %+v", cart, l.Broke)
	}
}

func TestLiveViewWaitsUntilItIsClearlyTheLoad(t *testing.T) {
	v := newLiveView(time.Now)
	v.enter(string(verdict.Crowd), 40*time.Second)
	broken := func(cause verdict.Cause) verdict.Analysis {
		return verdict.Analysis{Step: "cart", Steps: []verdict.Step{{ID: "cart", State: verdict.StateBroken, Cause: cause, BrokeAt: &verdict.Load{RPS: 10}}}}
	}
	// One product that fails for everybody looks like a break in the first seconds.
	if v.judged(broken(verdict.CauseUnclear)); v.snapshot().Broke != nil {
		t.Error("announced a break before anybody knows whether the load did it")
	}
	if v.judged(broken(verdict.CauseLoad)); v.snapshot().Broke == nil {
		t.Error("kept a proven break to itself")
	}
	// The queue is short for a moment, and the answers are fine again.
	calm := verdict.Analysis{Steps: []verdict.Step{{ID: "cart", State: verdict.StateFailing}}}
	if v.judged(calm); v.snapshot().Broke == nil {
		t.Error("took back what it had announced, only to announce it again a moment later")
	}
	earlier := broken(verdict.CauseLoad)
	earlier.Step, earlier.Steps[0].ID = "list", "list"
	if v.judged(earlier); v.snapshot().Broke.Step != "list" {
		t.Error("another step turned out to be the first, and nobody was told")
	}
}

// TestLiveViewTakesBackAStumble: for half a minute the terminal said that a step couldn't
// keep up, and then the result was "It held".
func TestLiveViewTakesBackAStumble(t *testing.T) {
	v := newLiveView(time.Now)
	v.enter(string(verdict.Crowd), 40*time.Second)
	t0 := time.Now()
	in := verdict.Input{Steps: []verdict.StepInfo{{ID: "cart", Label: "POST /cart"}}, CrowdSent: true, CrowdSeconds: 40}
	ask := func(phase verdict.Phase, second float64, status int) {
		in.Requests = append(in.Requests, verdict.Request{
			Step: "cart", Phase: phase, End: t0.Add(time.Duration(second * float64(time.Second))), LatencyMs: 20, Status: status,
			Failed: status >= 400, Session: fmt.Sprint(len(in.Requests)), Visitor: int64(len(in.Requests)), URL: "/cart",
		})
	}
	for i := range 40 {
		ask(verdict.Alone, -20+float64(i)/2, 200)
	}
	told := false
	for i := range 4000 { // up to 200 requests a second, and three bad seconds on the way
		second := 40 * math.Sqrt(float64(i)/4000)
		status := 200
		if second > 20 && second < 23 {
			status = 503
		}
		ask(verdict.Crowd, second, status)
		if i%100 == 99 {
			v.judged(verdict.Analyze(in))
			told = told || v.snapshot().Broke != nil
		}
	}
	if !told {
		t.Error("nobody was told while it went wrong")
	}
	if v.snapshot().Broke == nil {
		t.Error("the headline was taken back while the load still rose, so that it can come once more")
	}
	v.enter(phaseHold, 20*time.Second)
	v.judged(verdict.Analyze(in))
	if b := v.snapshot().Broke; b != nil {
		t.Errorf("it was over after three seconds, but the screen still says that it broke at %+v", b)
	}
}
