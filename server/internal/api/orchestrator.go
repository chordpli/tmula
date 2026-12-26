package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/chordpli/tmula/server/internal/auth"
	"github.com/chordpli/tmula/server/internal/cluster"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/metrics"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/safety"
	"github.com/chordpli/tmula/server/internal/verdict"
	"github.com/chordpli/tmula/server/internal/workload"
)

// execute plays a run and records how it ended.
func (s *Server) execute(ctx context.Context, rs *runState, spec RunSpec) {
	defer close(rs.done)
	watching, endWatch := context.WithCancel(ctx)
	defer endWatch()
	go rs.stalls.run(watching)

	err := s.play(ctx, rs, spec)
	cut, end := ctx.Err() != nil, s.now() // what comes now is no part of the load any more
	// The accounts that the run has made for itself go first: whoever waits for it to
	// finish may end the program right after.
	rs.bootstrap.runTeardown(rs)
	rs.live.enter(phaseDone, 0)
	s.fetchServerMetrics(rs, spec, end)
	s.finalizeRun(rs, spec, cut, err)
}

// play sends the traffic of a run.
func (s *Server) play(ctx context.Context, rs *runState, spec RunSpec) error {
	// The provider is built once and shared through rs, so prewarm, the live auth and
	// the teardown all act on the same cached identities.
	boot, err := s.bootstrapAuthFor(rs, spec)
	if err != nil {
		return err
	}
	rs.bootstrap = boot
	if err := boot.tryOut(ctx); err != nil {
		return err
	}

	switch {
	case spec.Probe != nil:
		// One visitor, then a crowd, then the failed visits again.
		return s.executeProbe(ctx, rs, spec)
	case spec.IsOpen():
		rs.live.enter(string(verdict.Crowd), plannedLength(spec))
		return s.executeOpen(ctx, rs, spec)
	}
	// A fixed number of users, here or on the workers.
	rs.live.enter(string(verdict.Crowd), 0)
	switch {
	case len(spec.Workers) == 0:
		return s.executeLocal(ctx, rs, spec)
	case spec.AggregateWorkers:
		return s.executeDistributedSummary(ctx, rs, spec)
	}
	return s.executeDistributed(ctx, rs, spec)
}

// maxJudgedRequests bounds the runs that get a verdict without having asked for a
// probe. Beyond it the analysis would take longer than people wait for a report.
const maxJudgedRequests = 2_000_000

// judge works out the answer of a run without phases. It can say what broke and at what
// load; whether load or a bug did it stays open, because nobody tried the journey alone.
// It is nil when there is nothing to judge or too much. A canceled ctx means the run was
// stopped before its end.
func (rs *runState) judge(ctx context.Context, spec RunSpec, agg *obs.Aggregator, turnedAway int) *verdict.Analysis {
	seen := agg.Observations()
	if len(seen) == 0 || len(seen) > maxJudgedRequests {
		return nil
	}
	in := verdictInput(spec, spec.CallsPerVisit(), seen)
	in.CutShort = ctx.Err() != nil
	in.TurnedAway = turnedAway
	in.Stalls = rs.stalls.seen()
	a := verdict.Analyze(in)
	return &a
}

// plannedLength is how long a run without phases is going to send traffic, 0 when
// it lasts as long as its users take.
func plannedLength(spec RunSpec) time.Duration {
	if !spec.IsOpen() {
		return 0
	}
	return time.Duration(spec.Workload.DurationSeconds) * time.Second
}

// finalizeRun stamps the end time and final status of a run, then persists the
// finished run to the store so its report survives eviction from the in-memory
// cache and a process restart. cut says that the run was stopped before its end.
func (s *Server) finalizeRun(rs *runState, spec RunSpec, cut bool, err error) {
	end := s.now()
	rs.mu.Lock()
	exec := rs.exec
	rs.mu.Unlock()
	exec.EndedAt = &end
	switch {
	case exec.Status == domain.RunKilled:
		// already marked by killRun
	case cut:
		exec.Status = domain.RunKilled
	case err != nil:
		exec.Status = domain.RunFailed
		exec.KillReason, exec.KillText = err.Error(), domain.InWords(err)
	default:
		exec.Status = domain.RunCompleted
	}
	s.persistRun(rs, spec, exec)
	// This comes last: whoever waits for it reads the report next, or ends the program.
	rs.mu.Lock()
	rs.exec = exec
	rs.mu.Unlock()
}

