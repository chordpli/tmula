package obs

import (
	"sync"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

// RequestObservation is one request of a run and what became of it.
type RequestObservation struct {
	APIID      domain.ID // the step it belongs to
	StatusCode int
	LatencyMs  float64
	ErrorClass string // "" for an HTTP answer, else TransportClass, TimeoutClass, "assertion", ...
	TS         time.Time

	// SessionID names the visit, and is what the target gets as X-Tmula-Session-ID.
	// UserIndex numbers the visitors: the same number always means the same steps and the
	// same inputs. Persona is the segment the visitor was drawn from,
	// "" without a mix. Only a request with a SessionID has the other two.
	SessionID string
	UserIndex int64
	Persona   string
	// Phase is the condition the request was sent under when a run compares
	// several: one visitor alone, a climbing crowd, one visitor again. Empty for a
	// run with a single phase. The verdict package gives the values their meaning.
	Phase string
	// URL is the path that was asked for, without the base URL, so failures that
	// belong to one input (a single broken item) can be told from a flaky step.
	URL string
	// Sent tells one request from another, see load.StepResult.Sent.
	Sent uint64
	// Answer is what the server wrote when it refused, see load.StepResult.Answer.
	Answer string
	// More is how many requests the target got on top of this one, see load.Response.More.
	More int
}

// Failed reports whether the request counts as an error of the target.
func (o RequestObservation) Failed() bool { return Failed(o.StatusCode, o.ErrorClass) }

// NotSent reports whether the request never left this machine.
func (o RequestObservation) NotSent() bool { return neverSent(o.ErrorClass) }

// Aggregator keeps every request of a run for the analysis.
type Aggregator struct {
	mu  sync.Mutex
	obs []RequestObservation
}

// NewAggregator returns an empty aggregator.
func NewAggregator() *Aggregator { return &Aggregator{} }

// Add records one observation (safe for concurrent use).
func (a *Aggregator) Add(o RequestObservation) {
	a.mu.Lock()
	a.obs = append(a.obs, o)
	a.mu.Unlock()
}

// Observations returns a copy of everything recorded so far, in arrival order.
func (a *Aggregator) Observations() []RequestObservation {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]RequestObservation(nil), a.obs...)
}
