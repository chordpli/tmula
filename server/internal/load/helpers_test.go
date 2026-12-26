package load

import (
	"context"

	"github.com/chordpli/tmula/server/internal/domain"
)

// RunSession is Walk for tests that want the whole visit at once: one StepResult per
// request, or a single error StepResult if the walk itself fails.
func (r *Runner) RunSession(ctx context.Context, g domain.ScenarioGraph, start domain.ID, maxSteps int, user VirtualUser, seed int64, think ThinkFunc) ([]StepResult, error) {
	var results []StepResult
	err := r.Walk(ctx, Session{Graph: g, Start: start, MaxSteps: maxSteps, User: user, Seed: seed, Think: think},
		func(sr StepResult) { results = append(results, sr) })
	if err != nil {
		return nil, err
	}
	return results, nil
}
