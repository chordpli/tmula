package cluster

import (
	"context"
	"fmt"
	"io"
	"sync"

	"google.golang.org/grpc"

	"github.com/chordpli/tmula/server/internal/cluster/clusterpb"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// Coordinator is the master side of a distributed run. It fans a run's virtual
// users out across a fixed set of worker connections, drives RunShard on each
// concurrently, and aggregates every streamed result into one obs.Collector.
type Coordinator struct {
	workers []clusterpb.ClusterServiceClient
}

// NewCoordinator builds a Coordinator over the given worker gRPC connections.
// It accepts grpc.ClientConnInterface so callers can pass real *grpc.ClientConn
// instances or in-process bufconn dials interchangeably. At least one worker is
// required.
func NewCoordinator(conns ...grpc.ClientConnInterface) (*Coordinator, error) {
	if len(conns) == 0 {
		return nil, fmt.Errorf("cluster: coordinator needs at least one worker")
	}
	clients := make([]clusterpb.ClusterServiceClient, 0, len(conns))
	for _, cc := range conns {
		if cc == nil {
			return nil, fmt.Errorf("cluster: coordinator: nil worker connection")
		}
		clients = append(clients, clusterpb.NewClusterServiceClient(cc))
	}
	return &Coordinator{workers: clients}, nil
}

// NewCoordinatorFromClients builds a Coordinator from already-constructed
// service clients. It is the seam tests use to inject fakes.
func NewCoordinatorFromClients(clients ...clusterpb.ClusterServiceClient) (*Coordinator, error) {
	if len(clients) == 0 {
		return nil, fmt.Errorf("cluster: coordinator needs at least one worker")
	}
	cp := &Coordinator{workers: make([]clusterpb.ClusterServiceClient, len(clients))}
	copy(cp.workers, clients)
	return cp, nil
}

// WorkerCount reports how many workers the Coordinator will distribute across.
func (c *Coordinator) WorkerCount() int { return len(c.workers) }

// Distribute splits totalUsers across the registered workers, runs each shard
// concurrently, and aggregates every streamed result into a single Collector.
// It returns the aggregated obs.Stats together with every load step result (one
// per request made across all workers), so callers can both summarize and
// inspect the raw stream. Distribute blocks until all shards complete; if any
// worker fails, it returns the first error after the others have been allowed to
// finish, so no shard goroutine is leaked.
//
// This form materializes every step for the caller; a master folding a
// millions-request run into an aggregator should prefer DistributeInto, which
// streams each step to a sink and never buffers the whole run.
func (c *Coordinator) Distribute(ctx context.Context, spec ShardSpec, totalUsers int) (obs.Stats, []ShardStep, error) {
	var (
		mu    sync.Mutex
		steps []ShardStep
	)
	// The accumulating sink guards the slice because DistributeInto invokes it
	// concurrently from every shard's stream.
	stats, err := c.DistributeInto(ctx, spec, totalUsers, func(s ShardStep) {
		mu.Lock()
		steps = append(steps, s)
		mu.Unlock()
	})
	if err != nil {
		return obs.Stats{}, nil, err
	}
	return stats, steps, nil
}

// DistributeInto is Distribute without the per-run buffer: it streams each shard
// step to sink as it arrives and returns only the aggregated Collector stats, so
// a master can fold a run of arbitrary size into an aggregator at bounded memory
// instead of accumulating one ShardStep per request for the whole run. sink is
// called concurrently from every shard's receive loop, so it must be safe for
// concurrent use. It is the master-side counterpart to the worker's ResultSink.
// Like Distribute it blocks until all shards finish and returns the first worker
// error after the rest unwind.
func (c *Coordinator) DistributeInto(ctx context.Context, spec ShardSpec, totalUsers int, sink func(ShardStep)) (obs.Stats, error) {
	if err := spec.Validate(); err != nil {
		return obs.Stats{}, err
	}
	if totalUsers <= 0 {
		return obs.Stats{}, fmt.Errorf("cluster: distribute: totalUsers must be > 0")
	}

	assignments := splitUsers(totalUsers, len(c.workers))
	specs, err := encodeShares(spec, len(assignments))
	if err != nil {
		return obs.Stats{}, err
	}

	// Cancel sibling shards as soon as one fails so a doomed distributed run stops
	// hammering the SUT instead of letting the healthy workers run to completion.
	// Workers honor the streamed context, so cancellation propagates to them.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	collector := obs.NewCollector()

	var (
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
	)
	failOnce := func(err error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
		// Stop the other shards; the first error is already recorded.
		cancel()
	}

	for i, a := range assignments {
		wg.Add(1)
		go func(idx int, worker clusterpb.ClusterServiceClient, a shardAssignment) {
			defer wg.Done()
			req := &clusterpb.RunShardRequest{
				SpecJson:   specs[idx],
				UserOffset: int32(a.Offset),
				UserCount:  int32(a.Count),
				Seed:       spec.Seed,
				MaxSteps:   int32(spec.MaxSteps),
				StartNode:  string(spec.Start),
			}
			if err := runShard(ctx, idx, worker, req, collector, sink); err != nil {
				failOnce(&WorkerError{idx, err})
			}
		}(i, c.workers[i], a)
	}
	wg.Wait()

	if firstErr != nil {
		return obs.Stats{}, firstErr
	}
	return collector.Snapshot(), nil
}

// DistributeSummary fans the run's users across workers like Distribute, but asks each
// worker to add up its shard instead of streaming every request, and merges what they
// counted into the given collector. That costs the same however many requests the run
// makes, which is what lets it scale to millions. Like Distribute it blocks until every
// shard is complete and returns the first worker error, if any.
func (c *Coordinator) DistributeSummary(ctx context.Context, spec ShardSpec, totalUsers int, into *obs.Collector) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	if totalUsers <= 0 {
		return fmt.Errorf("cluster: distribute summary: totalUsers must be > 0")
	}
	assignments := splitUsers(totalUsers, len(c.workers))
	specs, err := encodeShares(spec, len(assignments))
	if err != nil {
		return err
	}

	// Cancel sibling shards on the first failure so a doomed run stops loading the
	// SUT rather than letting the healthy workers finish. Workers honor ctx.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		once     sync.Once
		firstErr error
		wg       sync.WaitGroup
	)
	for i, a := range assignments {
		wg.Add(1)
		go func(idx int, worker clusterpb.ClusterServiceClient, a shardAssignment) {
			defer wg.Done()
			counted, err := worker.RunShardSummary(ctx, &clusterpb.RunShardRequest{
				SpecJson:   specs[idx],
				UserOffset: int32(a.Offset),
				UserCount:  int32(a.Count),
				Seed:       spec.Seed,
				MaxSteps:   int32(spec.MaxSteps),
				StartNode:  string(spec.Start),
			})
			if err == nil {
				err = into.Merge(fromShardSummary(counted))
			}
			if err != nil {
				once.Do(func() { firstErr = &WorkerError{idx, err} })
				cancel()
			}
		}(i, c.workers[i], a)
	}
	wg.Wait()
	return firstErr
}

