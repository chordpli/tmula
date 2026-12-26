package runspec

import (
	"math"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
)

func shop() RunSpec {
	tmpl := func(id, method, path string) domain.APITemplate {
		return domain.APITemplate{ID: domain.ID(id), Protocol: domain.ProtocolREST, Method: method, Path: path}
	}
	return RunSpec{
		TargetEnv: domain.TargetEnv{BaseURL: "http://localhost:3000"},
		Start:     "home",
		Graph: domain.ScenarioGraph{
			Nodes: []domain.Node{{ID: "home", APITemplateID: "t1"}, {ID: "cart", APITemplateID: "t2", Label: "POST /cart"}, {ID: "pay", APITemplateID: "t3"}, {ID: "exit"}},
			Edges: []domain.Edge{
				{From: "home", To: "cart", Weight: 0.5}, {From: "home", To: "exit", Weight: 0.5},
				{From: "cart", To: "pay", Weight: 1}, {From: "pay", To: "exit", Weight: 1},
			},
		},
		Templates: map[domain.ID]domain.APITemplate{
			"t1": tmpl("t1", "GET", "/"), "t2": tmpl("t2", "POST", "/cart/7"), "t3": tmpl("t3", "POST", "/pay"),
		},
	}
}

func TestReadySaysWhatIsMissingInBothLanguages(t *testing.T) {
	nowhere, silent := shop(), shop()
	nowhere.TargetEnv.BaseURL = "localhost"
	for i := range silent.Graph.Nodes {
		silent.Graph.Nodes[i].APITemplateID = ""
	}
	for want, r := range map[string]RunSpec{
		"시험할 서버 \"localhost\"는 http://localhost:3000 같은 주소가 아니에요": nowhere,
		"이 여정은 요청을 하나도 보내지 않아서 시험할 것이 없어요":                        silent,
	} {
		r.Probe = &domain.Probe{PeakRPS: 100}
		if _, err := r.Ready(); err == nil || domain.InWords(err)[domain.Korean] != want {
			t.Errorf("%v, want %q", err, want)
		}
	}
}

