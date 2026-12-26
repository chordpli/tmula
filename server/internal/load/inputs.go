package load

import (
	"math/rand"
	"sort"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
)

// pathPicker draws one of an endpoint's seen paths in proportion to how often it
// was seen.
type pathPicker struct {
	paths []string
	upTo  []int // cumulative counts
}

// newPathPickers prepares a picker for every template that carries seen paths,
// keyed by template id. It returns nil when none does, so an ordinary scenario
// pays nothing. A path with a value in it, such as /orders/{{.orderId}}, was written by
// somebody who does not want the paths of the log any more.
func newPathPickers(templates map[domain.ID]domain.APITemplate) map[domain.ID]*pathPicker {
	var out map[domain.ID]*pathPicker
	for id, t := range templates {
		p := newPathPicker(t.Seen)
		if p == nil || strings.Contains(t.Path, "{{") {
			continue
		}
		if out == nil {
			out = make(map[domain.ID]*pathPicker)
		}
		out[id] = p
	}
	return out
}

func newPathPicker(seen map[string]int) *pathPicker {
	p := &pathPicker{}
	for path, n := range seen {
		if n > 0 {
			p.paths = append(p.paths, path)
		}
	}
	if len(p.paths) == 0 {
		return nil
	}
	// Map order is random; a seed must mean the same visit every time.
	sort.Strings(p.paths)
	total := 0
	for _, path := range p.paths {
		total += seen[path]
		p.upTo = append(p.upTo, total)
	}
	return p
}

func (p *pathPicker) pick(rng *rand.Rand) string {
	x := rng.Intn(p.upTo[len(p.upTo)-1])
	return p.paths[sort.SearchInts(p.upTo, x+1)]
}

// lazyRNG creates its generator on first use: seeding one costs more than a
// request that needs no random input.
type lazyRNG struct{ r *rand.Rand }

// rng returns the visit's input generator. The seed is offset so the inputs do
// not correlate with the walk or the pauses, which use the same session seed.
func (l *lazyRNG) rng(seed int64) *rand.Rand {
	if l.r == nil {
		l.r = rand.New(rand.NewSource(seed ^ 0x2545F4914F6CDD1D))
	}
	return l.r
}
