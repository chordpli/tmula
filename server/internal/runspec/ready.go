package runspec

import (
	"fmt"
	"math/rand"
	"net/url"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/engine"
	"github.com/chordpli/tmula/server/internal/load"
)

// probeThink is the pause between two steps of a visit in a probe. The pauses
// people really make would let nobody reach the checkout before the run is over;
// how long they pause does not change how many requests per second arrive.
var probeThink = domain.ThinkTime{MinMs: 200, MaxMs: 800}

const (
	// climbFrom is where the crowd starts, as a share of its peak. With the usual
	// push of ten times the busiest minute, the run starts at what the user already
	// knows works.
	climbFrom = 0.1
	// capHeadroom keeps the safety cap from flattening the random bursts of the
	// crowd's own peak, and so does leastCap when that is only a few requests.
	capHeadroom = 1.5
	leastCap    = 10
	// maxProbeVisitors bounds the visits a probe has open at once. A target that
	// stops answering would otherwise collect them without end.
	maxProbeVisitors = 2000
	// maxRPS is what one machine sends per second at the most unless the caller
	// says otherwise.
	maxRPS = 10_000
)

// Ready returns the spec a run actually plays: skipped steps are taken out of the
// journey, the visitors come with the logins they have, limits nobody set get their defaults
// and, for a probe, everything else the caller left out is filled in, so that a target, a
// journey and "how far to push" are a complete run.
func (r RunSpec) Ready() (RunSpec, error) {
	if len(r.Skip) > 0 {
		if err := r.applySkip(); err != nil {
			return RunSpec{}, err
		}
	}
	r.useLogins()
	if err := r.check(); err != nil {
		return RunSpec{}, err
	}
	r.dropDoubledPath()
	if r.Probe != nil {
		if err := r.readyProbe(); err != nil {
			return RunSpec{}, err
		}
	}
	r.fillLimits()
	return r, nil
}

// readyProbe makes a complete run of a probe that says little more than how far to push.
func (r *RunSpec) readyProbe() error {
	if err := r.Probe.Validate(); err != nil {
		return err
	}
	p := r.Probe.WithDefaults()
	r.Probe = &p
	if err := r.fillBlanks(); err != nil {
		return err
	}
	if r.Workload == nil {
		perVisit := r.RequestsPerVisit()
		if perVisit <= 0 {
			return domain.Tell("the journey sends no requests, so there is nothing to test",
				"이 여정은 요청을 하나도 보내지 않아서 시험할 것이 없어요")
		}
		peak := p.PeakRPS / perVisit
		r.Workload = &domain.WorkloadModel{
			Kind: domain.WorkloadOpen,
			Arrival: domain.ArrivalProfile{
				Shape: domain.RateRamp, StartRate: peak * climbFrom, PeakRate: peak, RampSeconds: p.CrowdSeconds,
			},
			DurationSeconds: p.CrowdSeconds + p.HoldSeconds,
			ThinkTime:       probeThink,
		}
	}
	return nil
}

// fillLimits sets the limits the caller left open. Every run has some, but none that
// holds back the load it was asked for: a server that copes with a crowd of 1,000 has not
// coped with the 5,000 the user wanted to see.
func (r *RunSpec) fillLimits() {
	machines := max(1, len(r.Workers))
	visitors, rps := load.MaxVisitors*machines, maxRPS*machines
	if r.Probe != nil {
		visitors, rps = maxProbeVisitors, max(leastCap, int(r.Probe.PeakRPS*capHeadroom))
	}
	if r.IsOpen() {
		if r.Workload.MaxConcurrency <= 0 {
			w := *r.Workload // the caller still holds the original
			w.MaxConcurrency = visitors
			r.Workload = &w
		}
		visitors = r.Workload.MaxConcurrency
	} else if n := r.PoolSize(); n > 0 {
		visitors = min(visitors, n)
	}
	limit := &r.TargetEnv.RateCap
	if limit.MaxConcurrency <= 0 {
		limit.MaxConcurrency = visitors
	}
	if limit.MaxRPS <= 0 {
		limit.MaxRPS = rps
	}
}

// AtOnce is how many visitors the run has on their way at the same time, at the most.
// It is meant for a spec that is Ready.
func (r RunSpec) AtOnce() int {
	if r.IsOpen() {
		return r.Workload.MaxConcurrency
	}
	return min(load.MaxVisitors*max(1, len(r.Workers)), r.TargetEnv.RateCap.MaxConcurrency)
}

func (r *RunSpec) applySkip() error {
	skipped := make(map[domain.ID]bool, len(r.Skip))
	for _, id := range r.Skip {
		skipped[id] = true
	}
	// A visit that would start at a skipped step starts at whatever most visitors
	// did next.
	entry := func(id domain.ID) (domain.ID, error) {
		for hops := 0; skipped[id]; hops++ {
			next := r.Graph.Next(id)
			if next == "" || hops > len(r.Graph.Nodes) {
				return "", domain.ErrNoStepsLeft
			}
			id = next
		}
		return id, nil
	}
	start, err := entry(r.Start)
	if err != nil {
		return err
	}
	r.Start = start
	if len(r.Segments) > 0 {
		segs := append([]domain.Segment(nil), r.Segments...)
		for i := range segs {
			if segs[i].Start == "" {
				continue
			}
			if segs[i].Start, err = entry(segs[i].Start); err != nil {
				return err
			}
		}
		r.Segments = segs
	}
	g, err := r.Graph.Without(r.Skip...)
	if err != nil {
		return err
	}
	r.Graph = g
	r.Skip = nil
	return nil
}