func TestReadyMakesAMinimalProbeRunnable(t *testing.T) {
	r := shop()
	r.Probe = &domain.Probe{PeakRPS: 100}
	got, err := r.Ready()
	if err != nil {
		t.Fatal(err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("a target, a journey and a peak must be enough: %v", err)
	}
	if a := got.TargetEnv.Allowlist; len(a) != 1 || a[0] != "localhost" {
		t.Errorf("allowlist = %v, want only the target's own host", a)
	}
	// Half the visits send one request, half send three: two on average, so 100
	// requests/s are 50 visits/s.
	if m := got.RequestsPerVisit(); math.Abs(m-2) > 0.15 {
		t.Errorf("requests per visit = %v, want about 2", m)
	}
	calls := got.CallsPerVisit()
	for step, want := range map[domain.ID]float64{"home": 1, "cart": 0.5, "pay": 0.5} {
		if math.Abs(calls[step]-want) > 0.08 {
			t.Errorf("an average visit comes to %s %v times, want about %v", step, calls[step], want)
		}
	}
	if len(calls) != 3 {
		t.Errorf("%v: only steps that send something count", calls)
	}
	if v := got.Workload.Arrival.PeakRate; math.Abs(v-50) > 4 {
		t.Errorf("peak = %v visits/s, want about 50", v)
	}
	if w := got.Workload; w.Arrival.Shape != domain.RateRamp || w.Arrival.RampSeconds != domain.DefaultCrowdSeconds ||
		w.DurationSeconds != domain.DefaultCrowdSeconds*3/2 {
		t.Errorf("the crowd must climb for the default time and stay at the top for half as long, got %+v", w)
	}
	if got.TargetEnv.RateCap.MaxRPS <= 100 {
		t.Errorf("the safety cap %d must leave room for the peak", got.TargetEnv.RateCap.MaxRPS)
	}
	if r.Workload != nil || r.TargetEnv.Allowlist != nil {
		t.Error("Ready must not change the spec it is called on")
	}
}

func TestReadyLeavesOrdinarySpecsAlone(t *testing.T) {
	r := shop()
	got, err := r.Ready()
	if err != nil {
		t.Fatal(err)
	}
	if got.Workload != nil || got.Experiment.Name != "" || got.TargetEnv.Allowlist != nil {
		t.Errorf("a spec without a probe gets nothing but its limits, got %+v", got)
	}
}

// A limit nobody asked for must not hold back the load that was asked for. With 5,000
// visitors at once only 1,000 used to get through at a time, and the answer was that the
// server had coped with 5,000.
func TestReadySetsLimitsThatFitTheLoad(t *testing.T) {
	open := func(most int) func(*RunSpec) {
		return func(r *RunSpec) {
			r.Workload = &domain.WorkloadModel{Kind: domain.WorkloadOpen, MaxConcurrency: most,
				Arrival: domain.ArrivalProfile{Shape: domain.RateConstant, StartRate: 5}, DurationSeconds: 10}
		}
	}
	for name, c := range map[string]struct {
		change func(*RunSpec)
		limit  domain.RateCap
		atOnce int
	}{
		"a few visitors": {func(r *RunSpec) { r.UserCount = 5000 }, domain.RateCap{MaxRPS: maxRPS, MaxConcurrency: 5000}, 5000},
		"more than fit": {func(r *RunSpec) { r.UserCount = 3 * load.MaxVisitors },
			domain.RateCap{MaxRPS: maxRPS, MaxConcurrency: load.MaxVisitors}, load.MaxVisitors},
		"two machines": {func(r *RunSpec) { r.UserCount, r.Workers = 3*load.MaxVisitors, []string{"a", "b"} },
			domain.RateCap{MaxRPS: 2 * maxRPS, MaxConcurrency: 2 * load.MaxVisitors}, 2 * load.MaxVisitors},
		"a cap of the user for two machines": {func(r *RunSpec) {
			r.UserCount, r.Workers, r.TargetEnv.RateCap = 50, []string{"a", "b"}, domain.RateCap{MaxRPS: 7, MaxConcurrency: 9}
		}, domain.RateCap{MaxRPS: 7, MaxConcurrency: 9}, 9},
		"visitors who keep coming": {open(0), domain.RateCap{MaxRPS: maxRPS, MaxConcurrency: load.MaxVisitors}, load.MaxVisitors},
		"a limit of the user":      {open(30), domain.RateCap{MaxRPS: maxRPS, MaxConcurrency: 30}, 30},
		"a probe": {func(r *RunSpec) { r.Probe = &domain.Probe{PeakRPS: 100} },
			domain.RateCap{MaxRPS: 150, MaxConcurrency: maxProbeVisitors}, maxProbeVisitors},
		"a very small probe": {func(r *RunSpec) { r.Probe = &domain.Probe{PeakRPS: 2} },
			domain.RateCap{MaxRPS: leastCap, MaxConcurrency: maxProbeVisitors}, maxProbeVisitors},
		"a cap of the user": {func(r *RunSpec) { r.UserCount, r.TargetEnv.RateCap = 50, domain.RateCap{MaxRPS: 7, MaxConcurrency: 9} },
			domain.RateCap{MaxRPS: 7, MaxConcurrency: 9}, 9},
	} {
		r := shop()
		c.change(&r)
		before := r
		got, err := r.Ready()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.TargetEnv.RateCap != c.limit || got.AtOnce() != c.atOnce {
			t.Errorf("%s: %+v and %d at once, want %+v and %d", name, got.TargetEnv.RateCap, got.AtOnce(), c.limit, c.atOnce)
		}
		if before.Workload != nil && before.Workload.MaxConcurrency != 0 && name != "a limit of the user" {
			t.Errorf("%s: the spec as it was asked for changed", name)
		}
	}
}

func TestReadySkipsSteps(t *testing.T) {
	r := shop()
	r.Probe = &domain.Probe{}
	r.Skip = []domain.ID{"home", "cart"}
	got, err := r.Ready()
	if err != nil {
		t.Fatal(err)
	}
	// Home led to the cart as often as out; the cart led to pay. "exit" wins the tie
	// only if it came first, which it does not.
	if got.Start != "pay" {
		t.Errorf("start = %q, want pay", got.Start)
	}
	if len(got.Graph.Nodes) != 2 {
		t.Errorf("nodes = %+v, want pay and exit", got.Graph.Nodes)
	}
	r.Skip = []domain.ID{"hmoe"}
	if _, err := r.Ready(); err == nil {
		t.Error("a typo in skip must be refused")
	}
}

func TestProbeRefusesWorkers(t *testing.T) {
	r := shop()
	r.Probe = &domain.Probe{}
	got, err := r.Ready()
	if err != nil {
		t.Fatal(err)
	}
	got.Workers = []string{"w1:9000"}
	if err := got.Validate(); err == nil {
		t.Error("a probe spread over workers must be refused")
	}
}

func TestStepLabel(t *testing.T) {
	r := shop()
	if got := r.StepLabel("cart"); got != "POST /cart" {
		t.Errorf("a label wins over the request line, got %q", got)
	}
	if got := r.StepLabel("pay"); got != "POST /pay" {
		t.Errorf("without a label the request line names the step, got %q", got)
	}
}

func TestReadyRefusesAValueNobodyProvides(t *testing.T) {
	with := func(change func(*RunSpec)) error {
		r := shop()
		pay := r.Templates["t3"]
		pay.Path = "/orders/{{.orderId}}/pay"
		pay.Headers = map[string]string{"Authorization": "Bearer {{.token}}", "X-Visit": "{{.visitor}}", "Idempotency-Key": "{{uuid}}"}
		r.Templates["t3"] = pay
		change(&r)
		_, err := r.Ready()
		return err
	}
	err := with(func(*RunSpec) {})
	if err == nil || !strings.Contains(err.Error(), `"pay"`) || !strings.Contains(err.Error(), "{{.orderId}}") {
		t.Errorf("want the step and the missing value named, got %v", err)
	}
	if err := with(func(r *RunSpec) {
		cart := r.Templates["t2"]
		cart.Extract = map[string]string{"orderId": "$.id"}
		r.Templates["t2"] = cart
	}); err != nil {
		t.Errorf("the cart provides it: %v", err)
	}
	if err := with(func(r *RunSpec) { r.Users = []load.VirtualUser{{ID: "u", Vars: map[string]string{"orderId": "7"}}} }); err != nil {
		t.Errorf("the user brings it along: %v", err)
	}
	if err := with(func(r *RunSpec) { r.Probe, r.Skip = &domain.Probe{}, []domain.ID{"pay"} }); err != nil {
		t.Errorf("a step that is left out needs nothing: %v", err)
	}
}
