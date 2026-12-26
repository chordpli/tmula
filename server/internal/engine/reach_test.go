package engine

import (
	"math"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

func TestReachIsWhatManyWalksShow(t *testing.T) {
	node := func(ids ...string) (out []domain.Node) {
		for _, id := range ids {
			out = append(out, domain.Node{ID: domain.ID(id), APITemplateID: "t"})
		}
		return out
	}
	shop := domain.ScenarioGraph{
		Nodes: node("list", "search", "item", "login", "cart", "pay", "exit"),
		Edges: []domain.Edge{
			{From: "list", To: "search", Weight: 0.3}, {From: "list", To: "item", Weight: 0.7},
			{From: "search", To: "item", Weight: 0.6}, {From: "search", To: "exit", Weight: 0.4},
			{From: "item", To: "item", Weight: 0.4}, {From: "item", To: "login", Weight: 0.3},
			{From: "item", To: "cart", Weight: 0.2}, {From: "item", To: "exit", Weight: 0.1},
			{From: "login", To: "item", Weight: 0.5}, {From: "login", To: "cart", Weight: 0.5},
			{From: "cart", To: "pay", Weight: 0.8}, {From: "cart", To: "exit", Weight: 0.2},
			// Nobody pays without a login, and the cart is not enough for it.
			{From: "login", To: "pay", Dependency: true},
		},
	}
	for _, c := range []struct {
		name  string
		steps int
		p     DeviationPolicy
	}{
		{"as learned", 40, DeviationPolicy{}},
		{"short visits", 3, DeviationPolicy{}},
		{"some wander off", 40, DeviationPolicy{Rate: 0.3, Abandon: true, Explore: true}},
		{"some give up", 40, DeviationPolicy{Rate: 0.3, Abandon: true}},
		{"some explore", 40, DeviationPolicy{Rate: 0.3, Explore: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, err := NewWalker(shop, 7)
			if err != nil {
				t.Fatal(err)
			}
			got := w.Reach("list", c.steps, c.p)
			const visits = 40_000
			seen := make(map[domain.ID]int)
			for range visits {
				path, err := w.WalkWithDeviation("list", c.steps, c.p)
				if err != nil {
					t.Fatal(err)
				}
				met := make(map[domain.ID]bool)
				for _, id := range path {
					if !met[id] {
						met[id] = true
						seen[id]++
					}
				}
			}
			for _, n := range shop.Nodes {
				if want := float64(seen[n.ID]) / visits; math.Abs(got[n.ID]-want) > 0.012 {
					t.Errorf("%s: %.3f of the visitors, but %.3f in %d walks", n.ID, got[n.ID], want, visits)
				}
			}
			if got["list"] != 1 {
				t.Errorf("everybody starts at the start, got %v", got["list"])
			}
		})
	}
}
