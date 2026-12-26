package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
)

func TestHandleImportConvertsToGraph(t *testing.T) {
	stub := func(r io.Reader, format string) (RunSpec, *ImportStats, error) {
		data, err := io.ReadAll(r)
		if err != nil {
			t.Error(err)
		}
		if format != "auto" {
			t.Errorf("format = %q, want auto (default)", format)
		}
		if !strings.Contains(string(data), "openapi") {
			t.Errorf("body not passed through to importer: %q", data)
		}
		return RunSpec{
			Graph: domain.ScenarioGraph{
				ID:    "imported",
				Nodes: []domain.Node{{ID: "a", APITemplateID: "t_a"}},
			},
			Templates: map[domain.ID]domain.APITemplate{"t_a": {Method: "GET", Path: "/a"}},
			Start:     "a",
			MaxSteps:  5,
		}, nil, nil
	}
	ts := httptest.NewServer(NewServer(load.NewRESTAdapter(time.Second), WithImporter(stub)).Handler())
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/import", "text/plain", strings.NewReader(`{"openapi":"3.0.0"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var got struct {
		Graph struct {
			ID    string `json:"id"`
			Nodes []struct {
				ID            string `json:"id"`
				APITemplateID string `json:"apiTemplateId"`
			} `json:"nodes"`
		} `json:"graph"`
		Templates map[string]struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		} `json:"templates"`
		Start    string `json:"start"`
		MaxSteps int    `json:"maxSteps"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Graph.ID != "imported" || len(got.Graph.Nodes) != 1 || got.Graph.Nodes[0].ID != "a" {
		t.Errorf("graph = %+v, want imported/a", got.Graph)
	}
	if got.Start != "a" || got.MaxSteps != 5 {
		t.Errorf("start/maxSteps = %q/%d, want a/5", got.Start, got.MaxSteps)
	}
	if tpl, ok := got.Templates["t_a"]; !ok || tpl.Method != "GET" || tpl.Path != "/a" {
		t.Errorf("templates[t_a] = %+v (present=%v), want GET /a", tpl, ok)
	}
}

func TestHandleImportStatsIncluded(t *testing.T) {
	// When a stats-aware importer is wired it must win over the legacy one, and
	// its coverage stats must reach the response as the optional "stats" object
	// with stable camelCase keys (the UI's import coverage report contract).
	stub := func(r io.Reader, format string) (RunSpec, *ImportStats, error) {
		data, err := io.ReadAll(r)
		if err != nil {
			t.Error(err)
		}
		if format != "auto" {
			t.Errorf("format = %q, want auto (default)", format)
		}
		if !strings.Contains(string(data), "GET /") {
			t.Errorf("body not passed through to importer: %q", data)
		}
		return RunSpec{
				Graph: domain.ScenarioGraph{
					ID:    "learned",
					Nodes: []domain.Node{{ID: "home", APITemplateID: "t_home"}},
				},
				Templates: map[domain.ID]domain.APITemplate{"t_home": {Method: "GET", Path: "/"}},
				Start:     "home",
				MaxSteps:  8,
			}, &ImportStats{
				Format:           "combined",
				Requests:         120,
				Skipped:          7,
				Sessions:         32,
				Clients:          21,
				DroppedEndpoints: 3,
				SkippedSamples: []ImportSkippedSample{
					{Line: 14, Text: "GARBAGE LINE", Reason: domain.Text{"en": "unparsable line"}},
				},
			}, nil
	}
	ts := httptest.NewServer(NewServer(load.NewRESTAdapter(time.Second), WithImporter(stub)).Handler())
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/import", "text/plain", strings.NewReader(`1.2.3.4 - - [01/Jan/2026:00:00:00 +0000] "GET / HTTP/1.1" 200 1`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var got struct {
		Start string `json:"start"`
		Stats *struct {
			Format           string `json:"format"`
			Requests         int    `json:"requests"`
			Skipped          int    `json:"skipped"`
			Sessions         int    `json:"sessions"`
			Clients          int    `json:"clients"`
			DroppedEndpoints int    `json:"droppedEndpoints"`
			SkippedSamples   []struct {
				Line   int         `json:"line"`
				Text   string      `json:"text"`
				Reason domain.Text `json:"reason"`
			} `json:"skippedSamples"`
		} `json:"stats"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Start != "home" {
		t.Errorf("start = %q, want home", got.Start)
	}
	if got.Stats == nil {
		t.Fatal("stats missing from response; want the coverage report attached")
	}
	if got.Stats.Format != "combined" {
		t.Errorf("stats.format = %q, want combined (the detected log format must reach the UI)", got.Stats.Format)
	}
	if got.Stats.Requests != 120 || got.Stats.Skipped != 7 || got.Stats.Sessions != 32 ||
		got.Stats.Clients != 21 || got.Stats.DroppedEndpoints != 3 {
		t.Errorf("stats = %+v, want 120/7/32/21/3", got.Stats)
	}
	if len(got.Stats.SkippedSamples) != 1 ||
		got.Stats.SkippedSamples[0].Line != 14 ||
		got.Stats.SkippedSamples[0].Text != "GARBAGE LINE" ||
		got.Stats.SkippedSamples[0].Reason["en"] != "unparsable line" {
		t.Errorf("skippedSamples = %+v, want one {14, GARBAGE LINE, unparsable line}", got.Stats.SkippedSamples)
	}
}

