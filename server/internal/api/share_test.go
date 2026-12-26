package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/obs"
)

func TestShareLifecycle(t *testing.T) {
	sut := sutOK()
	defer sut.Close()
	cp, closeCP := newCP(t)
	defer closeCP()

	resp := postJSON(t, cp.URL+"/experiments", specFor(sut.URL, 5))
	var created struct{ ID string }
	decode(t, resp, &created)
	resp = postJSON(t, cp.URL+"/experiments/"+created.ID+"/run", nil)
	var run struct {
		RunID string `json:"runId"`
	}
	decode(t, resp, &run)
	waitForStatus(t, cp.URL+"/runs/"+run.RunID+"/report", domain.RunCompleted, 3*time.Second)

	// Operator issues a read-only share token.
	sresp := postJSON(t, cp.URL+"/runs/"+run.RunID+"/share", nil)
	if sresp.StatusCode != http.StatusCreated {
		t.Fatalf("share status = %d", sresp.StatusCode)
	}
	var share struct{ Token, URL, Scope string }
	decode(t, sresp, &share)
	if share.Token == "" || share.Scope != "viewer" {
		t.Fatalf("unexpected share payload %+v", share)
	}

	// Viewer fetches the masked, read-only report via the token.
	gr, err := http.Get(cp.URL + "/reports/shared/" + share.Token)
	if err != nil || gr.StatusCode != http.StatusOK {
		t.Fatalf("shared report: %v status=%v", err, gr.StatusCode)
	}
	var rep Report
	decode(t, gr, &rep)
	if rep.Stats.Total != 10 { // 5 users * 2 nodes
		t.Errorf("shared report stats.Total = %d, want 10", rep.Stats.Total)
	}
}

// A result that is handed on, as a link or as a file, must not say what went wrong
// inside of this installation; whoever runs it still has to see that.
func TestResultsToHandOnHideTheInternalReason(t *testing.T) {
	s := NewServer(load.NewRESTAdapter(time.Second))
	s.runs["r1"] = &runState{
		exec: domain.RunExecution{
			ID: "r1", Status: domain.RunFailed, KillReason: `dial worker "10.0.0.5:7000": connection refused`,
		},
		collector: obs.NewCollector(),
		done:      make(chan struct{}),
	}
	s.shareReg.add("tok", shareEntry{runID: "r1"}, maxRetainedShares)

	for path, internal := range map[string]bool{
		"/reports/shared/tok":  false,
		"/runs/r1/report.html": false,
		"/runs/r1/report":      true,
	} {
		rr := httptest.NewRecorder()
		s.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("%s = %d, want 200", path, rr.Code)
		}
		body := rr.Body.String()
		if strings.Contains(body, "10.0.0.5:7000") != internal || strings.Contains(body, publicKillReason) == internal {
			t.Errorf("%s: names the worker = %v, want %v", path, !internal, internal)
		}
	}
}

