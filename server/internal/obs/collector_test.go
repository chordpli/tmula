package obs

import (
	"math"
	"reflect"
	"sync"
	"testing"
)

func TestPercentilesApprox(t *testing.T) {
	c := NewCollector()
	// latencies 1..100 ms, all 200 OK.
	for i := 1; i <= 100; i++ {
		c.Record(200, float64(i), "")
	}
	s := c.Snapshot()
	// Percentiles come from the bounded HDR histogram, so they land within its
	// ~1% relative bucket error of the true value rather than exactly on it.
	approx := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > want*0.02 {
			t.Errorf("%s = %v, want ~%v (within 2%%)", name, got, want)
		}
	}
	approx("p50", s.P50, 50)
	approx("p95", s.P95, 95)
	approx("p99", s.P99, 99)
	// Max is tracked exactly, not bucketed.
	if s.Max != 100 {
		t.Errorf("max = %v, want 100 (exact)", s.Max)
	}
}

// TestRecordSanitizesLatency feeds non-finite and negative latencies alongside
// good ones. A NaN makes sort order undefined and a negative value would drag
// percentiles below zero, so Record must clamp them to 0 before storing. The
// request still counts toward total/errors, only the stored latency is fixed.
func TestRecordSanitizesLatency(t *testing.T) {
	c := NewCollector()
	c.Record(200, 10, "")
	c.Record(200, math.NaN(), "")
	c.Record(200, 20, "")
	c.Record(200, -5, "")
	c.Record(200, math.Inf(1), "")
	c.Record(200, math.Inf(-1), "")

	s := c.Snapshot()
	if s.Total != 6 {
		t.Fatalf("total = %d, want 6", s.Total)
	}
	// Every percentile and the max must be finite and non-negative despite the
	// poisoned inputs.
	for _, p := range []struct {
		name string
		val  float64
	}{{"p50", s.P50}, {"p95", s.P95}, {"p99", s.P99}, {"max", s.Max}} {
		if math.IsNaN(p.val) || math.IsInf(p.val, 0) {
			t.Errorf("%s = %v, want finite", p.name, p.val)
		}
		if p.val < 0 {
			t.Errorf("%s = %v, want non-negative", p.name, p.val)
		}
	}
	// The two finite good samples (10, 20) survive; the rest clamp to 0, so the
	// max stays the largest real latency.
	if s.Max != 20 {
		t.Errorf("max = %v, want 20", s.Max)
	}
}

func TestErrorRateAndTimeouts(t *testing.T) {
	c := NewCollector()
	c.Record(200, 10, "")
	c.Record(200, 12, "")
	c.Record(500, 30, "")              // error (5xx)
	c.Record(0, 0, TimeoutClass)       // error + timeout
	c.Record(404, 5, "")               // error (4xx)
	c.Record(0, 0, "connection reset") // error (transport)

	s := c.Snapshot()
	if s.Total != 6 {
		t.Fatalf("total = %d, want 6", s.Total)
	}
	if s.Errors != 4 {
		t.Errorf("errors = %d, want 4", s.Errors)
	}
	if s.Timeouts != 1 {
		t.Errorf("timeouts = %d, want 1", s.Timeouts)
	}
	if got, want := s.ErrorRate, 4.0/6.0; got < want-1e-9 || got > want+1e-9 {
		t.Errorf("errorRate = %v, want %v", got, want)
	}
}

func TestStatusDistribution(t *testing.T) {
	c := NewCollector()
	c.Record(200, 1, "")
	c.Record(200, 1, "")
	c.Record(503, 1, "")
	s := c.Snapshot()
	if s.StatusCounts[200] != 2 || s.StatusCounts[503] != 1 {
		t.Fatalf("status counts = %v", s.StatusCounts)
	}
	// Snapshot returns a copy: mutating it must not affect the collector.
	s.StatusCounts[200] = 999
	if c.Snapshot().StatusCounts[200] != 2 {
		t.Error("snapshot StatusCounts should be a copy")
	}
}

func TestEmptySnapshot(t *testing.T) {
	s := NewCollector().Snapshot()
	if s.Total != 0 || s.ErrorRate != 0 || s.P95 != 0 {
		t.Fatalf("empty snapshot not zero-valued: %+v", s)
	}
}

func TestConcurrentRecord(t *testing.T) {
	c := NewCollector()
	const goroutines, each = 20, 100
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				c.Record(200, float64(i%50), "")
			}
		}()
	}
	wg.Wait()
	if got := c.Snapshot().Total; got != goroutines*each {
		t.Fatalf("total = %d, want %d", got, goroutines*each)
	}
}