func TestHandleImportStatsNilOmitted(t *testing.T) {
	// A document has no coverage to report. The "stats" key is absent then, not null.
	stub := func(io.Reader, string) (RunSpec, *ImportStats, error) {
		return RunSpec{Start: "a", MaxSteps: 1}, nil, nil
	}
	ts := httptest.NewServer(NewServer(load.NewRESTAdapter(time.Second), WithImporter(stub)).Handler())
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/import", "text/plain", strings.NewReader(`{"openapi":"3.0.0"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := raw["stats"]; ok {
		t.Errorf("response carries a stats key for nil stats: %s", raw["stats"])
	}
}

func TestHandleImportStatsImporterError(t *testing.T) {
	stub := func(io.Reader, string) (RunSpec, *ImportStats, error) {
		return RunSpec{}, nil, errors.New("no usable requests")
	}
	ts := httptest.NewServer(NewServer(load.NewRESTAdapter(time.Second), WithImporter(stub)).Handler())
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/import", "text/plain", strings.NewReader("garbage"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an importer failure", resp.StatusCode)
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !strings.Contains(body.Error, "no usable requests") {
		t.Errorf("error = %q, want it to carry the importer's message", body.Error)
	}
}

func TestHandleImportNotConfigured(t *testing.T) {
	ts := httptest.NewServer(NewServer(load.NewRESTAdapter(time.Second)).Handler()) // no WithImporter
	defer ts.Close()
	resp, err := http.Post(ts.URL+"/import", "text/plain", strings.NewReader("anything"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501 when no importer is wired", resp.StatusCode)
	}
}

func TestHandleImportEmptyBody(t *testing.T) {
	called := false
	stub := func(io.Reader, string) (RunSpec, *ImportStats, error) { called = true; return RunSpec{}, nil, nil }
	ts := httptest.NewServer(NewServer(load.NewRESTAdapter(time.Second), WithImporter(stub)).Handler())
	defer ts.Close()
	resp, err := http.Post(ts.URL+"/import", "text/plain", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an empty body", resp.StatusCode)
	}
	if called {
		t.Error("importer should not be called on an empty body")
	}
}

// importAnswer posts body to /import and returns the decoded answer.
func importAnswer(t *testing.T, fn ImportFunc, body io.Reader) (status int, answer map[string]json.RawMessage) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv := NewServer(load.NewRESTAdapter(time.Second), WithImporter(fn))
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "http://localhost/import", body))
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode %q: %v", rec.Body, err)
	}
	return rec.Code, answer
}

