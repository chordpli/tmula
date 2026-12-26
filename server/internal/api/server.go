// Package api is the control plane: a REST surface (plus an SSE progress
// stream) that ties the scenario engine, virtual-user runtime, safety guard
// and observation collector together so an operator can create, run, kill and
// report on experiments.
package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/runspec"
	"github.com/chordpli/tmula/server/internal/safety"
	"github.com/chordpli/tmula/server/internal/store"
)

// RunSpec re-exports runspec.RunSpec so the control plane (and cmd) can keep
// naming the type as api.RunSpec; the definition lives in the leaf runspec
// package so config producers can use it without importing api.
type RunSpec = runspec.RunSpec

// Server holds the in-memory registries and serves the control plane. The
// in-memory maps are a hot cache for live and recent runs; store is the system
// of record. When a run is absent from s.runs (evicted past the retention bound
// or gone after a restart) its report is rebuilt from store, so a finalized run
// stays reportable for as long as the store retains it.
type Server struct {
	mu      sync.Mutex
	specs   map[domain.ID]RunSpec
	runs    map[domain.ID]*runState
	store   store.Store
	adapter load.Adapter
	// shareReg owns the share-token bookkeeping behind its own mutex, decoupled
	// from s.mu (which guards run state). Share access was already localized and
	// never shared a critical section with run state, so this is behavior-preserving.
	shareReg *shareRegistry
	// runOrder records run IDs in insertion order so the retention bound can evict
	// the oldest terminal runs first.
	runOrder       []domain.ID
	defaultWorkers []string
	// importFn, when set (WithImporter), turns an uploaded log, OpenAPI document or HAR
	// recording into a RunSpec for POST /import. Injected so the api package avoids the
	// importer/scenariofile import cycle (both depend on api).
	importFn ImportFunc
	// demoFn, when set (WithDemo), starts the built-in shop for POST /demo.
	demoFn DemoFunc
	// allowedHosts are the names the console may be opened under besides localhost
	// and IP addresses (WithAllowedHosts).
	allowedHosts []string
	seq          atomic.Int64
	now          func() time.Time
	mux          *http.ServeMux
	// allowExec is the operator opt-in for the exec credential strategy (WithAllowExec).
	// It defaults to false: an exec run — which executes an arbitrary local command per
	// virtual user — is REJECTED at StartRun unless the operator explicitly enabled it,
	// because a scenario file is untrusted and merely declaring strategy:"exec" must
	// never run a command.
	allowExec bool
}

// maxRetainedRuns and maxRetainedShares bound the in-memory registries so a
// long-lived control plane cannot grow without limit. When exceeded the oldest
// TERMINAL runs (and their specs) are evicted; a running or pending run is never
// evicted, so the live set can briefly exceed the cap if every old run is still
// in flight. Shares are capped the same way, oldest-first.
const (
	maxRetainedRuns   = 1000
	maxRetainedShares = 1000
)

// Option customizes a Server at construction.
type Option func(*Server)

// WithDefaultWorkers sets gRPC worker addresses applied to any experiment whose
// own spec does not list workers. It is an operator convenience so a master can
// be launched pointing at a fixed worker pool; per-experiment Workers always win.
func WithDefaultWorkers(addrs []string) Option {
	return func(s *Server) { s.defaultWorkers = addrs }
}

// WithStore sets the persistence backend (system of record) for finalized runs.
// When unset the server defaults to an in-process store.NewMemStore(), so the
// in-memory behavior and existing tests are unchanged — now backed by a store a
// report can be rebuilt from after eviction. Pass a PostgresStore for a durable,
// shared control plane. A nil store is ignored (the default is kept).
func WithStore(st store.Store) Option {
	return func(s *Server) {
		if st != nil {
			s.store = st
		}
	}
}

// WithAllowExec enables the exec credential strategy, which runs an operator-supplied
// command per virtual user to mint a token. It is OFF by default: because a scenario
// file is UNTRUSTED, merely declaring strategy:"exec" must not execute anything — the
// operator must explicitly opt in here (the CLI exposes this as a flag). An exec
// command's egress is NOT bound by the target allowlist / rate cap, so this opt-in is
// the trust boundary.
func WithAllowExec(allow bool) Option {
	return func(s *Server) {
		s.allowExec = allow
	}
}

// NewServer builds a control-plane server using the given adapter to reach the
// system under test.
func NewServer(adapter load.Adapter, opts ...Option) *Server {
	s := &Server{
		specs:   make(map[domain.ID]RunSpec),
		runs:    make(map[domain.ID]*runState),
		store:   store.NewMemStore(),
		adapter: adapter,
		now:     time.Now,
		mux:     http.NewServeMux(),
	}
	// The registry reads s.now at call time (not a snapshot), so a test that later
	// reassigns s.now to drive share expiry is honored.
	s.shareReg = newShareRegistry(func() time.Time { return s.now() })
	// Options run after the default store is set, so WithStore can replace it.
	for _, opt := range opts {
		opt(s)
	}
	s.routes()
	return s
}

