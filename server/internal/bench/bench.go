// Package bench measures how much load this machine can send: it lets a number of
// virtual users walk a scenario at the same time, with the very code of a real run, and
// tells how many requests per second that made.
package bench

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/obs"
)

// Options configures a single capacity run.
type Options struct {
	// BaseURL is the system-under-test root the rendered requests target.
	BaseURL string
	// Graph is the behavior frame every virtual user traverses.
	Graph domain.ScenarioGraph
	// Templates maps APITemplate ID to its callable definition. A node with an
	// empty or unknown APITemplateID is treated as a pure state (no request).
	Templates map[domain.ID]domain.APITemplate
	// Start is the node every virtual user begins from.
	Start domain.ID
	// Users is the target concurrency: the number of virtual users driven
	// simultaneously, each as its own goroutine.
	Users int
	// MaxSteps bounds how many transitions a single user takes through the graph.
	MaxSteps int
	// Timeout is the per-request transport timeout handed to the REST adapter.
	Timeout time.Duration
	// For is how long the users go on: whoever is through starts again. 0 is one visit
	// each, which on a fast machine is over before it says anything.
	For time.Duration
	// Seed picks the visits. Two runs with the same Options make the same ones, as far as
	// they get in the time.
	Seed int64
}

// Result is the measured outcome of a capacity run.
type Result struct {
	// TargetConcurrency echoes Options.Users: the concurrency the run aimed for.
	TargetConcurrency int `json:"targetConcurrency"`
	// AchievedRPS is the realized throughput: TotalRequests / wall-clock seconds.
	AchievedRPS float64 `json:"achievedRps"`
	// TotalRequests is the number of requests actually issued to the SUT.
	TotalRequests int `json:"totalRequests"`
	// DurationMs is the wall-clock duration of the run in milliseconds.
	DurationMs float64 `json:"durationMs"`
	// ErrorRate is the fraction of requests that failed (0..1), from the
	// collector: status >= 400 or a transport error.
	ErrorRate float64 `json:"errorRate"`
	// P50, P95, P99 are client-side latency percentiles in milliseconds, taken
	// from obs.Collector over every request in the run.
	P50 float64 `json:"p50"`
	P95 float64 `json:"p95"`
	P99 float64 `json:"p99"`
}

// Run lets Options.Users walk at the same time and measures what comes of it. Requests
// that fail are counted; only a scenario that cannot be walked is an error. Cancelling
// ctx ends it early, with the numbers up to then.
func Run(ctx context.Context, opts Options) (Result, error) {
	if opts.Users <= 0 {
		return Result{}, fmt.Errorf("bench: Users must be > 0, got %d", opts.Users)
	}
	if opts.Timeout <= 0 {
		return Result{}, fmt.Errorf("bench: Timeout must be > 0, got %v", opts.Timeout)
	}

	collector := obs.NewCollector()
	runner := load.NewRunner(load.NewRESTAdapter(opts.Timeout), opts.BaseURL, opts.Templates,
		load.WithResultSink(func(r load.StepResult) { collector.Record(r.Resp.StatusCode, r.Resp.LatencyMs, r.Class()) }))

	var users sync.WaitGroup
	failed := make(chan error, opts.Users)
	start := time.Now()
	for i := range opts.Users {
		users.Go(func() {
			user := []load.VirtualUser{{ID: fmt.Sprintf("vu-%d", i)}}
			for visit := 0; visit == 0 || (time.Since(start) < opts.For && ctx.Err() == nil); visit++ {
				seed := opts.Seed + int64(visit*opts.Users+i)
				if _, err := runner.Run(ctx, opts.Graph, opts.Start, opts.MaxSteps, user, seed); err != nil {
					failed <- err
					return
				}
			}
		})
	}
	users.Wait()
	elapsed := time.Since(start)
	select {
	case err := <-failed:
		return Result{}, fmt.Errorf("bench: %w", err)
	default:
	}
	stats := collector.Snapshot()

	durationMs := float64(elapsed.Microseconds()) / 1000.0
	res := Result{
		TargetConcurrency: opts.Users,
		TotalRequests:     stats.Total,
		DurationMs:        durationMs,
		ErrorRate:         stats.ErrorRate,
		P50:               stats.P50,
		P95:               stats.P95,
		P99:               stats.P99,
	}
	if seconds := elapsed.Seconds(); seconds > 0 {
		res.AchievedRPS = float64(stats.Total) / seconds
	}
	return res, nil
}
