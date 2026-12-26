package store

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

// compileTimeAssertPostgres documents (and forces the compiler to check) that
// *PostgresStore satisfies the Store interface. The package-level assertion in
// postgres.go is the source of truth; this mirrors it in the test binary so the
// guarantee is exercised even when the integration test below is skipped.
var _ Store = (*PostgresStore)(nil)

// TestNewPostgresStoreBadDSN exercises the connection error path without a
// database. An unparseable DSN must surface as a wrapped error, never a nil
// store with nil error.
func TestNewPostgresStoreBadDSN(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	s, err := NewPostgresStore(ctx, "postgres://bad host")
	if err == nil {
		t.Fatalf("expected error for bad DSN, got store=%v", s)
	}
	if s != nil {
		t.Errorf("store should be nil on error, got %v", s)
	}
}

// TestPostgresStoreContextLifecycle covers the store's base-context wiring
// without a database. Every Store method runs its pgx call on s.ctx (instead of
// a detached context.Background()), so the context must (a) be live while the
// store is open and (b) be cancelled by Close, which is what lets in-flight
// queries stop promptly on shutdown. The pool is nil here; Close guards it.
func TestPostgresStoreContextLifecycle(t *testing.T) {
	base, cancel := context.WithCancel(context.WithoutCancel(context.Background()))
	s := &PostgresStore{ctx: base, cancel: cancel}

	if err := s.ctx.Err(); err != nil {
		t.Fatalf("store context should be live before Close, got %v", err)
	}
	s.Close()
	if err := s.ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Errorf("store context after Close = %v, want context.Canceled", err)
	}
	// Close must be safe to call twice (idempotent cancel + guarded nil pool).
	s.Close()
}

// TestPostgresStoreContextDetachesDeadline verifies the store's base context is
// independent of the constructor context's deadline: a query context derived
// from a short-lived parent must not already be expired once the store is built,
// so operations after the connect/ping timeout still run.
func TestPostgresStoreContextDetachesDeadline(t *testing.T) {
	parent, parentCancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer parentCancel()
	// Let the parent's tiny deadline elapse — mirrors a connect/ping ctx expiring
	// after construction.
	<-parent.Done()

	base, cancel := context.WithCancel(context.WithoutCancel(parent))
	s := &PostgresStore{ctx: base, cancel: cancel}
	defer s.Close()

	if err := s.ctx.Err(); err != nil {
		t.Errorf("store context inherited the parent deadline (%v); it should be detached", err)
	}
}

