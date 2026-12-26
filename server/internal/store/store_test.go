package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

func TestExperimentCRUD(t *testing.T) {
	s := NewMemStore()
	exp := domain.Experiment{ID: "e1", Name: "smoke"}
	if err := s.SaveExperiment(exp); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := s.GetExperiment("e1")
	if err != nil || got.Name != "smoke" {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if _, err := s.GetExperiment("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing experiment should be ErrNotFound, got %v", err)
	}
	if err := s.SaveExperiment(domain.Experiment{}); err == nil {
		t.Error("empty id should error")
	}
}

func TestRunCRUD(t *testing.T) {
	s := NewMemStore()
	if err := s.SaveRun(domain.RunExecution{ID: "r1", Status: domain.RunRunning}); err != nil {
		t.Fatalf("save: %v", err)
	}
	r, err := s.GetRun("r1")
	if err != nil || r.Status != domain.RunRunning {
		t.Fatalf("get run = %+v, %v", r, err)
	}
	// Replace (status update).
	_ = s.SaveRun(domain.RunExecution{ID: "r1", Status: domain.RunCompleted})
	if r, _ := s.GetRun("r1"); r.Status != domain.RunCompleted {
		t.Errorf("run not updated: %s", r.Status)
	}
}

func TestStatsCRUD(t *testing.T) {
	s := NewMemStore()
	// Unknown run -> ErrNotFound, never a zero-value masquerading as real stats.
	if _, err := s.Stats("r1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing stats should be ErrNotFound, got %v", err)
	}
	if err := s.SaveStats("", obs.Stats{}); err == nil {
		t.Error("empty runId should error")
	}

	want := obs.Stats{Total: 20, Errors: 1, ErrorRate: 0.05, P95: 12.5, StatusCounts: map[int]int{200: 19, 500: 1}}
	if err := s.SaveStats("r1", want); err != nil {
		t.Fatalf("save stats: %v", err)
	}
	got, err := s.Stats("r1")
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	if got.Total != 20 || got.Errors != 1 || got.P95 != 12.5 || got.StatusCounts[500] != 1 {
		t.Fatalf("stats = %+v, want %+v", got, want)
	}
	// Replace.
	if err := s.SaveStats("r1", obs.Stats{Total: 99}); err != nil {
		t.Fatalf("replace stats: %v", err)
	}
	if again, _ := s.Stats("r1"); again.Total != 99 {
		t.Errorf("stats not replaced: %+v", again)
	}
}

func TestFindings(t *testing.T) {
	s := NewMemStore()
	fs := []domain.Finding{{RunID: "r1", Category: domain.FindingBreaks, Where: "pay"}}
	if err := s.SaveFindings("r1", fs); err != nil {
		t.Fatalf("save findings: %v", err)
	}
	got, _ := s.Findings("r1")
	if len(got) != 1 || got[0].Category != domain.FindingBreaks {
		t.Fatalf("findings = %+v", got)
	}
}

func TestPersistenceRoundTrip(t *testing.T) {
	s := NewMemStore()
	_ = s.SaveExperiment(domain.Experiment{ID: "e1", Name: "smoke"})
	_ = s.SaveRun(domain.RunExecution{ID: "r1", ExperimentID: "e1", Status: domain.RunCompleted})
	_ = s.SaveStats("r1", obs.Stats{Total: 20, Errors: 1, P95: 7.5, StatusCounts: map[int]int{200: 20}})
	_ = s.SaveFindings("r1", []domain.Finding{{RunID: "r1", Category: domain.FindingLimit}})

	path := filepath.Join(t.TempDir(), "snap.json")
	if err := s.SaveToFile(path); err != nil {
		t.Fatalf("save file: %v", err)
	}

	loaded := NewMemStore()
	if err := loaded.LoadFromFile(path); err != nil {
		t.Fatalf("load file: %v", err)
	}
	if e, err := loaded.GetExperiment("e1"); err != nil || e.Name != "smoke" {
		t.Errorf("loaded experiment = %+v, %v", e, err)
	}
	if r, err := loaded.GetRun("r1"); err != nil || r.Status != domain.RunCompleted {
		t.Errorf("loaded run = %+v, %v", r, err)
	}
	if st, err := loaded.Stats("r1"); err != nil || st.Total != 20 || st.P95 != 7.5 || st.StatusCounts[200] != 20 {
		t.Errorf("loaded stats = %+v, %v", st, err)
	}
	if fs, _ := loaded.Findings("r1"); len(fs) != 1 {
		t.Errorf("loaded findings = %+v", fs)
	}
}

