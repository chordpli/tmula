package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// ErrNotFound is returned when a requested entity does not exist.
var ErrNotFound = errors.New("store: not found")

// Store persists experiments, runs, metrics and findings. The local in-memory
// implementation satisfies it today; a Postgres/time-series store can satisfy
// the same interface for distributed mode without changing callers.
type Store interface {
	SaveExperiment(domain.Experiment) error
	GetExperiment(id domain.ID) (domain.Experiment, error)

	SaveRun(domain.RunExecution) error
	GetRun(id domain.ID) (domain.RunExecution, error)
	// ListRuns returns the latest runs, newest first, at most limit of them.
	ListRuns(limit int) ([]domain.RunExecution, error)

	// SaveDoc keeps a JSON document about a run under a name: its verdict, the spec
	// it played. The store does not look inside, so a new kind of document needs no
	// change here.
	SaveDoc(runID domain.ID, name string, doc any) error
	// Doc loads such a document into out, or returns ErrNotFound.
	Doc(runID domain.ID, name string, out any) error

	// SaveStats stores the final aggregate stats for a run. They are what a report
	// rebuilt from the store (after the live run state is evicted or the process
	// restarts) needs but cannot recompute from the run row alone, so a finalized
	// run persists them alongside its findings.
	SaveStats(runID domain.ID, stats obs.Stats) error
	// Stats returns the persisted aggregate for a run or ErrNotFound when none was
	// saved (e.g. a run that never reached a terminal state).
	Stats(runID domain.ID) (obs.Stats, error)

	SaveFindings(runID domain.ID, findings []domain.Finding) error
	Findings(runID domain.ID) ([]domain.Finding, error)
}

// MemStore is a dependency-free, concurrency-safe in-memory Store with optional
// JSON-file snapshots (no SQLite/cgo).
type MemStore struct {
	mu          sync.RWMutex
	experiments map[domain.ID]domain.Experiment
	runs        map[domain.ID]domain.RunExecution
	stats       map[domain.ID]obs.Stats
	findings    map[domain.ID][]domain.Finding
	docs        map[domain.ID]map[string]json.RawMessage
}

// NewMemStore returns an empty in-memory store.
func NewMemStore() *MemStore {
	return &MemStore{
		experiments: make(map[domain.ID]domain.Experiment),
		runs:        make(map[domain.ID]domain.RunExecution),
		stats:       make(map[domain.ID]obs.Stats),
		findings:    make(map[domain.ID][]domain.Finding),
		docs:        make(map[domain.ID]map[string]json.RawMessage),
	}
}

// compile-time assertion that *MemStore implements Store.
var _ Store = (*MemStore)(nil)

// SaveExperiment stores or replaces an experiment.
func (s *MemStore) SaveExperiment(e domain.Experiment) error {
	if e.ID == "" {
		return fmt.Errorf("store: experiment id is required")
	}
	s.mu.Lock()
	s.experiments[e.ID] = e
	s.mu.Unlock()
	return nil
}

// GetExperiment returns an experiment or ErrNotFound.
func (s *MemStore) GetExperiment(id domain.ID) (domain.Experiment, error) {
	s.mu.RLock()
	e, ok := s.experiments[id]
	s.mu.RUnlock()
	if !ok {
		return domain.Experiment{}, fmt.Errorf("%w: experiment %q", ErrNotFound, id)
	}
	return e, nil
}

// SaveRun stores or replaces a run.
func (s *MemStore) SaveRun(r domain.RunExecution) error {
	if r.ID == "" {
		return fmt.Errorf("store: run id is required")
	}
	s.mu.Lock()
	s.runs[r.ID] = r
	s.mu.Unlock()
	return nil
}

// GetRun returns a run or ErrNotFound.
func (s *MemStore) GetRun(id domain.ID) (domain.RunExecution, error) {
	s.mu.RLock()
	r, ok := s.runs[id]
	s.mu.RUnlock()
	if !ok {
		return domain.RunExecution{}, fmt.Errorf("%w: run %q", ErrNotFound, id)
	}
	return r, nil
}

// ListRuns returns the latest runs, newest first.
func (s *MemStore) ListRuns(limit int) ([]domain.RunExecution, error) {
	s.mu.RLock()
	out := make([]domain.RunExecution, 0, len(s.runs))
	for _, r := range s.runs {
		out = append(out, r)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.After(out[j].StartedAt)
		}
		return out[i].ID > out[j].ID
	})
	if limit >= 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// SaveDoc stores or replaces a named document about a run.