// fetchServerMetrics asks Prometheus what the scenario wants to know of the time between
// the start of the run and end, when the load was over. The answer is only shown, not kept
// with the result, and what goes wrong is told beside it: the run stands all the same.
//
// It has a context and a guard of its own, because those of the run are closed for good
// once somebody has stopped it. Most likely that is when they want to see what the server
// went through. The allowlist is the same.
func (s *Server) fetchServerMetrics(rs *runState, spec RunSpec, end time.Time) {
	if spec.Metrics == nil {
		return
	}
	guard, err := safety.NewGuardForEnv(spec.TargetEnv, nil, false)
	if err == nil {
		err = guard.AllowHost(spec.Metrics.PrometheusURL)
	}
	if err != nil {
		rs.mu.Lock()
		rs.metricsErr = err.Error()
		rs.mu.Unlock()
		return
	}

	rs.mu.Lock()
	start := rs.exec.StartedAt
	rs.mu.Unlock()

	// 15s caps how long a slow Prometheus can hold up finalize (and with it a
	// graceful shutdown); each query is additionally bounded by the metrics
	// client's own per-request timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	series, err := metrics.Fetch(ctx, *spec.Metrics, start, end)
	rs.mu.Lock()
	rs.serverMetrics = series
	if err != nil {
		rs.metricsErr = err.Error()
		slog.Warn("server metrics fetch incomplete", "run", rs.exec.ID, "err", err)
	}
	rs.mu.Unlock()
}

// openAuth builds how the visitors of an open run sign in. When a credential pool
// is set each arrival gets a credential by its global index; nil leaves visits
// unauthenticated. The login strategy takes the holder/refresh seam instead: each
// arrival logs in and is seeded a live holder + refresh closure keyed by its arrival
// index, mirroring the closed path.
func (s *Server) openAuth(ctx context.Context, rs *runState, spec RunSpec) (auth.Provider, workload.WireAuthFunc, error) {
	login, err := s.loginAuthFor(rs, spec)
	if err != nil {
		return nil, nil, err
	}
	if login != nil {
		// A probe finds out with its first visitor that nobody gets in, and says so in
		// its answer. Any other run is better not started then.
		if spec.Probe == nil || login.shared {
			if err := login.Prewarm(ctx, 1); err != nil {
				return nil, nil, err
			}
		}
		return nil, login.arrive, nil
	}
	if rs.bootstrap != nil {
		// Bootstrap-signup: the provider signs up for account number i the first time a
		// visitor comes with it, and whoever comes with it again reuses the account. It is
		// the same provider play deferred teardown on, so every provisioned account is
		// deprovisioned afterward.
		return rs.bootstrap.provider, nil, nil
	}
	provider, err := spec.CredentialProvider()
	return provider, nil, err
}

// visitorOptions describes the visitors of an open run: what they walk, how they
// pace themselves and how they sign in.
func (s *Server) visitorOptions(rs *runState, spec RunSpec, provider auth.Provider, wireAuth workload.WireAuthFunc) workload.Options {
	user := load.VirtualUser{ID: "user"}
	if len(spec.Users) > 0 {
		user = spec.Users[0]
	}
	return workload.Options{
		Graph:    spec.Graph,
		Start:    spec.Start,
		MaxSteps: spec.MaxSteps,
		Model:    *spec.Workload,
		User:     user,
		Seed:     spec.Seed,
		// Feed the run's own collector so the SSE stream reports live progress
		// while the open run is still generating traffic, not just at the end.
		Collector: rs.collector,
		// Persona mix: drives a weighted blend of entry points and pacing.
		Segments: spec.Segments,
		// Auth, when non-nil, makes each session authenticate as a distinct
		// principal (a pool wraps around its entries), see workload.Options.SignIn.
		Auth: provider,
		// WireAuth, when non-nil (the login strategy), seeds each arrival a live
		// credential holder plus a refresh closure for the same account, so a mid-run
		// 401 re-acquires that session's token. Mutually exclusive with Auth.
		WireAuth: wireAuth,
	}
}