// TestReportSnapshotRoundTrip is the report-shaped round-trip the durable control
// plane relies on: a run plus the exact run + stats + findings a report is rebuilt
// from must survive a SaveToFile/LoadFromFile cycle byte-for-byte in the numbers
// the operator sees, so a report served from a reloaded snapshot matches the live
// one.
func TestReportSnapshotRoundTrip(t *testing.T) {
	end := time.Unix(1700, 0).UTC()
	run := domain.RunExecution{
		ID: "run-7", ExperimentID: "exp-1", Mode: domain.RunDistributed,
		Status: domain.RunCompleted, StartedAt: time.Unix(1600, 0).UTC(),
		EndedAt: &end, Workers: 3,
	}
	stats := obs.Stats{
		Total: 1000, Errors: 25, Timeouts: 4, ErrorRate: 0.025,
		StatusCounts: map[int]int{200: 975, 500: 25}, P50: 5, P95: 40, P99: 95, Max: 250,
	}
	findings := []domain.Finding{
		{RunID: "run-7", Category: domain.FindingBreaks, Where: "pay", RPS: 36.4, Cause: "load", Count: 9, Calls: 20,
			Text: domain.Text{"en": "POST /pay breaks", "ko": "POST /pay 단계가 무너져요"}},
		{RunID: "run-7", Category: domain.FindingLimit, Where: "p95LatencyMs"},
	}

	src := NewMemStore()
	if err := src.SaveRun(run); err != nil {
		t.Fatalf("save run: %v", err)
	}
	if err := src.SaveStats(run.ID, stats); err != nil {
		t.Fatalf("save stats: %v", err)
	}
	if err := src.SaveFindings(run.ID, findings); err != nil {
		t.Fatalf("save findings: %v", err)
	}

	path := filepath.Join(t.TempDir(), "report.json")
	if err := src.SaveToFile(path); err != nil {
		t.Fatalf("save file: %v", err)
	}
	dst := NewMemStore()
	if err := dst.LoadFromFile(path); err != nil {
		t.Fatalf("load file: %v", err)
	}

	gotRun, err := dst.GetRun(run.ID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if gotRun.Workers != 3 || gotRun.Mode != domain.RunDistributed || gotRun.EndedAt == nil || !gotRun.EndedAt.Equal(end) {
		t.Errorf("run did not round-trip: %+v", gotRun)
	}
	gotStats, err := dst.Stats(run.ID)
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	if gotStats.Total != 1000 || gotStats.Errors != 25 || gotStats.P99 != 95 || gotStats.StatusCounts[500] != 25 {
		t.Errorf("stats did not round-trip: %+v", gotStats)
	}
	if gotFindings, _ := dst.Findings(run.ID); !reflect.DeepEqual(gotFindings, findings) {
		t.Errorf("findings did not round-trip: %+v", gotFindings)
	}
}

// TestSeveralRunsAtOnce: runs that end at the same time don't lose anything, while
// somebody looks at the list.
func TestSeveralRunsAtOnce(t *testing.T) {
	s := NewMemStore()
	const runs, docs = 16, 50
	var wg sync.WaitGroup
	for r := range runs {
		wg.Go(func() {
			id := domain.ID(fmt.Sprintf("r%d", r))
			_ = s.SaveRun(domain.RunExecution{ID: id})
			for d := range docs {
				_ = s.SaveDoc(id, fmt.Sprintf("doc%d", d), d)
				_, _ = s.ListRuns(5)
			}
		})
	}
	wg.Wait()
	if list, _ := s.ListRuns(-1); len(list) != runs {
		t.Errorf("%d runs, want %d", len(list), runs)
	}
	for r := range runs {
		for d := range docs {
			var got int
			if err := s.Doc(domain.ID(fmt.Sprintf("r%d", r)), fmt.Sprintf("doc%d", d), &got); err != nil || got != d {
				t.Fatalf("document %d of run %d = %d, %v", d, r, got, err)
			}
		}
	}
}
