package scenariofile

import (
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

func TestExpandCarriesLimits(t *testing.T) {
	expand := func(limits string) (*domain.Limits, error) {
		t.Helper()
		s, err := Parse([]byte("target: http://localhost:9000\nflow:\n  - id: browse\n    request: GET /browse\n" + limits))
		if err != nil {
			return nil, err
		}
		spec, err := Expand(s)
		if err != nil {
			return nil, err
		}
		if err := runnable(spec); err != nil {
			t.Errorf("the expanded scenario is not valid: %v", err)
		}
		return spec.Limits, nil
	}

	got, err := expand("limits: { errorRate: 0.01, p95LatencyMs: 800 }")
	if err != nil {
		t.Fatal(err)
	}
	if want := (domain.Limits{ErrorRate: 0.01, P95LatencyMs: 800}); got == nil || *got != want {
		t.Errorf("limits = %+v, want %+v", got, want)
	}
	if got, err := expand(""); err != nil || got != nil {
		t.Errorf("without limits there are none, got %+v, %v", got, err)
	}
	for limits, says := range map[string]string{
		"limits: { errorRate: -0.1 }":           "errorRate",
		"limits: { errorRate: 5 }":              "errorRate", // a percentage by mistake
		"limits: { p95LatencyMs: -10 }":         "p95LatencyMs",
		"limits: { p95: 800 }":                  "p95",
		"findings: { errorRate: 0.2 }":          "findings", // what the key was called before
		"limits: { errorRate: 0.2, streak: 5 }": "streak",
	} {
		if _, err := expand(limits); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: got %v, want an error about %s", limits, err, says)
		}
	}
}