func TestSavedResult(t *testing.T) {
	sut := sutOK()
	defer sut.Close()
	cp, closeCP := newCP(t)
	defer closeCP()
	runID := runOnce(t, cp.URL, sut.URL, 5)

	resp, err := http.Get(cp.URL + "/runs/" + runID + "/report.html")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	page, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("%d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	// What the page shows is what the console would show.
	_, rest, _ := strings.Cut(string(page), `id="tmula-report">`)
	data, _, _ := strings.Cut(rest, "</script>")
	var saved, live Report
	if err := json.Unmarshal([]byte(data), &saved); err != nil {
		t.Fatalf("the page carries no result: %v", err)
	}
	r, err := http.Get(cp.URL + "/runs/" + runID + "/report")
	if err != nil {
		t.Fatal(err)
	}
	decode(t, r, &live)
	if saved.Run.ID != domain.ID(runID) || saved.Stats.Total != 10 || !reflect.DeepEqual(saved, live) {
		t.Errorf("saved %+v, live %+v", saved, live)
	}

	if missing, err := http.Get(cp.URL + "/runs/run-does-not-exist/report.html"); err != nil || missing.StatusCode != http.StatusNotFound {
		t.Errorf("a run nobody knows: %v %v, want 404", missing.StatusCode, err)
	}
}

func TestShareInvalidToken(t *testing.T) {
	cp, closeCP := newCP(t)
	defer closeCP()
	gr, _ := http.Get(cp.URL + "/reports/shared/deadbeef")
	if gr.StatusCode != http.StatusNotFound {
		t.Fatalf("invalid token = %d, want 404", gr.StatusCode)
	}
}

func TestShareUnknownRun(t *testing.T) {
	cp, closeCP := newCP(t)
	defer closeCP()
	resp := postJSON(t, cp.URL+"/runs/nope/share", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("share of unknown run = %d, want 404", resp.StatusCode)
	}
	resp.Body.Close()
}

// TestShareExpiredReadDeletes: reading an expired share returns 410 AND removes
// the token, so a one-shot link cannot linger in memory.
func TestShareExpiredReadDeletes(t *testing.T) {
	s := NewServer(load.NewRESTAdapter(time.Second))
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }
	s.runs["r1"] = &runState{
		exec:      domain.RunExecution{ID: "r1", Status: domain.RunCompleted},
		collector: obs.NewCollector(),
		done:      make(chan struct{}),
	}
	exp := now.Add(time.Second)
	s.shareReg.add("tok", shareEntry{runID: "r1", expiresAt: &exp}, maxRetainedShares)
	now = now.Add(2 * time.Second) // past expiry

	req := httptest.NewRequest(http.MethodGet, "http://localhost/reports/shared/tok", nil)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusGone {
		t.Fatalf("expired share = %d, want 410", rr.Code)
	}
	if s.shareReg.has("tok") {
		t.Error("expired share token should be deleted on read")
	}
}

// TestShareCapEvictsOldest: exceeding the share cap evicts the oldest tokens,
// preferring expired ones, while keeping the most recent.
func TestShareCapEvictsOldest(t *testing.T) {
	s := NewServer(load.NewRESTAdapter(time.Second))
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }

	past := now.Add(-time.Second)
	// Register all three first (well under cap, so no eviction yet), then enforce a
	// cap of 2 as a separate step — exactly the old register*3 + enforceCap order.
	// Oldest token is already expired; it should be reclaimed first.
	s.shareReg.add("expired", shareEntry{runID: "r", expiresAt: &past}, maxRetainedShares)
	s.shareReg.add("old", shareEntry{runID: "r"}, maxRetainedShares)
	s.shareReg.add("new", shareEntry{runID: "r"}, maxRetainedShares)
	s.shareReg.enforceCap(2)

	if n := s.shareReg.len(); n > 2 {
		t.Fatalf("shares = %d, want <= 2", n)
	}
	if s.shareReg.has("expired") {
		t.Error("expired token should be evicted first")
	}
	if !s.shareReg.has("new") {
		t.Error("most recent token should be retained")
	}
}

func TestShareExpired(t *testing.T) {
	s := NewServer(load.NewRESTAdapter(time.Second))
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }
	s.runs["r1"] = &runState{
		exec:      domain.RunExecution{ID: "r1", Status: domain.RunCompleted},
		collector: obs.NewCollector(),
		done:      make(chan struct{}),
	}
	exp := now.Add(time.Second)
	s.shareReg.add("tok", shareEntry{runID: "r1", expiresAt: &exp}, maxRetainedShares)

	now = now.Add(2 * time.Second) // advance past expiry

	req := httptest.NewRequest(http.MethodGet, "http://localhost/reports/shared/tok", nil)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusGone {
		t.Fatalf("expired share = %d, want 410", rr.Code)
	}
}

// enforceCap, has and len look at the registry from outside.
func (r *shareRegistry) enforceCap(cap int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enforceCapLocked(cap)
}

func (r *shareRegistry) has(token string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.m[token]
	return ok
}

func (r *shareRegistry) len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.m)
}
