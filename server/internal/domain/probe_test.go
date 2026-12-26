package domain

import (
	"math"
	"reflect"
	"testing"
)

func weights(g ScenarioGraph) map[string]float64 {
	out := map[string]float64{}
	for _, e := range g.Edges {
		out[string(e.From)+">"+string(e.To)] = e.Weight
	}
	return out
}

func TestWithoutKeepsTheTrafficBehindAStep(t *testing.T) {
	g := ScenarioGraph{
		Nodes: []Node{{ID: "home"}, {ID: "login"}, {ID: "cart"}, {ID: "pay"}, {ID: "exit"}},
		Edges: []Edge{
			{From: "home", To: "login", Weight: 0.8}, {From: "home", To: "exit", Weight: 0.2},
			{From: "login", To: "cart", Weight: 3}, {From: "login", To: "exit", Weight: 1},
			{From: "login", To: "login", Weight: 5}, // retries of the removed step itself
			{From: "cart", To: "pay", Weight: 1},
		},
	}
	got, err := g.Without("login")
	if err != nil {
		t.Fatal(err)
	}
	if err := got.Validate(); err != nil {
		t.Fatal(err)
	}
	// 80% went to login, 3 in 4 of them on to the cart: 60%; the rest left.
	want := map[string]float64{"home>exit": 0.4, "home>cart": 0.6, "cart>pay": 1}
	w := weights(got)
	if len(w) != len(want) {
		t.Fatalf("edges = %v, want %v", w, want)
	}
	for k, v := range want {
		if math.Abs(w[k]-v) > 1e-9 {
			t.Errorf("%s = %v, want %v", k, w[k], v)
		}
	}
	if len(g.Edges) != 6 || len(g.Nodes) != 5 {
		t.Error("Without must not change the graph it is called on")
	}
}

func TestWithoutRefusesTyposAndEmptyJourneys(t *testing.T) {
	g := ScenarioGraph{Nodes: []Node{{ID: "a"}}}
	if _, err := g.Without("b"); err == nil {
		t.Error("an unknown step must be refused")
	}
	if _, err := g.Without("a"); err == nil {
		t.Error("removing the only step must be refused")
	}
}

func TestWithoutHandsDependenciesOn(t *testing.T) {
	g := ScenarioGraph{
		Nodes: []Node{{ID: "a"}, {ID: "b"}, {ID: "c"}},
		Edges: []Edge{{From: "a", To: "b", Weight: 1, Dependency: true}, {From: "b", To: "c", Weight: 1, Dependency: true}},
	}
	got, err := g.Without("b")
	if err != nil {
		t.Fatal(err)
	}
	if want := []Edge{{From: "a", To: "c", Weight: 1, Dependency: true}}; !reflect.DeepEqual(got.Edges, want) {
		t.Errorf("edges = %+v, want %+v", got.Edges, want)
	}
}

func TestOrderFollowsTheVisitor(t *testing.T) {
	g := ScenarioGraph{
		Nodes: []Node{{ID: "orphan"}, {ID: "pay"}, {ID: "cart"}, {ID: "search"}, {ID: "home"}},
		Edges: []Edge{
			{From: "home", To: "search", Weight: 1}, {From: "home", To: "cart", Weight: 5},
			{From: "cart", To: "pay", Weight: 1}, {From: "pay", To: "home", Weight: 1},
		},
	}
	want := []ID{"home", "cart", "search", "pay", "orphan"}
	if got := g.Order("home"); !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	if got := g.Next("home"); got != "cart" {
		t.Errorf("most visitors go to the cart, got %q", got)
	}
}

func TestProbeDefaults(t *testing.T) {
	p := Probe{CrowdSeconds: 5}.WithDefaults()
	if p.CrowdSeconds != 5 || p.PeakRPS != DefaultPeakRPS || p.ReplaySeconds != DefaultReplaySeconds {
		t.Errorf("defaults must fill only the blanks, got %+v", p)
	}
	if err := (Probe{PeakRPS: math.NaN()}).Validate(); err == nil {
		t.Error("NaN must be refused")
	}
	if err := (Probe{ReplaySeconds: -1}).Validate(); err == nil {
		t.Error("a negative duration must be refused")
	}
}
