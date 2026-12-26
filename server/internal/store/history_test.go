package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

func open(t *testing.T, dir string, keep int) *History {
	t.Helper()
	h, err := OpenHistory(dir, keep)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func save(t *testing.T, h *History, id domain.ID, at time.Time) {
	t.Helper()
	for _, err := range []error{
		h.SaveRun(domain.RunExecution{ID: id, Status: domain.RunCompleted, StartedAt: at}),
		h.SaveStats(id, obs.Stats{Total: 7}),
		h.SaveFindings(id, []domain.Finding{{RunID: id, Where: "x"}}),
		h.SaveDoc(id, "verdict", map[string]string{"outcome": "held"}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestHistorySurvivesARestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new", "folder")
	save(t, open(t, dir, 10), "run-a", time.Now())

	h := open(t, dir, 10)
	run, err := h.GetRun("run-a")
	if err != nil || run.Status != domain.RunCompleted {
		t.Fatalf("run lost: %+v, %v", run, err)
	}
	stats, _ := h.Stats("run-a")
	findings, _ := h.Findings("run-a")
	var doc map[string]string
	if err := h.Doc("run-a", "verdict", &doc); err != nil || doc["outcome"] != "held" || stats.Total != 7 || len(findings) != 1 {
		t.Errorf("incomplete after a restart: %v %v %v %v", doc, err, stats, findings)
	}
	if err := h.Doc("run-a", "spec", &doc); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing document must say so, got %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, "run-a"+recordSuffix))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("results must be private to the user, got %v %v", info.Mode(), err)
	}
}

func TestHistoryShowsRunsOfOtherProcesses(t *testing.T) {
	dir := t.TempDir()
	console, terminal := open(t, dir, 10), open(t, dir, 10)
	save(t, console, "run-old", time.Now().Add(-time.Hour))
	save(t, terminal, "run-new", time.Now())
	runs, err := console.ListRuns(10)
	if err != nil || len(runs) != 2 || runs[0].ID != "run-new" {
		t.Fatalf("want the terminal's run first, got %+v, %v", runs, err)
	}
	save(t, terminal, "run-newest", time.Now())
	if _, err := console.GetRun("run-newest"); err != nil {
		t.Errorf("opening a run by its link must find it too: %v", err)
	}
}

func TestHistoryKeepsTheLatestRunsOnly(t *testing.T) {
	dir := t.TempDir()
	h := open(t, dir, 3)
	other := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(other, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		save(t, h, domain.ID(fmt.Sprintf("run-%d", i)), time.Unix(int64(i), 0))
	}
	runs, _ := h.ListRuns(10)
	if len(runs) != 3 || runs[2].ID != "run-2" {
		t.Errorf("want runs 4, 3 and 2, got %+v", runs)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(files) != 4 {
		t.Errorf("want 3 runs and the user's own file, got %v", files)
	}
}

func TestHistorySkipsADamagedFile(t *testing.T) {
	dir := t.TempDir()
	save(t, open(t, dir, 10), "run-ok", time.Now())
	for name, body := range map[string]string{
		"run-cut" + recordSuffix:   `{"run":{"id":"run-`,
		"run-other" + recordSuffix: `{"run":{"id":"run-ok","status":"failed"}}`, // copied by hand
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := open(t, dir, 10)
	runs, err := h.ListRuns(10)
	if err != nil || len(runs) != 1 || runs[0].Status != domain.RunCompleted {
		t.Errorf("one bad file must cost one result at most, got %+v, %v", runs, err)
	}
}

func TestHistoryRefusesIdsThatLeaveTheFolder(t *testing.T) {
	h := open(t, t.TempDir(), 10)
	if err := h.SaveRun(domain.RunExecution{ID: "../escape"}); err == nil {
		t.Error("an id must never become a path")
	}
}