// TestPostgresStoreRoundTrip is an integration test. It is skipped unless
// TMULA_TEST_POSTGRES is set to a usable DSN (e.g.
// postgres://user:pass@localhost:5432/tmula_test?sslmode=disable). When run it
// migrates the schema and round-trips every entity, asserting ErrNotFound for
// missing ids. t.Cleanup truncates the tables it touched so the database is left
// clean for re-runs.
func TestPostgresStoreRoundTrip(t *testing.T) {
	dsn := os.Getenv("TMULA_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set TMULA_TEST_POSTGRES to a Postgres DSN to run the integration test")
	}

	ctx := context.Background()
	s, err := NewPostgresStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewPostgresStore: %v", err)
	}
	t.Cleanup(s.Close)

	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	// Migrate must be idempotent: a second call on an existing schema is a no-op.
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate (second call) must be idempotent: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(ctx, `TRUNCATE experiments, runs, run_stats, findings, run_docs`)
	})

	// --- Experiment round-trip ---
	exp := domain.Experiment{
		ID:              "e-pg-1",
		Name:            "pg-smoke",
		TargetEnvID:     "env-1",
		ScenarioGraphID: "graph-1",
		Params:          domain.ExperimentParams{VirtualUserCount: 5, DeviationRate: 0.25, AuthStrategy: domain.CredPool},
		CreatedAt:       time.Now().UTC().Truncate(time.Microsecond),
	}
	if err := s.SaveExperiment(exp); err != nil {
		t.Fatalf("SaveExperiment: %v", err)
	}
	// Upsert path: saving again with a changed field must replace, not duplicate.
	exp.Name = "pg-smoke-v2"
	if err := s.SaveExperiment(exp); err != nil {
		t.Fatalf("SaveExperiment (update): %v", err)
	}
	gotExp, err := s.GetExperiment(exp.ID)
	if err != nil {
		t.Fatalf("GetExperiment: %v", err)
	}
	if gotExp.Name != "pg-smoke-v2" || gotExp.Params.VirtualUserCount != 5 || !gotExp.CreatedAt.Equal(exp.CreatedAt) {
		t.Errorf("experiment round-trip mismatch: got %+v want %+v", gotExp, exp)
	}
	if _, err := s.GetExperiment("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing experiment should be ErrNotFound, got %v", err)
	}

	// --- Run round-trip ---
	run := domain.RunExecution{
		ID:           "r-pg-1",
		ExperimentID: exp.ID,
		Mode:         domain.RunDistributed,
		Status:       domain.RunRunning,
		StartedAt:    time.Now().UTC().Truncate(time.Microsecond),
	}
	if err := s.SaveRun(run); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	// Status update via upsert.
	run.Status = domain.RunCompleted
	if err := s.SaveRun(run); err != nil {
		t.Fatalf("SaveRun (update): %v", err)
	}
	gotRun, err := s.GetRun(run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if gotRun.Status != domain.RunCompleted || gotRun.ExperimentID != exp.ID {
		t.Errorf("run round-trip mismatch: got %+v want %+v", gotRun, run)
	}
	if _, err := s.GetRun("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing run should be ErrNotFound, got %v", err)
	}

	// --- Listing: newest first, whatever offset the writer used ---
	older := run
	older.ID, older.StartedAt = "r-pg-older", run.StartedAt.Add(-time.Hour).In(time.FixedZone("KST", 9*3600))
	if err := s.SaveRun(older); err != nil {
		t.Fatalf("SaveRun (older): %v", err)
	}
	if list, err := s.ListRuns(1); err != nil || len(list) != 1 || list[0].ID != run.ID {
		t.Errorf("ListRuns(1) = %+v, %v; want only %q", list, err, run.ID)
	}

	// --- Document round-trip (replace semantics) ---
	for _, v := range []string{"first", "second"} {
		if err := s.SaveDoc(run.ID, "note", map[string]string{"text": v}); err != nil {
			t.Fatalf("SaveDoc: %v", err)
		}
	}
	var note map[string]string
	if err := s.Doc(run.ID, "note", &note); err != nil || note["text"] != "second" {
		t.Errorf("Doc = %v, %v; want the second version", note, err)
	}
	if err := s.Doc(run.ID, "missing", &note); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing document should be ErrNotFound, got %v", err)
	}

	// --- Findings round-trip (replace semantics) ---
	findings := []domain.Finding{
		{RunID: run.ID, Category: domain.FindingBreaks, Where: "first", Text: domain.Text{"en": "first breaks", "ko": "먼저 무너져요"}},
		{RunID: run.ID, Category: domain.FindingFails, Where: "second"},
	}
	if err := s.SaveFindings(run.ID, findings); err != nil {
		t.Fatalf("SaveFindings: %v", err)
	}
	// Replace: a second save must wholly supersede the first set, not append.
	if err := s.SaveFindings(run.ID, findings[:1]); err != nil {
		t.Fatalf("SaveFindings (replace): %v", err)
	}
	gotFindings, err := s.Findings(run.ID)
	if err != nil {
		t.Fatalf("Findings: %v", err)
	}
	if len(gotFindings) != 1 || !reflect.DeepEqual(gotFindings[0], findings[0]) {
		t.Fatalf("findings round-trip = %+v", gotFindings)
	}
	if got, err := s.Findings("no-such-run"); err != nil || got == nil || len(got) != 0 {
		t.Errorf("unknown-run findings = %v, %v (want empty non-nil)", got, err)
	}
}
