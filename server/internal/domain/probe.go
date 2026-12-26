package domain

import (
	"fmt"
	"math"
	"sort"
)

// Probe asks for the comparison that answers "what breaks first, and is it load
// or a bug?": one visitor alone, then a climbing crowd, then the visits that
// went wrong once more, alone. The verdict package explains why the third part
// is needed. Everything has a default, so an empty Probe is a complete request.
type Probe struct {
	// PeakRPS is how far the crowd climbs, in requests per second. People think in
	// requests or in multiples of their own traffic; the arrival rate the
	// scheduler needs is derived from it and the length of the journey.
	PeakRPS float64 `json:"peakRps,omitempty"`
	// CrowdSeconds is how long the climb takes, HoldSeconds how long the crowd then
	// stays at the top. A step that gives way only there needs time to show it, and
	// "it held" should mean more than a moment. By default it is half of the climb.
	// When something broke on the way up, holding tells nothing new and is left out.
	CrowdSeconds int `json:"crowdSeconds,omitempty"`
	HoldSeconds  int `json:"holdSeconds,omitempty"`
	// AloneSeconds and ReplaySeconds bound the two solo phases. Both usually end
	// much earlier: as soon as every step was tried, and as soon as the cause is
	// settled.
	AloneSeconds  int `json:"aloneSeconds,omitempty"`
	ReplaySeconds int `json:"replaySeconds,omitempty"`
	// PatienceSeconds is how long a visitor waits for one answer.
	PatienceSeconds int `json:"patienceSeconds,omitempty"`
	// KeepGoing sends the crowd even when a step fails every time for a single
	// visitor. By default the run stops there, because everything behind that step
	// would be tested by nobody.
	KeepGoing bool `json:"keepGoing,omitempty"`
	// BusiestRPS and VisitSeconds describe the log the journey was learned from:
	// the request rate of its busiest minute and how long a visit lasted. They
	// only affect the wording of the result.
	BusiestRPS   float64 `json:"busiestRps,omitempty"`
	VisitSeconds float64 `json:"visitSeconds,omitempty"`
}

// Defaults of a probe. The climb is long enough for a step that one visit in ten
// reaches to be judged several times, and short enough to wait for.
const (
	DefaultPeakRPS         = 50
	DefaultCrowdSeconds    = 40
	DefaultAloneSeconds    = 15
	DefaultReplaySeconds   = 30
	DefaultPatienceSeconds = 10
)

// WithDefaults fills in what was left out.
func (p Probe) WithDefaults() Probe {
	if p.PeakRPS == 0 {
		p.PeakRPS = DefaultPeakRPS
	}
	for _, f := range []struct {
		v   *int
		def int
	}{
		{&p.CrowdSeconds, DefaultCrowdSeconds},
		{&p.AloneSeconds, DefaultAloneSeconds},
		{&p.ReplaySeconds, DefaultReplaySeconds},
		{&p.PatienceSeconds, DefaultPatienceSeconds},
	} {
		if *f.v == 0 {
			*f.v = f.def
		}
	}
	if p.HoldSeconds == 0 {
		p.HoldSeconds = (p.CrowdSeconds + 1) / 2
	}
	return p
}

// Validate rejects values no run could honor.
func (p Probe) Validate() error {
	for _, f := range []struct {
		name string
		v    float64
	}{
		{"peakRps", p.PeakRPS}, {"crowdSeconds", float64(p.CrowdSeconds)}, {"holdSeconds", float64(p.HoldSeconds)},
		{"aloneSeconds", float64(p.AloneSeconds)}, {"replaySeconds", float64(p.ReplaySeconds)},
		{"patienceSeconds", float64(p.PatienceSeconds)},
		{"busiestRps", p.BusiestRPS}, {"visitSeconds", p.VisitSeconds},
	} {
		if math.IsNaN(f.v) || math.IsInf(f.v, 0) || f.v < 0 {
			return fmt.Errorf("probe: %s must be a number of 0 or more, got %v", f.name, f.v)
		}
	}
	return nil
}