func TestUnsentRequestsAreCountedApart(t *testing.T) {
	c := NewCollector()
	c.Record(200, 10, "")
	for i := 0; i < 9; i++ {
		c.Record(0, 0, NotSentClass)
	}
	if st := c.Snapshot(); st.Total != 1 || st.Errors != 0 || st.P50 < 9 || st.NotSent != 9 {
		t.Errorf("unsent requests leaked into the numbers: %+v", st)
	}
}

func TestPercentilesNeverExceedTheMaximum(t *testing.T) {
	// The histogram answers with the upper edge of a bucket, which may lie above
	// every value that was seen: "p99 101 ms, max 100 ms".
	for _, ms := range []float64{0.4, 7, 33.3, 100, 1234, 29999} {
		c := NewCollector()
		c.Record(200, ms, "")
		st := c.Snapshot()
		if st.Max != ms || st.P50 > ms || st.P95 > ms || st.P99 > ms {
			t.Errorf("one answer after %v ms: p50 %v, p95 %v, p99 %v, max %v", ms, st.P50, st.P95, st.P99, st.Max)
		}
	}
}

func TestRequestsNeverSentAreNotErrors(t *testing.T) {
	c := NewCollector()
	c.Record(200, 5, "")
	c.Record(0, 0, NotSentClass)
	c.Record(0, 0, UnpreparedClass)
	c.Record(200, 5, IncompleteClass)
	if st := c.Snapshot(); st.Total != 2 || st.Errors != 1 || st.NotSent != 2 {
		t.Errorf("got %+v, want 2 requests, 1 of them bad, and 2 never sent", st)
	}
}

func TestWhatCountsAsAnError(t *testing.T) {
	for class, want := range map[string]bool{"": true, NotSentClass: false, UnpreparedClass: false, TimeoutClass: true} {
		if got := (RequestObservation{StatusCode: 401, ErrorClass: class}).Failed(); got != want {
			t.Errorf("a 401 with class %q: failed = %v, want %v, the same as in the totals", class, got, want)
		}
	}
}

func TestWhatSeveralMachinesCollectedAddsUp(t *testing.T) {
	whole, one, two := NewCollector(), NewCollector(), NewCollector()
	for i := 1; i <= 4000; i++ {
		status, class := 200, ""
		switch {
		case i%10 == 0:
			status = 503
		case i%33 == 0:
			status, class = 0, TimeoutClass
		case i%51 == 0:
			status, class = 0, NotSentClass
		}
		part := one
		if i%3 == 0 {
			part = two
		}
		part.Record(status, float64(i), class)
		whole.Record(status, float64(i), class)
	}
	sum := NewCollector()
	for _, c := range []*Collector{one, two} {
		if err := sum.Merge(c.Totals()); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := sum.Snapshot(), whole.Snapshot(); !reflect.DeepEqual(got, want) {
		t.Errorf("the parts add up to\n%+v, the whole is\n%+v", got, want)
	}
	// Adding must not have changed the parts, nor may they share a map with the sum.
	sum.Record(200, 1, "")
	if got := one.Snapshot().StatusCounts[200] + two.Snapshot().StatusCounts[200]; got != whole.Snapshot().StatusCounts[200] {
		t.Errorf("the parts changed: %d answers with 200", got)
	}
}

func TestLatenciesInOtherBucketsAreRefused(t *testing.T) {
	c := NewCollector()
	if err := c.Merge(Totals{Total: 3, Buckets: []uint64{1, 2}, Max: 5}); err == nil {
		t.Error("two buckets cannot be told apart from the ones used here, and were taken")
	}
	if st := c.Snapshot(); st.Total != 0 {
		t.Errorf("half of it was added all the same: %+v", st)
	}
	if err := c.Merge(NewCollector().Totals()); err != nil {
		t.Errorf("a machine without a request has nothing to add, got %v", err)
	}
}

func TestTotalsCanBeReadWhileRequestsComeIn(t *testing.T) {
	src, dst := NewCollector(), NewCollector()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				src.Record(200, 3, "")
			}
		}
	}()
	for i := 0; i < 200; i++ {
		if err := dst.Merge(src.Totals()); err != nil { // the race detector is the judge here
			t.Error(err)
		}
	}
	close(stop)
	<-done
}
