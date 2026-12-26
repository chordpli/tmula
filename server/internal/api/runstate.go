package api

import (
	"context"
	"sync"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/safety"
	"github.com/chordpli/tmula/server/internal/verdict"
)

type runState struct {
	mu        sync.Mutex
	exec      domain.RunExecution
	collector *obs.Collector
	guard     *safety.Guard
	// live is what the run looks like at this moment, for the screen somebody is
	// watching. Its methods are concurrency-safe.
	live *liveView
	// stalls knows when this computer itself stood still.
	stalls stallWatch
	// verdict is the answer: what broke first, at what load, load or bug. It is set
	// once, when the run ends; nil while it runs, and for runs whose requests were
	// aggregated on workers.
	verdict *verdict.Analysis
	// findings are what there is to fix, set together with the verdict.
	findings []domain.Finding
	journey  *Journey // set at the start, never changed
	tidies   bool     // it deletes the accounts that it makes; set at the start as well
	cancel   context.CancelFunc
	done     chan struct{}
	// serverMetrics / metricsErr hold the post-run Prometheus correlation for a
	// run that opted in (RunSpec.Metrics): the fetched series, and the fetch
	// problem when one occurred. Both are observability-only report extras.
	serverMetrics []domain.MetricSeries
	metricsErr    string
	// bootstrap, when non-nil, is the bootstrap-signup provider+teardown for a run
	// whose credential pool provisions real accounts. It is built once in play,
	// shared with the closed/open auth paths (so prewarm, the live auth, and
	// teardown all act on the same cached identities), and its teardown is deferred
	// for the whole run. Nil for every non-bootstrap run.
	bootstrap *bootstrapAuth
	// staticNotes are remarks on the run that cannot be derived from its stats: facts
	// of the setup known before it is registered (a credential pool with fewer entries
	// than there are users), and what an open run could not send, added at its end.
	// Before the registration nobody shares the run; after it, mu guards them.
	staticNotes []domain.Text
}

// conclude stores the answer of a run and what there is to fix. a is nil when there are
// only totals to go by; more are problems that show in neither.
func (rs *runState) conclude(spec RunSpec, a *verdict.Analysis, more ...domain.Finding) {
	findings := verdict.Findings(rs.exec.ID, a, rs.collector.Snapshot(), spec.Limits)
	rs.mu.Lock()
	rs.verdict, rs.findings = a, append(findings, more...)
	rs.mu.Unlock()
}

// note adds remarks to the report of a run that is under way.
func (rs *runState) note(remarks ...domain.Text) {
	rs.mu.Lock()
	rs.staticNotes = append(rs.staticNotes, remarks...)
	rs.mu.Unlock()
}

// look reads what the lock guards and reports whether the run was still going before that.
// When it ends in between, whoever waits is told that it is going and asks again. The other
// way round they would take a run without an answer for the last word.
func (rs *runState) look(read func()) (going bool) {
	going = rs.going()
	rs.mu.Lock()
	defer rs.mu.Unlock()
	read()
	return going
}

// going reports whether the run has not come to its end yet. The status alone does not
// tell: a run that was stopped has the final one at once.
func (rs *runState) going() bool {
	if rs.done == nil {
		return false
	}
	select {
	case <-rs.done:
		return false
	default:
		return true
	}
}

func (rs *runState) snapshotStatus() (domain.RunStatus, string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.exec.Status, rs.exec.KillReason
}

// plan is the id of what the run plays. Callers may hold s.mu, since nobody takes that one
// while holding rs.mu.
func (rs *runState) plan() domain.ID {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.exec.ExperimentID
}