// ErrNoStepsLeft is returned when skipping steps would leave nothing to visit.
var ErrNoStepsLeft = Tell("every step is left out, so there is nothing to send", "모든 단계를 빼서 보낼 것이 없어요")

// Without returns the graph with the given steps taken out. Visitors who would
// have gone through a removed step go straight on to where it led them, in the
// same proportions, so the rest of the journey keeps its traffic. Unknown ids are
// an error: a typo must not silently test the step it meant to leave out.
func (g ScenarioGraph) Without(skip ...ID) (ScenarioGraph, error) {
	for _, id := range skip {
		next, err := g.without(id)
		if err != nil {
			return ScenarioGraph{}, err
		}
		g = next
	}
	return g, nil
}

func (g ScenarioGraph) without(x ID) (ScenarioGraph, error) {
	out := ScenarioGraph{ID: g.ID, Edges: []Edge{}}
	found := false
	for _, n := range g.Nodes {
		if n.ID == x {
			found = true
			continue
		}
		out.Nodes = append(out.Nodes, n)
	}
	if !found {
		return ScenarioGraph{}, fmt.Errorf("scenario graph: no step %q to skip", x)
	}
	if len(out.Nodes) == 0 {
		return ScenarioGraph{}, ErrNoStepsLeft
	}

	var onward []Edge // where the removed step led, without its own loops
	total := 0.0
	for _, e := range g.Edges {
		if e.From == x && e.To != x {
			onward = append(onward, e)
			total += e.Weight
		}
	}
	type pair struct{ from, to ID }
	at := make(map[pair]int)
	add := func(e Edge) {
		k := pair{e.From, e.To}
		if i, ok := at[k]; ok {
			out.Edges[i].Weight += e.Weight
			out.Edges[i].Dependency = out.Edges[i].Dependency || e.Dependency
			return
		}
		at[k] = len(out.Edges)
		out.Edges = append(out.Edges, e)
	}
	for _, e := range g.Edges {
		if e.From != x && e.To != x {
			add(e)
		}
	}
	for _, in := range g.Edges {
		if in.To != x || in.From == x {
			continue
		}
		for _, on := range onward {
			w := 0.0
			if total > 0 {
				w = in.Weight * on.Weight / total
			}
			// What required the removed step still requires what that step required.
			add(Edge{From: in.From, To: on.To, Weight: w, Dependency: in.Dependency && on.Dependency})
		}
	}
	return out, nil
}

// Next returns the step most visitors take after id, or "" when they leave.
func (g ScenarioGraph) Next(id ID) ID {
	best := Edge{}
	for _, e := range g.Edges {
		if e.From == id && e.To != id && e.Weight > best.Weight {
			best = e
		}
	}
	return best.To
}

// Order returns the nodes in the order a visitor meets them: breadth first from
// the starts, the more traveled edge first. Nodes nobody can reach come last.
func (g ScenarioGraph) Order(starts ...ID) []ID {
	out := make([]ID, 0, len(g.Nodes))
	seen := make(map[ID]bool, len(g.Nodes))
	known := make(map[ID]bool, len(g.Nodes))
	next := make(map[ID][]Edge)
	for _, n := range g.Nodes {
		known[n.ID] = true
	}
	for _, e := range g.Edges {
		if e.Weight > 0 {
			next[e.From] = append(next[e.From], e)
		}
	}
	for _, es := range next {
		sort.SliceStable(es, func(i, j int) bool { return es[i].Weight > es[j].Weight })
	}
	visit := func(id ID) {
		if known[id] && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, s := range starts {
		visit(s)
	}
	for i := 0; i < len(out); i++ {
		for _, e := range next[out[i]] {
			visit(e.To)
		}
	}
	for _, n := range g.Nodes {
		visit(n.ID)
	}
	return out
}