// executeOpen runs the experiment with the open (arrival-rate) workload model: the
// scheduler generates user sessions over time.
func (s *Server) executeOpen(ctx context.Context, rs *runState, spec RunSpec) error {
	provider, wireAuth, err := s.openAuth(ctx, rs, spec)
	if err != nil {
		return err
	}
	rs.live.describe(domain.Probe{}, spec.RequestsPerVisit())
	opts := s.visitorOptions(rs, spec, provider, wireAuth)
	opts.Aggregator = obs.NewAggregator()
	opts.Visitors = &rs.live.visitors
	res, err := workload.New(s.runnerFor(rs, spec)).Run(ctx, opts)
	if err != nil {
		return err
	}
	rs.conclude(spec, rs.judge(ctx, spec, opts.Aggregator, res.Dropped), rs.missing(spec, res)...)
	return nil
}

// missing notes which visits of an open run could not be sent: those that could not sign
// in, and those turned away because too many were already open. Both are invisible
// otherwise, and the run would report the survivors as healthy. When a good part of the
// visitors never signed in, that is a problem of its own.
func (rs *runState) missing(spec RunSpec, res workload.Result) []domain.Finding {
	if res.Dropped > 0 {
		all, open := res.Dropped+res.Launched, spec.Workload.MaxConcurrency
		rs.note(domain.Text{
			domain.English: fmt.Sprintf("%d of %d visits were not sent, because %d were open already.", res.Dropped, all, open),
			domain.Korean:  fmt.Sprintf("방문 %d번 중 %d번은 보내지 못했어요. 이미 %d개가 열려 있었어요.", all, res.Dropped, open),
		})
	}
	if res.SetupErrors == 0 {
		return nil
	}
	rs.note(signInNote(res.SetupErrors, res.Launched, res.FirstSetupError))
	if float64(res.SetupErrors) <= signInTolerance*float64(res.Launched) {
		return nil
	}
	return []domain.Finding{signInFinding(rs.exec.ID, res.SetupErrors, res.Launched)}
}

// runnerFor builds the load.Runner for a run: always guarded by the run's
// safety policy, and wired to the live view. Extra options (e.g. a WithResultSink
// that folds each result into the collector incrementally) are appended last so
// callers can layer on behavior without duplicating the guard/event-sink wiring.
func (s *Server) runnerFor(rs *runState, spec RunSpec, extra ...load.RunnerOption) *load.Runner {
	opts := s.baseRunnerOptions(rs, spec)
	if spec.Workload != nil {
		// Closed-model think time: Run paces each user from the workload model's
		// range. The open path is unaffected — its scheduler passes think to
		// RunSession explicitly, and the runner-level value applies only to Run.
		opts = append(opts, load.WithThinkTime(spec.Workload.ThinkTime))
	}
	opts = append(opts, load.WithEventSink(rs.live.saw))
	opts = append(opts, extra...)
	return load.NewRunner(s.adapter, spec.TargetEnv.BaseURL, spec.Templates, opts...)
}

// baseRunnerOptions are what every request of a run obeys, however it is sent.
func (s *Server) baseRunnerOptions(rs *runState, spec RunSpec) []load.RunnerOption {
	return []load.RunnerOption{
		load.WithGuard(rs.guard),
		load.WithSkipTLSVerify(spec.TargetEnv.SkipTLSVerify),
		load.WithCorrelationIDs(rs.exec.ID, scenarioIDForSpec(spec)),
		// The experiment's deviation rate flows into every session's walk (both
		// the closed Run fan-out and the open scheduler's visits); 0 — the
		// default — leaves the weighted happy path untouched.
		load.WithDeviation(spec.Experiment.Params.DeviationRate),
	}
}

// soloRunner sends the visits of a probe that are walked alone.
func (s *Server) soloRunner(rs *runState, spec RunSpec) *load.Runner {
	opts := append(s.baseRunnerOptions(rs, spec),
		load.WithEventSink(rs.live.saw),
		load.WithPatience(time.Duration(spec.Probe.PatienceSeconds)*time.Second))
	return load.NewRunner(s.adapter, spec.TargetEnv.BaseURL, spec.Templates, opts...)
}

