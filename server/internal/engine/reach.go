package engine

import (
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
)

// Reach returns the share of visitors who get to each node: what WalkWithDeviation
// would show after endless visits, computed instead of drawn. Two people who look at
// the same journey then read the same numbers.
func (w *Walker) Reach(start domain.ID, maxSteps int, p DeviationPolicy) map[domain.ID]float64 {
	share := make(map[domain.ID]float64, len(w.nodes))
	for goal := range w.nodes {
		share[goal] = w.chance(start, goal, maxSteps, p)
	}
	return share
}

// lost is the share of visitors that no longer matters to anybody.
const lost = 1e-9

// spot is where some of the visitors are. been holds the nodes behind them that
// others depend on, because these decide where they may go next.
type spot struct {
	at   domain.ID
	been string
}

// chance follows all visitors at once until they are at the goal or gone.
func (w *Walker) chance(start, goal domain.ID, maxSteps int, p DeviationPolicy) float64 {
	required := make(map[domain.ID]bool)
	for _, preds := range w.depPreds {
		for _, id := range preds {
			required[id] = true
		}
	}
	arrived := 0.0
	now := map[spot]float64{{at: start}: 1}
	for step := 0; step <= maxSteps && len(now) > 0; step++ {
		then := make(map[spot]float64)
		for s, share := range now {
			if s.at == goal {
				arrived += share
				continue
			}
			if share < lost {
				continue
			}
			if required[s.at] {
				s.been = remember(s.been, s.at)
			}
			visited := make(map[domain.ID]bool)
			for _, id := range strings.Split(s.been, "\x00") {
				visited[domain.ID(id)] = true
			}
			edges, total := w.eligible(s.at, visited)
			explore := 0.0
			if p.Explore {
				explore = p.Rate
				if p.Abandon {
					explore /= 2
				}
			}
			stray := 0.0
			if p.Abandon || p.Explore {
				stray = p.Rate
			}
			for _, e := range edges {
				then[spot{e.To, s.been}] += share * ((1-stray)*e.Weight/total + explore/float64(len(edges)))
			}
		}
		now = then
	}
	return arrived
}

// remember adds a node to the ones that were visited.
func remember(been string, id domain.ID) string {
	ids := strings.Split(been, "\x00")
	if slices.Contains(ids, string(id)) {
		return been
	}
	ids = append(ids, string(id))
	slices.Sort(ids)
	return strings.Join(ids, "\x00")
}