// The names below are what the web console reads.
func TestHandleImportNamesTheNewStats(t *testing.T) {
	stub := func(io.Reader, string) (RunSpec, *ImportStats, error) {
		return RunSpec{Start: "a"}, &ImportStats{
			Requests: 5, Unreadable: 1, Assets: 2, Checks: 3, NeverWorked: 4, Deletes: 1, Deleting: []string{"DELETE /a"}, OneClient: true,
			AverageRPS: 0.5, BusiestRPS: 2.25, From: "2026-01-01T00:00:00Z", To: "2026-01-01T00:04:00Z",
		}, nil
	}
	_, answer := importAnswer(t, stub, strings.NewReader("x"))
	var stats map[string]any
	if err := json.Unmarshal(answer["stats"], &stats); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"requests": 5.0, "skipped": 0.0, "sessions": 0.0, "clients": 0.0, "droppedEndpoints": 0.0,
		"unreadable": 1.0, "assets": 2.0, "bots": 0.0, "checks": 3.0, "neverWorked": 4.0, "deletes": 1.0, "deleting": []any{"DELETE /a"}, "oneClient": true,
		"averageRps": 0.5, "busiestRps": 2.25, "from": "2026-01-01T00:00:00Z", "to": "2026-01-01T00:04:00Z",
		// Not there: botsKept and truncated are only sent when true, otherSites when there are
		// any, visitSeconds when known.
	}
	if !reflect.DeepEqual(stats, want) {
		t.Errorf("stats = %v\nwant    %v", stats, want)
	}
}

func TestHandleImportServerAndPush(t *testing.T) {
	spec := RunSpec{Start: "a", Probe: &domain.Probe{PeakRPS: 80, BusiestRPS: 7.5, VisitSeconds: 40}}
	stub := func(io.Reader, string) (RunSpec, *ImportStats, error) { return spec, nil, nil }

	_, answer := importAnswer(t, stub, strings.NewReader("x"))
	if got := string(answer["probe"]); got != `{"peakRps":80,"busiestRps":7.5,"visitSeconds":40}` {
		t.Errorf("probe = %s", got)
	}
	if server, ok := answer["baseUrl"]; ok {
		t.Errorf("baseUrl = %s for an input that names no server", server)
	}

	spec = RunSpec{Start: "a", TargetEnv: domain.TargetEnv{BaseURL: "http://svc.test"}}
	_, answer = importAnswer(t, stub, strings.NewReader("x"))
	if got := string(answer["baseUrl"]); got != `"http://svc.test"` {
		t.Errorf("baseUrl = %s, want the server the input names", got)
	}
	if probe, ok := answer["probe"]; ok {
		t.Errorf("probe = %s for an input that says nothing about load", probe)
	}
}

// zeros is a body of any size.
type zeros struct{ left int64 }

func (z *zeros) Read(p []byte) (int, error) {
	if z.left == 0 {
		return 0, io.EOF
	}
	n := min(int64(len(p)), z.left)
	z.left -= n
	return int(n), nil
}

func TestHandleImportUploadLimit(t *testing.T) {
	readAll := func(r io.Reader, _ string) (RunSpec, *ImportStats, error) {
		_, err := io.Copy(io.Discard, r)
		return RunSpec{Start: "a"}, nil, err
	}
	if status, answer := importAnswer(t, readAll, &zeros{uploadMaxBytes}); status != http.StatusOK {
		t.Errorf("a file of exactly the limit: %d %s", status, answer["error"])
	}
	status, answer := importAnswer(t, readAll, &zeros{uploadMaxBytes + 1})
	if status != http.StatusRequestEntityTooLarge || !strings.Contains(string(answer["error"]), "512 MB") {
		t.Errorf("one byte more: %d %s, want 413 and the limit", status, answer["error"])
	}

	// A document has a limit of its own, which the importer applies.
	document := func(io.Reader, string) (RunSpec, *ImportStats, error) {
		return RunSpec{}, nil, fmt.Errorf("read: %w", &http.MaxBytesError{Limit: 64 << 20})
	}
	status, answer = importAnswer(t, document, strings.NewReader("x"))
	if status != http.StatusRequestEntityTooLarge || !strings.Contains(string(answer["error"]), "64 MB") {
		t.Errorf("a document over its limit: %d %s, want 413 and the limit", status, answer["error"])
	}
}

// A browser that is still sending when the answer comes sees only a broken
// connection, so the file is taken in to its end even when nobody needs the rest.
func TestHandleImportTakesTheWholeUpload(t *testing.T) {
	for _, failure := range []error{nil, errors.New("not a log")} {
		body := &zeros{10 << 20}
		early := func(r io.Reader, _ string) (RunSpec, *ImportStats, error) {
			_, _ = r.Read(make([]byte, 100))
			return RunSpec{Start: "a"}, nil, failure
		}
		importAnswer(t, early, body)
		if body.left != 0 {
			t.Errorf("importer error %v: %d bytes were never read", failure, body.left)
		}
	}
}