// executeLocal runs a fixed number of users in this process, folding each step into the
// run's collector and aggregator as it completes. The result sink fires from many
// session goroutines at once; both are safe for that. Each observation is stamped with
// the moment its request completed.
func (s *Server) executeLocal(ctx context.Context, rs *runState, spec RunSpec) error {
	agg := obs.NewAggregator()
	sink := func(res load.StepResult) {
		o := workload.Observe(res, "", "", spec.Seed, s.now())
		rs.collector.Record(o.StatusCode, o.LatencyMs, o.ErrorClass)
		agg.Add(o)
	}
	// Wiring the sink at construction makes the Runner stream each result into the
	// collector + aggregator and return nothing, so a huge in-process run never
	// buffers its results. closedUsers synthesizes the pool from UserCount when the
	// client sent only a count (the large-run path), or returns the explicit pool.
	users, err := s.authenticateClosedUsers(ctx, rs, spec)
	if err != nil {
		return err
	}
	runner := s.runnerFor(rs, spec, load.WithResultSink(sink))
	_, err = runner.Run(ctx, spec.Graph, spec.Start, spec.MaxSteps, users, spec.Seed)
	rs.conclude(spec, rs.judge(ctx, spec, agg, 0))
	return err
}

// authenticateClosedUsers materializes the closed-model pool and, when the spec
// carries a credential pool, assigns each user the credential keyed by its index
// so user i always authenticates as Acquire(i) (a pool wraps around its entries).
// With no credential pool it returns the pool unchanged (every user
// unauthenticated), so a run without auth is byte-for-byte what it was before.
// The pool provider's Acquire is pure, so the per-user assignment is deterministic
// and independent of the seeded traversal.
//
// The login (CredLogin) strategy takes a separate seam: it mints a token per user
// up front (Prewarm) and seeds each user a live CredentialHolder plus a refresh
// closure, so a mid-run 401 re-acquires that user's token. The static-pool path is
// untouched — every static user keeps Holder==nil and renders Cred directly.
func (s *Server) authenticateClosedUsers(ctx context.Context, rs *runState, spec RunSpec) ([]load.VirtualUser, error) {
	users := spec.ClosedUsers()

	// Bootstrap-signup strategy: provision one real account per user up front
	// (prewarmed under the rate cap) and assign each user the credential its index
	// was provisioned with. The provider is the one execute built and stored on rs,
	// so the deferred teardown deprovisions exactly these identities. Like the static
	// pool, each user renders Cred directly (Holder==nil) — bootstrap credentials do
	// not refresh mid-run.
	if rs.bootstrap != nil {
		if err := rs.bootstrap.Prewarm(ctx, len(users)); err != nil {
			return nil, err
		}
		for i := range users {
			cred, err := rs.bootstrap.provider.Acquire(ctx, i)
			if err != nil {
				return nil, fmt.Errorf("api: provision bootstrap account for user %d: %w", i, err)
			}
			users[i].Cred = cred
		}
		return users, nil
	}

	// Login strategy: holder + refresh per user, minted from the login flow.
	if login, err := s.loginAuthFor(rs, spec); err != nil {
		return nil, err
	} else if login != nil {
		if err := login.Prewarm(ctx, len(users)); err != nil {
			return nil, err
		}
		for i := range users {
			holder, refresh, err := login.seed(ctx, i)
			if err != nil {
				return nil, fmt.Errorf("api: mint login token for user %d: %w", i, err)
			}
			users[i].Holder = holder
			users[i].Refresh = refresh
		}
		return users, nil
	}

	provider, err := spec.CredentialProvider()
	if err != nil {
		return nil, err
	}
	if provider == nil {
		return users, nil
	}
	for i := range users {
		cred, err := provider.Acquire(ctx, i)
		if err != nil {
			return nil, fmt.Errorf("api: acquire credential for user %d: %w", i, err)
		}
		users[i].Cred = cred
	}
	return users, nil
}