// Handler exposes the control-plane routes.
func (s *Server) Handler() http.Handler { return s.guardBrowser(s.mux) }

// maxRequestBytes bounds decoded request bodies so a huge/streaming POST cannot
// exhaust memory.
const maxRequestBytes = 4 << 20 // 4 MiB

// maxLocalPoolUsers bounds the virtual-user pool an in-process (non-distributed)
// closed run synthesizes from UserCount. The request-body limit used to cap this
// transitively — a pool shipped as one object per user hit maxRequestBytes around
// ~270k — but now that the pool is a count, an explicit ceiling keeps a tiny
// request from asking the control plane to allocate an unbounded pool (and a
// goroutine per user). A larger closed run must fan out across workers, the path
// built for that scale.
const maxLocalPoolUsers = 1_000_000

// Shutdown cancels every in-flight run and waits for their goroutines to drain,
// or until ctx is done. Call it during graceful shutdown so background runs are
// not abandoned. A run that deletes the test accounts it has made gets all the time that
// takes, because nobody else knows them. tidying, which may be nil, hears that there is one.
func (s *Server) Shutdown(ctx context.Context, tidying func()) error {
	s.mu.Lock()
	var going []*runState
	for _, rs := range s.runs {
		rs.guard.Kill("tmula is closing")
		rs.cancel()
		if rs.going() {
			going = append(going, rs)
		}
	}
	s.mu.Unlock()
	for _, rs := range going {
		select {
		case <-rs.done:
			continue
		case <-ctx.Done():
		}
		if !rs.tidies {
			return ctx.Err()
		}
		if tidying != nil {
			tidying()
		}
		<-rs.done // the last sign-ups time out, and runTeardown has an end of its own
	}
	return nil
}

func (s *Server) routes() {
	s.mux.HandleFunc("POST /experiments", s.createExperiment)
	s.mux.HandleFunc("GET /experiments/{id}", s.getExperiment)
	s.mux.HandleFunc("POST /experiments/{id}/run", s.runExperiment)
	s.mux.HandleFunc("GET /runs", s.listRuns)
	s.mux.HandleFunc("GET /runs/{id}/spec", s.getRunSpec)
	s.mux.HandleFunc("POST /runs/{id}/kill", s.killRun)
	s.mux.HandleFunc("GET /runs/{id}/report", s.getReport)
	s.mux.HandleFunc("GET /runs/{id}/report.html", s.getReportHTML)
	s.mux.HandleFunc("GET /runs/{id}/stream", s.streamRun)
	s.mux.HandleFunc("POST /runs/{id}/share", s.createShare)
	s.mux.HandleFunc("GET /reports/shared/{token}", s.getSharedReport)
	s.mux.HandleFunc("POST /import", s.handleImport)
	s.mux.HandleFunc("POST /fill", s.fillBlanks)
	s.mux.HandleFunc("POST /demo", s.startDemo)
	s.mux.HandleFunc("POST /target/check", s.checkTarget)
}

// CreateExperiment validates and registers a run spec in-process, returning the
// assigned experiment id. It is the Go-level entry point the HTTP create handler
// is built on, and the path an in-process caller (the `tmula run` CLI) uses to
// submit a spec WITHOUT a JSON round-trip — which matters because a credential
// secret carries json:"-" and so would be stripped crossing the wire; keeping the
// spec in-process preserves it. The error is a bad-request-class validation error.
func (s *Server) CreateExperiment(spec RunSpec) (domain.ID, error) {
	// Only a fixed number of visitors can be spread over several machines.
	if len(spec.Workers) == 0 && spec.Probe == nil && !spec.IsOpen() {
		spec.Workers = append([]string(nil), s.defaultWorkers...)
	}
	// Validate what will really run, but keep the spec as it was asked for: with a
	// step skipped in place, nobody could put it back later.
	ready, err := spec.Ready()
	if err != nil {
		return "", err
	}
	if err := ready.Validate(); err != nil {
		return "", err
	}
	// A closed run with no workers executes in-process and synthesizes its whole
	// pool locally, so bound it.
	if len(spec.Workers) == 0 && !spec.IsOpen() && spec.PoolSize() > maxLocalPoolUsers {
		return "", fmt.Errorf("api: closed pool of %d exceeds the in-process limit of %d; distribute across workers to run larger", spec.PoolSize(), maxLocalPoolUsers)
	}
	id := s.nextID("exp")
	spec.SetID(id)
	spec.Experiment.ID = id
	s.mu.Lock()
	s.specs[id] = spec
	s.mu.Unlock()
	return id, nil
}

// errExperimentNotFound is returned by StartRun when the experiment id is unknown,
// so the HTTP handler can map it to 404 without string-matching.
var errExperimentNotFound = errors.New("experiment not found")

