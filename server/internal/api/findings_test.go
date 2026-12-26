package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// What the gates of a pipeline count has to be the same whichever way the load was made:
// by a fixed number of users, by arrivals, or on other machines.
func TestEveryKindOfRunListsWhatThereIsToFix(t *testing.T) {
	t.Parallel()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/b" {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(target.Close)
	worker, stop := startWorker(t)
	t.Cleanup(stop)

	kinds := map[string]struct {
		change func(*RunSpec)
		where  string
	}{
		"a fixed number of users": {func(*RunSpec) {}, "b"},
		"arrivals": {func(s *RunSpec) {
			s.Workload = &domain.WorkloadModel{
				Kind: domain.WorkloadOpen, DurationSeconds: 1,
				Arrival: domain.ArrivalProfile{Shape: domain.RateConstant, StartRate: 40, PeakRate: 40},
			}
		}, "b"},
		"another machine": {func(s *RunSpec) { s.Workers = []string{worker} }, "b"},
		// Only the totals come back here, so nobody knows the step.
		"another machine that adds up": {func(s *RunSpec) { s.Workers, s.AggregateWorkers = []string{worker}, true }, "run"},
	}
	for kind, k := range kinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			spec := specFor(target.URL, 40)
			k.change(&spec)
			rep := runInProcess(t, spec, 20*time.Second)
			if len(rep.Findings) != 1 {
				t.Fatalf("one step fails, so there is one thing to fix, got %+v", rep.Findings)
			}
			f := rep.Findings[0]
			if f.RunID != rep.Run.ID || f.Where != k.where || f.Count == 0 || f.Calls < f.Count ||
				f.Text[verdict.LangEnglish] == "" || !strings.HasSuffix(f.Text[verdict.LangKorean], "요") {
				t.Errorf("got %+v", f)
			}

			spec.Limits = &domain.Limits{ErrorRate: 0.4, P95LatencyMs: 0.0001}
			rep = runInProcess(t, spec, 20*time.Second)
			var over []string
			for _, f := range rep.Findings[1:] {
				if f.Category == domain.FindingLimit {
					over = append(over, f.Where)
				}
			}
			if strings.Join(over, " ") != "errorRate p95LatencyMs" {
				t.Errorf("the run went over both limits, got %+v", rep.Findings)
			}
		})
	}
}

func TestLimitsThatMakeNoSenseAreRefused(t *testing.T) {
	spec := specFor("http://127.0.0.1:1", 1)
	spec.Limits = &domain.Limits{ErrorRate: 5}
	if _, err := NewServer(load.NewRESTAdapter(time.Second)).CreateExperiment(spec); err == nil || !strings.Contains(err.Error(), "errorRate") {
		t.Errorf("a share of 5 is a percentage by mistake, got %v", err)
	}
}

// The report is passed on: pasted into a chat, attached to a pull request. The addresses
// in it must not carry the keys the requests went out with.
func TestTheAnswerKeepsSecretsOfAddressesToItself(t *testing.T) {
	t.Parallel()
	const secret = "s3cr3t-value"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/b" && r.URL.Query().Get("item") == "13" {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(target.Close)

	spec := (&testShop{Server: target}).spec(quick())
	item := spec.Templates["/cart"]
	item.Path = "/b?item=1&api_key=" + secret
	item.Seen = map[string]int{"/b?item=1&api_key=" + secret: 3, "/b?item=13&api_key=" + secret: 1}
	spec.Templates["/cart"] = item

	rep := runProbe(t, spec)
	if len(rep.Findings) != 1 || !strings.Contains(rep.Findings[0].Text[verdict.LangEnglish], "item=13") {
		t.Fatalf("one item is broken, got %+v", rep.Findings)
	}
	all, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if text, at := string(all), strings.Index(string(all), secret); at >= 0 {
		t.Errorf("the key is in the report: …%s…", text[max(0, at-120):at+20])
	}
}