// executeDistributed dials each worker, fans the run's virtual users out across them via
// a cluster.Coordinator, and feeds the results into the same collector and aggregator the
// local path uses, so a run is judged the same way wherever its requests come from.
func (s *Server) executeDistributed(ctx context.Context, rs *runState, spec RunSpec) error {
	conns, closeAll, err := dialWorkers(spec.Workers)
	if err != nil {
		return err
	}
	defer closeAll()

	coord, err := cluster.NewCoordinator(conns...)
	if err != nil {
		return fmt.Errorf("api: build coordinator: %w", err)
	}

	agg := obs.NewAggregator()
	// The sink fires concurrently from the receive loop of every shard. A request is
	// stamped with the moment its result arrived here. The coordinator splits the pool by
	// count and each worker makes up its own shard of users, so only a number crosses.
	sink := func(st cluster.ShardStep) {
		rs.collector.Record(st.StatusCode, st.LatencyMs, st.ErrorClass)
		o := obs.RequestObservation{
			APIID:      domain.ID(st.APIID),
			StatusCode: st.StatusCode,
			LatencyMs:  st.LatencyMs,
			ErrorClass: st.ErrorClass,
			TS:         s.now(),
			More:       st.More,
		}
		// Workers name every user after its place in the whole pool, which is what tells
		// the visitors apart.
		if idx, ok := globalUserIndex(st.UserID); ok {
			o.SessionID = st.UserID
			o.UserIndex = idx
		}
		agg.Add(o)
	}
	_, err = coord.DistributeInto(ctx, shardSpecFor(spec, rs.exec.ID), spec.PoolSize(), sink)
	if err != nil && ctx.Err() == nil {
		// Part of the load never came, so "it held" would be a guess.
		return workerFailed(spec.Workers, err)
	}
	rs.conclude(spec, rs.judge(ctx, spec, agg, 0))
	return err
}

// workerFailed tells which of the workers brought a run down.
func workerFailed(workers []string, err error) error {
	var failed *cluster.WorkerError
	if !errors.As(err, &failed) || failed.Index >= len(workers) {
		return err
	}
	addr, why := workers[failed.Index], failed.Err
	if said, ok := status.FromError(why); ok {
		why = errors.New(said.Message())
		if said.Code() == codes.Unavailable {
			return domain.Tell(
				fmt.Sprintf("the worker at %s can't be reached any more, and part of the load is gone with it, so there is no result: %s", addr, said.Message()),
				fmt.Sprintf("워커 %s와 연결이 끊겼어요. 부하의 일부가 빠져서 결과를 낼 수 없어요. (%s)", addr, said.Message()))
		}
	}
	return domain.TellWhy(
		fmt.Sprintf("the worker at %s gave up, so there is no result: ", addr),
		fmt.Sprintf("워커 %s가 끝까지 보내지 못해서 결과를 낼 수 없어요. ", addr), why)
}

// executeDistributedSummary runs a distributed experiment in which each worker adds up its
// own shard, so no single request crosses the network. That is what bounds the cost at
// huge volumes, and why nobody can say afterwards in which step something went wrong.
func (s *Server) executeDistributedSummary(ctx context.Context, rs *runState, spec RunSpec) error {
	conns, closeAll, err := dialWorkers(spec.Workers)
	if err != nil {
		return err
	}
	defer closeAll()

	coord, err := cluster.NewCoordinator(conns...)
	if err != nil {
		return fmt.Errorf("api: build coordinator: %w", err)
	}
	if err := coord.DistributeSummary(ctx, shardSpecFor(spec, rs.exec.ID), spec.PoolSize(), rs.collector); err != nil {
		return workerFailed(spec.Workers, err)
	}
	rs.conclude(spec, nil)
	return nil
}

// dialWorkers opens an insecure gRPC client connection to each worker address
// and returns the connections plus a single closer that shuts them all down. On
// any dial failure it closes whatever it already opened and returns the error,
// so callers never leak a half-open set.
func dialWorkers(addrs []string) ([]grpc.ClientConnInterface, func(), error) {
	conns := make([]grpc.ClientConnInterface, 0, len(addrs))
	closers := make([]func() error, 0, len(addrs))
	closeAll := func() {
		for _, c := range closers {
			_ = c()
		}
	}
	for _, addr := range addrs {
		conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			closeAll()
			return nil, nil, fmt.Errorf("api: dial worker %q: %w", addr, err)
		}
		conns = append(conns, conn)
		closers = append(closers, conn.Close)
	}
	return conns, closeAll, nil
}