// guardError wraps a safety-guard rejection (an unsafe target) so the HTTP
// handler maps it to 403 while in-process callers see the underlying cause.
type guardError struct{ err error }

func (e *guardError) Error() string { return e.err.Error() }
func (e *guardError) Unwrap() error { return e.err }

// busyError refuses a second run against a server that is being tested already. Both
// would take the load of the other for the server's doing.
type busyError struct {
	run domain.ID // the one that is going on
	error
}

func (e *busyError) Unwrap() error { return e.error }

// testingLocked finds the run that is sending requests to the same server right now. The
// caller holds s.mu.
func (s *Server) testingLocked(target string) error {
	for id, rs := range s.runs {
		rs.mu.Lock()
		same := sameServer(rs.exec.Target, target)
		rs.mu.Unlock()
		switch {
		case !same || !rs.going():
		case rs.live.sending():
			return &busyError{id, domain.Tell(
				"another run is testing this server already; two at a time would only measure each other",
				"이 서버를 시험하는 실행이 이미 돌고 있어요. 둘이 겹치면 서로의 부하를 서버 탓으로 잘못 재요")}
		default:
			return &busyError{id, domain.Tell(
				"another run is still deleting its test accounts from this server. Try again when it is done",
				"앞선 실행이 이 서버에서 시험용 계정을 아직 지우고 있어요. 다 지운 다음에 다시 해 주세요")}
		}
	}
	return nil
}

// sameServer reports whether two addresses lead to the same server, as far as their names
// tell. This computer has several names.
func sameServer(a, b string) bool { return serverOf(a) == serverOf(b) }

func serverOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return address
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if ip := net.ParseIP(host); host == "localhost" || ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		host = "localhost"
	}
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[strings.ToLower(u.Scheme)]
	}
	return net.JoinHostPort(host, port)
}

// StartRun launches the experiment identified by id and returns the new run id.
// It is the Go-level entry point the HTTP run handler is built on, and the path
// the in-process `tmula run` CLI uses so a spec carrying credential secrets never
// has to cross the wire. A missing experiment yields errExperimentNotFound; an
// unsafe target yields a *guardError; both let the handler pick the right status.
func (s *Server) StartRun(id domain.ID) (domain.ID, error) {
	s.mu.Lock()
	spec, ok := s.specs[id]
	s.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("%w: %q", errExperimentNotFound, id)
	}
	asked := spec
	spec, err := spec.Ready()
	if err != nil {
		return "", err
	}

	// Operator opt-in gate for the exec strategy: it runs an arbitrary local command per
	// virtual user, so a scenario merely DECLARING it must never execute anything. Reject
	// at StartRun — before any provider/runner — exactly like the prod-lock guard, unless
	// the operator explicitly enabled exec (WithAllowExec / the --allow-exec flag).
	if spec.CredentialPool != nil && spec.CredentialPool.Strategy == domain.CredExec && !s.allowExec {
		return "", &guardError{err: fmt.Errorf("the %q credential strategy runs an arbitrary local command per virtual user and is disabled by default; enable it explicitly with the --allow-exec flag (server WithAllowExec) before running an exec scenario (if you don't operate the engine, ask its operator to start it with --allow-exec)", domain.CredExec)}
	}

	guard, err := safety.NewGuardForEnv(spec.TargetEnv, nil, false)
	if err != nil {
		return "", &guardError{err: err}
	}
	if err := guard.AllowHost(spec.TargetEnv.BaseURL); err != nil {
		return "", &guardError{err: err}
	}

	mode := domain.RunLocal
	if len(spec.Workers) > 0 {
		mode = domain.RunDistributed
	}

	runID := s.nextID("run")
	_, after := spec.AroundTheJourney()
	ctx, cancel := context.WithCancel(context.Background())
	rs := &runState{
		exec: domain.RunExecution{
			ID: runID, ExperimentID: id, Mode: mode,
			Name: spec.Experiment.Name, Target: domain.WithoutLogin(spec.TargetEnv.BaseURL),
			Status: domain.RunRunning, StartedAt: s.now(),
			Workers: len(spec.Workers),
		},
		collector: obs.NewCollector(),
		live:      newLiveView(time.Now),
		journey:   journeyOf(spec, spec.SignIn()),
		tidies:    len(after) > 0,
		guard:     guard,
		cancel:    cancel,
		done:      make(chan struct{}),
		// Assembled before the run is registered, so they need no lock.
		staticNotes: startNotesFor(asked, spec),
	}
	s.mu.Lock()
	if err := s.testingLocked(spec.TargetEnv.BaseURL); err != nil {
		s.mu.Unlock()
		cancel()
		return "", err
	}
	s.registerRunLocked(runID, rs)
	s.enforceRunCapLocked(maxRetainedRuns)
	s.mu.Unlock()

	go s.execute(ctx, rs, spec)

	return runID, nil
}
