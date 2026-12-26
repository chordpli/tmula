package scenario

import (
	"math"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

func graph(edges ...domain.Edge) domain.ScenarioGraph {
	return domain.ScenarioGraph{ID: "g", Nodes: []domain.Node{{ID: "a"}, {ID: "b"}, {ID: "c"}}, Edges: edges}
}

func TestValidate(t *testing.T) {
	for name, c := range map[string]struct {
		edges []domain.Edge
		ok    bool
	}{
		"fine":            {[]domain.Edge{{From: "a", To: "b", Weight: 0.7}, {From: "b", To: "c", Weight: 0.9, Dependency: true}}, true},
		"over one":        {[]domain.Edge{{From: "a", To: "b", Weight: 1.5}}, false},
		"below zero":      {[]domain.Edge{{From: "a", To: "b", Weight: -0.1}}, false},
		"no number":       {[]domain.Edge{{From: "a", To: "b", Weight: math.NaN()}}, false}, // fails every comparison
		"too much in all": {[]domain.Edge{{From: "a", To: "b", Weight: 0.7}, {From: "a", To: "c", Weight: 0.6}}, false},
		"a circle":        {[]domain.Edge{{From: "a", To: "b", Weight: 0.5, Dependency: true}, {From: "b", To: "a", Weight: 0.5, Dependency: true}}, false},
		"a way back":      {[]domain.Edge{{From: "a", To: "b", Weight: 0.5, Dependency: true}, {From: "b", To: "a", Weight: 0.5}}, true},
	} {
		if err := Validate(graph(c.edges...)); (err == nil) != c.ok {
			t.Errorf("%s: %v, want fine = %v", name, err, c.ok)
		}
	}
}

func TestTopoSortOrder(t *testing.T) {
	order, err := TopoSortDependencies(graph(
		domain.Edge{From: "b", To: "c", Weight: 1, Dependency: true},
		domain.Edge{From: "a", To: "b", Weight: 1, Dependency: true},
	))
	if err != nil {
		t.Fatal(err)
	}
	at := map[domain.ID]int{}
	for i, id := range order {
		at[id] = i
	}
	if len(order) != 3 || at["a"] > at["b"] || at["b"] > at["c"] {
		t.Errorf("the order is %v", order)
	}
}