// shardSpecFor maps a control-plane RunSpec onto the cluster.ShardSpec shipped
// to each worker. The per-worker user partition is computed by the Coordinator,
// so only the run-wide fields cross here.
func shardSpecFor(spec RunSpec, runID domain.ID) cluster.ShardSpec {
	// Closed-model think time travels with the shard when a workload model was
	// supplied (a distributed spec is never open — Validate refuses that), so a
	// worker paces its users exactly like a local run.
	var think domain.ThinkTime
	if spec.Workload != nil {
		think = spec.Workload.ThinkTime
	}
	// Distributed auth: a source-backed credential pool ships its reference-only
	// CredentialSourceRef (file/env + format, never a secret) so each worker
	// resolves its own slice locally and assigns by global index. Validate has
	// already confirmed that an authenticated distributed run carries a source (not
	// inline entries, not bootstrap/login) — those are rejected with workers — so a
	// non-nil Source here is always a usable shared reference. A nil pool or an
	// inline pool leaves CredentialSource nil (the latter never reaches here).
	var credSource *domain.CredentialSourceRef
	if spec.CredentialPool != nil && spec.CredentialPool.Source != nil {
		ref := *spec.CredentialPool.Source
		credSource = &ref
	}
	// Distributed mint: ship the mint spec (alg/ttl/templates + the NON-SECRET key
	// reference) so each worker resolves the key locally and self-issues per global
	// index. The resolved key is json:"-", so only the reference crosses. Validate
	// has confirmed a mint+workers pool is allowed (the key is deployed per node).
	var mintSpec *domain.MintSpec
	if spec.CredentialPool != nil && spec.CredentialPool.Strategy == domain.CredMint && spec.CredentialPool.Mint != nil {
		m := *spec.CredentialPool.Mint
		mintSpec = &m
	}
	return cluster.ShardSpec{
		RunID:         runID,
		ScenarioID:    scenarioIDForSpec(spec),
		Graph:         spec.Graph,
		Templates:     spec.Templates,
		TargetBaseURL: spec.TargetEnv.BaseURL,
		SkipTLSVerify: spec.TargetEnv.SkipTLSVerify,
		Start:         spec.Start,
		MaxSteps:      spec.MaxSteps,
		Seed:          spec.Seed,
		// Ship the experiment's deviation rate so each worker's sessions deviate
		// exactly as a local run would.
		DeviationRate: spec.Experiment.Params.DeviationRate,
		ThinkTime:     think,
		// Ship the safety policy so each worker enforces the same allowlist and
		// rate/concurrency cap on the target it was handed.
		Allowlist: spec.TargetEnv.Allowlist,
		RateCap:   spec.TargetEnv.RateCap,
		EnvClass:  spec.TargetEnv.EnvClass,
		// Ship the reference-only credential source (never a secret) so an
		// authenticated distributed run fans out by global index.
		CredentialSource: credSource,
		// Ship the mint spec (key REFERENCE only, never the key) so a mint run fans
		// out: each worker resolves the key locally and self-issues per global index.
		Mint: mintSpec,
	}
}

// globalUserIndex extracts the place in the whole pool from the id a worker gave a user,
// "user-<index>" (cluster's buildUsers). It reports false for any other id.
func globalUserIndex(userID string) (int64, bool) {
	const prefix = "user-"
	if !strings.HasPrefix(userID, prefix) {
		return 0, false
	}
	idx, err := strconv.ParseInt(userID[len(prefix):], 10, 64)
	if err != nil || idx < 0 {
		return 0, false
	}
	return idx, true
}

func scenarioIDForSpec(spec RunSpec) domain.ID {
	if spec.Graph.ID != "" {
		return spec.Graph.ID
	}
	return spec.Experiment.ScenarioGraphID
}
