package importer

import (
	"fmt"
	"math"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/engine"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// marks say how well a learned journey fits the visits it was learned from.
type marks struct {
	steps int // steps that send a request
	junk  int // of these, steps that are no page of the shop
	split int // of these, steps that only repeat another one, such as a second product
	// The rest comes from sending virtual visitors through the learned graph, the
	// way a run does.
	junkShare float64 // share of their requests that go to junk
	moves     float64 // how wrong their moves are: 0 = like the real visitors, 1 = nothing in common
	mix       float64 // how wrong the share of each step in the traffic is, on the same scale
	perVisit  float64 // requests of an average visit
	reach     map[string]float64
	products  int // different products they could ask for
}

func (m marks) String() string {
	return fmt.Sprintf("steps=%d junk=%d split=%d junkShare=%.1f%% moves=%.3f mix=%.3f perVisit=%.2f add=%.2f%% checkout=%.2f%% order=%.2f%% products=%d",
		m.steps, m.junk, m.split, 100*m.junkShare, m.moves, m.mix, m.perVisit, 100*m.reach["add"], 100*m.reach["checkout"], 100*m.reach["order"], m.products)
}

const judgeVisits = 40000

func judge(sc scenariofile.Scenario, truth shopTruth) (marks, error) {
	m := marks{reach: map[string]float64{}}
	stepOf := map[domain.ID]string{} // "" for nodes that send nothing
	have := map[string]bool{}
	products := map[string]bool{}
	for _, n := range sc.Graph.Nodes {
		t, sends := sc.Templates[n.APITemplateID]
		if !sends {
			continue
		}
		m.steps++
		step := shopStep(t.Method, t.Path)
		switch {
		case step == "":
			m.junk++
			step = "junk"
		case have[step]:
			m.split++
		}
		have[step] = true
		stepOf[n.ID] = step
		if step == "product" {
			for _, path := range inputs(t) {
				products[path] = true
			}
		}
	}
	m.products = len(products)

	walker, err := engine.NewWalker(*sc.Graph, 1)
	if err != nil {
		return m, err
	}
	moves, requests := map[[2]string]int{}, map[string]int{}
	total := 0
	for i := 0; i < judgeVisits; i++ {
		path, err := walker.Walk(domain.ID(sc.Start), sc.MaxSteps)
		if err != nil {
			return m, err
		}
		from, seen := "", map[string]bool{}
		for _, id := range path {
			step := stepOf[id]
			if step == "" {
				continue
			}
			moves[[2]string{from, step}]++
			requests[step]++
			total++
			if !seen[step] {
				seen[step] = true
				m.reach[step] += 1.0 / judgeVisits
			}
			from = step
		}
		moves[[2]string{from, ""}]++
	}
	m.junkShare = float64(requests["junk"]) / float64(total)
	m.perVisit = float64(total) / judgeVisits
	m.moves = moveError(truth.moves, moves)
	real := map[string]int{}
	for move, n := range truth.moves {
		if move[1] != "" {
			real[move[1]] += n
		}
	}
	m.mix = distance(real, requests)
	return m, nil
}

// moveError compares where people go next, step by step, and weighs each step by
// how often a real visitor stood there.
func moveError(want, got map[[2]string]int) float64 {
	split := func(moves map[[2]string]int) map[string]map[string]int {
		out := map[string]map[string]int{}
		for move, n := range moves {
			if out[move[0]] == nil {
				out[move[0]] = map[string]int{}
			}
			out[move[0]][move[1]] += n
		}
		return out
	}
	wantFrom, gotFrom := split(want), split(got)
	sum, weight := 0.0, 0.0
	for from, to := range wantFrom {
		n := 0
		for _, c := range to {
			n += c
		}
		sum += float64(n) * distance(to, gotFrom[from])
		weight += float64(n)
	}
	return sum / weight
}

// distance is the total variation distance between two sets of counts: the share
// that would have to move to make them equal.
func distance(a, b map[string]int) float64 {
	sumOf := func(m map[string]int) float64 {
		n := 0
		for _, c := range m {
			n += c
		}
		return float64(n)
	}
	na, nb := sumOf(a), sumOf(b)
	if na == 0 || nb == 0 {
		return 1
	}
	d := 0.0
	for k, c := range a {
		d += math.Abs(float64(c)/na - float64(b[k])/nb)
	}
	for k, c := range b {
		if _, ok := a[k]; !ok {
			d += float64(c) / nb
		}
	}
	return d / 2
}

// inputs are the paths that virtual visitors may ask for at a step.
func inputs(t domain.APITemplate) []string {
	if len(t.Seen) == 0 {
		return []string{t.Path}
	}
	paths := make([]string, 0, len(t.Seen))
	for path := range t.Seen {
		paths = append(paths, path)
	}
	return paths
}

// labels lists the steps of a graph for error messages.
func labels(sc scenariofile.Scenario) string {
	var out []string
	for _, n := range sc.Graph.Nodes {
		if t, ok := sc.Templates[n.APITemplateID]; ok {
			out = append(out, t.Method+" "+t.Path)
		}
	}
	return strings.Join(out, "\n")
}

// learned is a scenario with shortcuts for tests.
type learned struct{ scenariofile.Scenario }

// weight is the share of moves from one step to another, 0 when there is no edge.
func (l learned) weight(from, to string) float64 {
	e, _ := learnedEdge(l.Scenario, from, to)
	return e.Weight
}
