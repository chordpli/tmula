package api

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/store"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// The documents a finished run leaves in the store next to its numbers.
const (
	docVerdict = "verdict"
	docSpec    = "spec"
	docJourney = "journey"
	docNotes   = "notes"
)

// RunSummary is one line in the list of runs.
type RunSummary struct {
	ID        domain.ID         `json:"id"`
	Name      string            `json:"name"`
	Target    string            `json:"target"`
	Status    domain.RunStatus  `json:"status"`
	Going     bool              `json:"going,omitempty"` // see Report
	StartedAt time.Time         `json:"startedAt"`
	EndedAt   *time.Time        `json:"endedAt,omitempty"`
	Outcome   verdict.Outcome   `json:"outcome,omitempty"`
	Step      domain.ID         `json:"step,omitempty"`
	StepLabel string            `json:"stepLabel,omitempty"`
	Headline  map[string]string `json:"headline,omitempty"` // per language
	Peak      *verdict.Load     `json:"peak,omitempty"`
	BrokeAt   *verdict.Load     `json:"brokeAt,omitempty"`
}

func summarize(run domain.RunExecution, a *verdict.Analysis) RunSummary {
	out := RunSummary{ID: run.ID, Name: run.Name, Target: run.Target, Status: run.Status, StartedAt: run.StartedAt, EndedAt: run.EndedAt}
	if a == nil {
		return out
	}
	out.Outcome, out.Step, out.Peak = a.Outcome, a.Step, &a.Peak
	if st := a.StepByID(a.Step); st != nil {
		out.StepLabel, out.BrokeAt = st.Label, st.BrokeAt
	}
	out.Headline = make(map[string]string, len(a.Text))
	for lang, t := range a.Text {
		out.Headline[lang] = t.Headline
	}
	return out
}

// Runs returns the latest runs, newest first: those going on in this engine and
// the finished ones in its store.
func (s *Server) Runs(limit int) ([]RunSummary, error) {
	stored, err := s.store.ListRuns(limit)
	if err != nil {
		return nil, err
	}
	out := make([]RunSummary, 0, len(stored))
	known := make(map[domain.ID]bool, len(stored))
	for _, run := range stored {
		known[run.ID] = true
		out = append(out, summarize(run, s.storedVerdict(run.ID)))
	}
	s.mu.Lock()
	live := make([]*runState, 0, len(s.runs))
	for id, rs := range s.runs {
		if !known[id] {
			live = append(live, rs)
		}
	}
	s.mu.Unlock()
	for _, rs := range live {
		var run RunSummary
		going := rs.look(func() { run = summarize(rs.exec, rs.verdict) })
		run.Going = going
		out = append(out, run)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out[:min(limit, len(out))], nil
}

// maxListedRuns bounds GET /runs.
const maxListedRuns = 200

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	limit := min(max(atoiDefault(r.URL.Query().Get("limit"), 50), 1), maxListedRuns)
	runs, err := s.Runs(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

// StoredSpec is a run spec without its secrets.
type StoredSpec struct {
	Spec RunSpec `json:"spec"`
	// Withheld names what was taken out: header and field names such as
	// Authorization or password, or "login" for a whole login setup.
	Withheld []string `json:"withheld,omitempty"`
	// ExperimentID is set while this engine still holds the complete spec, secrets
	// included, so the run can be repeated without asking for them again.
	ExperimentID domain.ID `json:"experimentId,omitempty"`
}

// SpecOf returns what a run played, without secrets.
func (s *Server) SpecOf(id domain.ID) (StoredSpec, error) {
	s.mu.Lock()
	rs := s.runs[id]
	var spec RunSpec
	var experiment domain.ID
	held := false
	if rs != nil {
		experiment = rs.plan()
		spec, held = s.specs[experiment]
	}
	s.mu.Unlock()
	if held {
		out := withoutSecrets(spec)
		out.ExperimentID = experiment
		return out, nil
	}
	var out StoredSpec
	err := s.store.Doc(id, docSpec, &out)
	return out, err
}

func (s *Server) getRunSpec(w http.ResponseWriter, r *http.Request) {
	id := domain.ID(r.PathValue("id"))
	spec, err := s.SpecOf(id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, fmt.Errorf("what run %q played is not known any more", id))
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusOK, spec)
	}
}

// persistRun writes a finished run to the store. The run itself goes last: once it
// is listed, everything about it is there.
//
// A failure is logged at ERROR, not WARN: this run's report is lost the moment it
// leaves the cache. It stays non-fatal, because the run itself went fine and is
// still on the screen.
func (s *Server) persistRun(rs *runState, spec RunSpec, exec domain.RunExecution) {
	rep := rs.report()
	rep.Run = exec
	id := exec.ID
	s.mu.Lock()
	asked, ok := s.specs[rep.Run.ExperimentID]
	s.mu.Unlock()
	if !ok {
		asked = spec // evicted meanwhile; what was played is the next best thing
	}
	saves := []struct {
		what string
		err  error
	}{
		{"experiment", s.store.SaveExperiment(spec.Experiment)},
		{"stats", s.store.SaveStats(id, rep.Stats)},
		{"findings", s.store.SaveFindings(id, rep.Findings)},
		{docSpec, s.store.SaveDoc(id, docSpec, withoutSecrets(asked))},
		{docJourney, s.store.SaveDoc(id, docJourney, rep.Journey)},
		{docNotes, s.store.SaveDoc(id, docNotes, rep.Notes)},
	}
	if rep.Verdict != nil {
		saves = append(saves, struct {
			what string
			err  error
		}{docVerdict, s.store.SaveDoc(id, docVerdict, rep.Verdict)})
	}
	saves = append(saves, struct {
		what string
		err  error
	}{"run", s.store.SaveRun(rep.Run)})
	for _, save := range saves {
		if save.err != nil {
			slog.Error("could not keep a result", "run", id, "what", save.what, "err", save.err)
		}
	}
}

func (s *Server) storedVerdict(id domain.ID) *verdict.Analysis {
	var a verdict.Analysis
	if err := s.store.Doc(id, docVerdict, &a); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slog.Warn("could not read a result", "run", id, "err", err)
		}
		return nil // a run without a verdict, or from before there were any
	}
	return &a
}