// fillBlanks completes the bookkeeping a probe's caller has no opinion on. The
// allowlist defaults to the target's own host: the narrowest one possible.
func (r *RunSpec) fillBlanks() error {
	if r.MaxSteps <= 0 {
		r.MaxSteps = 20
	}
	if r.TargetEnv.ID == "" {
		r.TargetEnv.ID = "target"
	}
	if len(r.TargetEnv.Allowlist) == 0 {
		u, err := url.Parse(r.TargetEnv.BaseURL)
		if err != nil || u.Hostname() == "" {
			return domain.Tell(
				fmt.Sprintf("the target %q is not an address like http://localhost:3000", r.TargetEnv.BaseURL),
				fmt.Sprintf("시험할 서버 %q는 http://localhost:3000 같은 주소가 아니에요", r.TargetEnv.BaseURL))
		}
		r.TargetEnv.Allowlist = []string{u.Hostname()}
	}
	if r.TargetEnv.EnvClass == "" {
		r.TargetEnv.EnvClass = domain.EnvDev
	}
	e := &r.Experiment
	if e.Name == "" {
		e.Name = r.TargetEnv.BaseURL
	}
	if e.TargetEnvID == "" {
		e.TargetEnvID = r.TargetEnv.ID
	}
	if r.Graph.ID == "" {
		r.Graph.ID = "journey"
	}
	if e.ScenarioGraphID == "" {
		e.ScenarioGraphID = r.Graph.ID
	}
	if e.Params.VirtualUserCount <= 0 {
		e.Params.VirtualUserCount = 1
	}
	if e.Params.AuthStrategy == "" {
		e.Params.AuthStrategy = domain.CredPool
	}
	return nil
}

// visitSamples is how many walks RequestsPerVisit averages over. The length of a
// visit varies by about its own size, so 400 walks give the mean within 5%.
const visitSamples = 400

// RequestsPerVisit is how many requests an average visit sends, signing in included. It
// converts "requests per second", which people think in, to "visits per second", which the
// scheduler needs.
func (r RunSpec) RequestsPerVisit() float64 {
	total := 0
	for _, n := range r.walked() {
		total += n
	}
	return float64(total) / visitSamples
}

// CallsPerVisit is how often an average visit comes to each step that sends a request.
func (r RunSpec) CallsPerVisit() map[domain.ID]float64 {
	out := make(map[domain.ID]float64)
	for id, n := range r.walked() {
		out[id] = float64(n) / visitSamples
	}
	return out
}

// walked walks the journey visitSamples times without sending anything, and counts how
// often it came to each step that would send a request. It is nil for a journey that
// can't be walked.
func (r RunSpec) walked() map[domain.ID]int {
	calls := make(map[domain.ID]bool, len(r.Graph.Nodes))
	for _, n := range r.Graph.Nodes {
		if n.APITemplateID != "" {
			calls[n.ID] = true
		}
	}
	rng := rand.New(rand.NewSource(1))
	count := make(map[domain.ID]int)
	for _, n := range r.SignIn() {
		count[n.ID] = visitSamples
	}
	for i := 0; i < visitSamples; i++ {
		start, maxSteps := r.Start, r.MaxSteps
		if seg := pickSegment(r.Segments, rng); seg != nil {
			if seg.Start != "" {
				start = seg.Start
			}
			if seg.MaxSteps > 0 {
				maxSteps = seg.MaxSteps
			}
		}
		w, err := engine.NewWalker(r.Graph, int64(i))
		if err != nil {
			return nil
		}
		path, err := w.WalkWithDeviation(start, maxSteps, engine.DeviationPolicy{
			Rate: r.Experiment.Params.DeviationRate, Abandon: true, Explore: true,
		})
		if err != nil {
			return nil
		}
		for _, id := range path {
			if calls[id] {
				count[id]++
			}
		}
	}
	return count
}

func pickSegment(segs []domain.Segment, rng *rand.Rand) *domain.Segment {
	total := 0.0
	for _, s := range segs {
		total += s.Weight
	}
	if total <= 0 {
		return nil
	}
	x := rng.Float64() * total
	for i := range segs {
		if x -= segs[i].Weight; x < 0 {
			return &segs[i]
		}
	}
	return &segs[len(segs)-1]
}

// StepLabel names a step the way a person would: its label, else its request.
func (r RunSpec) StepLabel(id domain.ID) string {
	if IsSignIn(id) {
		for _, n := range r.SignIn() {
			if n.ID == id {
				return n.Label
			}
		}
	}
	for _, n := range r.Graph.Nodes {
		if n.ID != id {
			continue
		}
		if n.Label != "" {
			return n.Label
		}
		if t, ok := r.Templates[n.APITemplateID]; ok && t.Method != "" {
			return t.Name()
		}
	}
	return string(id)
}
