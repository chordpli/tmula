package demo

import (
	"bytes"
	"os"
	"slices"
	"testing"

	"github.com/chordpli/tmula/server/internal/importer"
)

// TestAccessLogStaysInSyncWithExamples guards the embedded copy: go:embed
// cannot reach above the package directory, so the demo carries its own copy of
// examples/imports/shop-access.log. This test fails the moment the two drift,
// so the demo always replays the same traffic the documented examples show.
func TestAccessLogStaysInSyncWithExamples(t *testing.T) {
	canonical, err := os.ReadFile("../../../examples/imports/shop-access.log")
	if err != nil {
		t.Fatalf("read canonical example log: %v", err)
	}
	if !bytes.Equal(AccessLog, canonical) {
		t.Error("embedded shop-access.log differs from examples/imports/shop-access.log; copy the canonical file over the embedded one")
	}
}

// TestAccessLogIsLearnable: the demo can only find what the learner gets out of this
// log: the six things people do in the shop, the rush that load is measured by, and
// the broken product among many others.
func TestAccessLogIsLearnable(t *testing.T) {
	sc, stats, err := importer.FromAccessLog(AccessLog)
	if err != nil {
		t.Fatalf("FromAccessLog(embedded): %v", err)
	}
	var steps []string
	var products map[string]int
	for _, n := range sc.Graph.Nodes {
		if n.APITemplateID == "" {
			continue
		}
		steps = append(steps, n.Label)
		if n.Label == "GET /product/{id}" {
			products = sc.Templates[n.APITemplateID].Seen
		}
	}
	slices.Sort(steps)
	want := []string{"GET /browse", "GET /category", "GET /product/{id}", "GET /search", "POST /cart", "POST /checkout"}
	if !slices.Equal(steps, want) {
		t.Errorf("steps = %q, want %q and nothing the robots asked for", steps, want)
	}
	if products["/product/"+BrokenProduct] == 0 || len(products) < 30 {
		t.Errorf("%d products, the broken one %d times; want at least 30 and it among them", len(products), products["/product/"+BrokenProduct])
	}
	if sc.Probe == nil || sc.Probe.BusiestRPS < 5 || sc.Probe.BusiestRPS > 8 {
		t.Errorf("probe = %+v, want a busiest minute of 5 to 8 requests/s", sc.Probe)
	}
	if stats.Sessions < 350 || stats.Sessions > 450 || stats.Bots == 0 || stats.Checks == 0 || stats.Assets == 0 {
		t.Errorf("stats = %+v, want about 400 visits, and bots, health checks and assets left out", stats)
	}
}