func (s *MemStore) SaveDoc(runID domain.ID, name string, doc any) error {
	if runID == "" || name == "" {
		return fmt.Errorf("store: a document needs a run id and a name")
	}
	body, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("store: marshal %s of run %q: %w", name, runID, err)
	}
	s.mu.Lock()
	if s.docs[runID] == nil {
		s.docs[runID] = make(map[string]json.RawMessage)
	}
	s.docs[runID][name] = body
	s.mu.Unlock()
	return nil
}

// Doc loads a named document about a run into out, or returns ErrNotFound.
func (s *MemStore) Doc(runID domain.ID, name string, out any) error {
	s.mu.RLock()
	body, ok := s.docs[runID][name]
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: %s of run %q", ErrNotFound, name, runID)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("store: unmarshal %s of run %q: %w", name, runID, err)
	}
	return nil
}

// SaveStats stores or replaces the aggregate stats for a run.
func (s *MemStore) SaveStats(runID domain.ID, stats obs.Stats) error {
	if runID == "" {
		return fmt.Errorf("store: stats runId is required")
	}
	s.mu.Lock()
	s.stats[runID] = stats
	s.mu.Unlock()
	return nil
}

// Stats returns a run's aggregate stats or ErrNotFound.
func (s *MemStore) Stats(runID domain.ID) (obs.Stats, error) {
	s.mu.RLock()
	st, ok := s.stats[runID]
	s.mu.RUnlock()
	if !ok {
		return obs.Stats{}, fmt.Errorf("%w: stats for run %q", ErrNotFound, runID)
	}
	return st, nil
}

// SaveFindings replaces the findings for a run.
func (s *MemStore) SaveFindings(runID domain.ID, findings []domain.Finding) error {
	if runID == "" {
		return fmt.Errorf("store: findings runId is required")
	}
	cp := make([]domain.Finding, len(findings))
	copy(cp, findings)
	s.mu.Lock()
	s.findings[runID] = cp
	s.mu.Unlock()
	return nil
}

// Findings returns a copy of the findings for a run (never nil).
func (s *MemStore) Findings(runID domain.ID) ([]domain.Finding, error) {
	s.mu.RLock()
	src := s.findings[runID]
	out := make([]domain.Finding, len(src))
	copy(out, src)
	s.mu.RUnlock()
	return out, nil
}

// snapshot is the on-disk JSON shape.
type snapshot struct {
	Experiments map[domain.ID]domain.Experiment   `json:"experiments"`
	Runs        map[domain.ID]domain.RunExecution `json:"runs"`
	Stats       map[domain.ID]obs.Stats           `json:"stats"`
	Findings    map[domain.ID][]domain.Finding    `json:"findings"`

	Docs map[domain.ID]map[string]json.RawMessage `json:"docs,omitempty"`
}

// SaveToFile writes a JSON snapshot of the store to path.
func (s *MemStore) SaveToFile(path string) error {
	s.mu.RLock()
	snap := snapshot{Experiments: s.experiments, Runs: s.runs, Stats: s.stats, Findings: s.findings, Docs: s.docs}
	data, err := json.MarshalIndent(snap, "", "  ")
	s.mu.RUnlock()
	if err != nil {
		return fmt.Errorf("store: marshal snapshot: %w", err)
	}
	if err := replaceFile(path, data); err != nil {
		return fmt.Errorf("store: write snapshot: %w", err)
	}
	return nil
}

// replaceFile writes a sibling temp file and renames it, so a crash or a full
// disk mid-write cannot truncate what was there (a rename is atomic within a file
// system). Only the owner can read it: runs name internal hosts and paths.
func replaceFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp") // 0600
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// LoadFromFile replaces the store's contents with a JSON snapshot from path.
func (s *MemStore) LoadFromFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("store: read snapshot: %w", err)
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("store: unmarshal snapshot: %w", err)
	}
	s.mu.Lock()
	s.experiments = nonNil(snap.Experiments)
	s.runs = nonNil(snap.Runs)
	s.stats = nonNil(snap.Stats)
	s.findings = nonNil(snap.Findings)
	s.docs = nonNil(snap.Docs)
	s.mu.Unlock()
	return nil
}

func nonNil[V any](m map[domain.ID]V) map[domain.ID]V {
	if m == nil {
		return make(map[domain.ID]V)
	}
	return m
}