// WorkerError says which worker brought a run down.
type WorkerError struct {
	Index int // its place among those the Coordinator was given
	Err   error
}

func (e *WorkerError) Error() string { return fmt.Sprintf("cluster: worker %d: %v", e.Index+1, e.Err) }
func (e *WorkerError) Unwrap() error { return e.Err }

// encodeShares writes down what each of n workers has to do. They differ in the limits:
// those of the spec are for the run as a whole, and each worker keeps to its part of them.
func encodeShares(spec ShardSpec, n int) ([]string, error) {
	whole := spec.RateCap
	part := func(limit, i int) int {
		if limit <= 0 {
			return limit
		}
		return max(1, (limit+n-1-i)/n) // the first ones take what is left over
	}
	out := make([]string, n)
	for i := range out {
		spec.RateCap = domain.RateCap{MaxRPS: part(whole.MaxRPS, i), MaxConcurrency: part(whole.MaxConcurrency, i)}
		var err error
		if out[i], err = encodeSpec(spec); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func fromShardSummary(ps *clusterpb.ShardSummary) obs.Totals {
	status := make(map[int]int, len(ps.GetStatusCounts()))
	for code, n := range ps.GetStatusCounts() {
		status[int(code)] = int(n)
	}
	return obs.Totals{
		Total: int(ps.GetTotal()), Errors: int(ps.GetErrors()), Timeouts: int(ps.GetTimeouts()), NotSent: int(ps.GetNotSent()),
		StatusCounts: status,
		Buckets:      ps.GetHistBuckets(), Max: ps.GetHistMax(),
	}
}

// ShardStep is one request outcome reported by a worker, surfaced to the caller
// of Distribute alongside the aggregated stats.
type ShardStep struct {
	WorkerIndex int
	UserID      string
	APIID       string
	StatusCode  int
	LatencyMs   float64
	ErrorClass  string
	More        int // see load.Response.More
}

// runShard drives one worker's RunShard stream to completion, folding every
// result into the shared collector and handing it to sink as it arrives — it
// never buffers the shard. The collector is concurrency-safe, so many shards may
// record into it in parallel; sink is shared across shards too and so must be
// concurrency-safe (its callers ensure that).
func runShard(
	ctx context.Context,
	workerIndex int,
	worker clusterpb.ClusterServiceClient,
	req *clusterpb.RunShardRequest,
	collector *obs.Collector,
	sink func(ShardStep),
) error {
	stream, err := worker.RunShard(ctx, req)
	if err != nil {
		return err
	}
	for {
		res, err := stream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		collector.Record(int(res.GetStatusCode()), res.GetLatencyMs(), res.GetErrorClass())
		sink(ShardStep{
			WorkerIndex: workerIndex,
			UserID:      res.GetUserId(),
			APIID:       res.GetApiId(),
			StatusCode:  int(res.GetStatusCode()),
			LatencyMs:   res.GetLatencyMs(),
			ErrorClass:  res.GetErrorClass(),
			More:        int(res.GetMore()),
		})
	}
}
