package obs

import (
	"maps"
	"math"
	"sync"
)

// The error classes of a request that got no HTTP answer.
const (
	// TimeoutClass: the answer did not come in time.
	TimeoutClass = "timeout"
	// TransportClass: the connection was refused, dropped or never made.
	TransportClass = "transport"
	// IncompleteClass: the answer came and looked fine, but lacked a value that a
	// later step needs from it, such as the token of a login.
	IncompleteClass = "incomplete"
	// LoginClass: the server sent the visitor on to its login page. It answers with a
	// 200, but not to what was asked.
	LoginClass = "login"
	// FineClass: the status is one of an error, but the visitor goes on with the answer. A
	// sign-up does with a 409, which says that the account is there already.
	FineClass = "fine"
	// NotSentClass: this machine could not send it at all, for want of ports or
	// open files. It happened here, not at the target, so it is counted apart and
	// never as an error of the target.
	NotSentClass = "not-sent"
	// UnpreparedClass: it was never sent either, because a value it needs from an
	// earlier step is missing.
	UnpreparedClass = "unprepared"
)

func neverSent(class string) bool { return class == NotSentClass || class == UnpreparedClass }

// Failed reports whether a request with this outcome counts as an error of the target.
func Failed(status int, class string) bool {
	return !neverSent(class) && class != FineClass && (status >= 400 || class != "")
}

// Stats is an aggregated snapshot of observed client-side behavior.
type Stats struct {
	Total        int         `json:"total"`
	Errors       int         `json:"errors"`
	Timeouts     int         `json:"timeouts"`
	ErrorRate    float64     `json:"errorRate"`
	StatusCounts map[int]int `json:"statusCounts"`
	P50          float64     `json:"p50"`
	P95          float64     `json:"p95"`
	P99          float64     `json:"p99"`
	Max          float64     `json:"max"`
	// NotSent counts the requests that never left this machine. They are in none
	// of the numbers above.
	NotSent int `json:"notSent,omitempty"`
}

// Collector ingests per-request observations and aggregates them. It is safe for
// concurrent use by many virtual users. Latencies fold into a bounded, HDR-style
// Histogram rather than a growing slice, so a Collector's memory stays flat no
// matter how many requests a run makes (a long high-RPS run previously grew an
// unbounded []float64). It also means that what several machines collected can be
// added up, see Merge.
type Collector struct {
	mu           sync.Mutex
	lat          *Histogram
	statusCounts map[int]int
	total        int
	errors       int
	timeouts     int
	notSent      int
}

// NewCollector returns an empty collector.
func NewCollector() *Collector {
	return &Collector{lat: NewHistogram(), statusCounts: make(map[int]int)}
}

// Record ingests one request outcome.
func (c *Collector) Record(statusCode int, latencyMs float64, errorClass string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if neverSent(errorClass) {
		c.notSent++
		return
	}
	c.total++
	c.lat.Observe(sanitizeLatency(latencyMs))
	if statusCode > 0 {
		c.statusCounts[statusCode]++
	}
	if errorClass == TimeoutClass {
		c.timeouts++
	}
	if Failed(statusCode, errorClass) {
		c.errors++
	}
}

// sanitizeLatency clamps a latency that cannot meaningfully enter the percentile
// math to 0: a negative value would drag percentiles below zero and a NaN/±Inf
// would poison the aggregate. The request still counts toward total/errors/status;
// only the stored latency is fixed up.
func sanitizeLatency(latencyMs float64) float64 {
	if math.IsNaN(latencyMs) || latencyMs < 0 || math.IsInf(latencyMs, 0) {
		return 0
	}
	return latencyMs
}

// Snapshot computes the current aggregate. The returned StatusCounts is a copy.
// Quantiles read from the bounded histogram in O(buckets) — cheap enough to run
// under the lock, replacing the old O(n log n) sort of a growing slice. Max is
// tracked exactly; the percentiles carry the histogram's ~1% bucket error.
func (c *Collector) Snapshot() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := Stats{
		Total:        c.total,
		Errors:       c.errors,
		Timeouts:     c.timeouts,
		NotSent:      c.notSent,
		StatusCounts: make(map[int]int, len(c.statusCounts)),
	}
	for k, v := range c.statusCounts {
		st.StatusCounts[k] = v
	}
	if st.Total > 0 {
		st.ErrorRate = float64(st.Errors) / float64(st.Total)
	}
	if c.lat.Count() > 0 {
		// The quantiles come from buckets and may land a little above the largest
		// value there was; the maximum is exact.
		st.Max = c.lat.Max()
		st.P50 = min(c.lat.Quantile(0.50), st.Max)
		st.P95 = min(c.lat.Quantile(0.95), st.Max)
		st.P99 = min(c.lat.Quantile(0.99), st.Max)
	}
	return st
}

// Totals is everything a Collector holds, in a form that can be sent to another machine.
type Totals struct {
	Total, Errors, Timeouts, NotSent int
	StatusCounts                     map[int]int
	// Buckets and Max are the latencies, see Histogram.Buckets.
	Buckets []uint64
	Max     float64
}

// Totals returns what was recorded so far. It shares nothing with the collector.
func (c *Collector) Totals() Totals {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Totals{
		Total: c.total, Errors: c.errors, Timeouts: c.timeouts, NotSent: c.notSent,
		StatusCounts: maps.Clone(c.statusCounts),
		Buckets:      c.lat.Buckets(), Max: c.lat.Max(),
	}
}

// Merge adds what another collector recorded. It fails if that one sorts latencies into
// other buckets, as another version of tmula might.
func (c *Collector) Merge(t Totals) error {
	lat, err := LoadHistogram(t.Buckets, t.Max)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.total += t.Total
	c.errors += t.Errors
	c.timeouts += t.Timeouts
	c.notSent += t.NotSent
	for code, n := range t.StatusCounts {
		c.statusCounts[code] += n
	}
	c.lat.Merge(lat)
	return nil
}
