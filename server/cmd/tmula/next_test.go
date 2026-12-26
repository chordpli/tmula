package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/fill"
	"github.com/chordpli/tmula/server/internal/runspec"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// TestNextCommands: advice that needs a flag comes as the command to paste.
func TestNextCommands(t *testing.T) {
	old := os.Args[0]
	os.Args[0] = "tmula"
	defer func() { os.Args[0] = old }()

	ready := api.RunSpec{
		TargetEnv: domain.TargetEnv{BaseURL: "http://localhost:3000"},
		Probe:     &domain.Probe{PeakRPS: 73, CrowdSeconds: 40, HoldSeconds: 20},
		Workload:  &domain.WorkloadModel{DurationSeconds: 60, Arrival: domain.ArrivalProfile{RampSeconds: 40}},
		Graph:     domain.ScenarioGraph{Nodes: []domain.Node{{ID: "home", APITemplateID: "home"}, {ID: "pay", APITemplateID: "pay"}}},
		Templates: map[domain.ID]domain.APITemplate{"home": {Method: "GET", Path: "/"}, "pay": {Method: "POST", Path: "/pay", PayloadTemplate: "{}"}},
	}
	single := ready
	single.Graph = domain.ScenarioGraph{Nodes: ready.Graph.Nodes[1:]}
	closed := ready
	closed.Probe, closed.Workload = nil, nil
	empty := ready // its POST /pay has nothing to send
	empty.Templates = map[domain.ID]domain.APITemplate{"home": {Method: "GET", Path: "/"}, "pay": {Method: "POST", Path: "/pay"}}
	args := []string{"run", "access.log", "--target", "http://localhost:3000"}
	blockedAt := func(id domain.ID, label string, fix verdict.Fix) *verdict.Analysis {
		return &verdict.Analysis{Outcome: verdict.OutcomeBlocked, Fix: fix, Step: id, Steps: []verdict.Step{{ID: id, Label: label}}}
	}
	blocked := func(fix verdict.Fix) *verdict.Analysis { return blockedAt("pay", "POST /pay", fix) }
	refused := func(fix verdict.Fix) *verdict.Analysis { // the load was sent, and some were turned down
		v := blocked(fix)
		v.Outcome = verdict.OutcomeBug
		return v
	}
	filled := append(slices.Clone(args), "--curl", "mine.txt")
	cases := []struct {
		name    string
		args    []string
		run     api.RunSpec
		v       *verdict.Analysis
		stopped string
		want    []string
	}{
		{"it held", args, ready, &verdict.Analysis{Outcome: verdict.OutcomeHeld}, "",
			[]string{"tmula run access.log --target http://localhost:3000 --peak 292"}},
		{"it held at a peak of one's own", append(slices.Clone(args), "--peak", "73"), ready, &verdict.Analysis{Outcome: verdict.OutcomeHeld}, "",
			[]string{"tmula run access.log --target http://localhost:3000 --peak 292"}},
		{"it held back itself", args, ready, &verdict.Analysis{Outcome: verdict.OutcomeHeld, Capped: true}, "", nil},
		{"it held until Ctrl-C", args, ready, &verdict.Analysis{Outcome: verdict.OutcomeHeld}, stoppedByUser, nil},
		{"this computer was too busy", args, ready, &verdict.Analysis{Outcome: verdict.OutcomeUnsure}, "", nil},
		{"too little traffic", args, ready, &verdict.Analysis{Outcome: verdict.OutcomeThin}, "",
			[]string{"tmula run access.log --target http://localhost:3000 --for 80"}},
		{"it wants a login", args, ready, blocked(verdict.FixLogin), "",
			[]string{"tmula run access.log --target http://localhost:3000 --curl requests.txt",
				"tmula run access.log --target http://localhost:3000 --auth-source env:TOKEN",
				`tmula run access.log --target http://localhost:3000 --skip "POST /pay"`}},
		{"it wants a body", args, empty, blocked(verdict.FixRequest), "",
			[]string{"tmula run access.log --target http://localhost:3000 --curl requests.txt",
				`tmula run access.log --target http://localhost:3000 --skip "POST /pay"`}},
		{"it wants another body", args, ready, blocked(verdict.FixRequest), "",
			[]string{"tmula init access.log --target http://localhost:3000 --out scenario.yaml",
				`tmula run access.log --target http://localhost:3000 --skip "POST /pay"`}},
		// What has been filled in already belongs into the file.
		{"it wants another body than the pasted one", filled, ready, blocked(verdict.FixRequest), "",
			[]string{"tmula init access.log --target http://localhost:3000 --curl mine.txt --out scenario.yaml",
				`tmula run access.log --target http://localhost:3000 --curl mine.txt --skip "POST /pay"`}},
		{"the server fails", args, ready, blocked(verdict.FixServer), "",
			[]string{`tmula run access.log --target http://localhost:3000 --skip "POST /pay"`}},
		{"the server fails at the only step", args, single, blocked(verdict.FixServer), "", nil},
		{"it is another server", args, ready, blocked(verdict.FixAddress), "", nil},
		{"some came without a login", args, ready, refused(verdict.FixLogin), "",
			[]string{"tmula run access.log --target http://localhost:3000 --curl requests.txt",
				"tmula run access.log --target http://localhost:3000 --auth-source env:TOKEN",
				`tmula run access.log --target http://localhost:3000 --skip "POST /pay"`}},
		{"some sent what it doesn't take", args, ready, refused(verdict.FixRequest), "",
			[]string{"tmula init access.log --target http://localhost:3000 --out scenario.yaml",
				`tmula run access.log --target http://localhost:3000 --skip "POST /pay"`}},
		// What was pasted holds one login. That is what there is too little of.
		{"each login works only once", filled, empty, refused(verdict.FixLogins), "",
			[]string{"tmula init access.log --target http://localhost:3000 --curl mine.txt --out scenario.yaml",
				`tmula run access.log --target http://localhost:3000 --curl mine.txt --skip "POST /pay"`}},
		{"each login works only once, and nothing is pasted", args, empty, refused(verdict.FixLogins), "",
			[]string{"tmula init access.log --target http://localhost:3000 --out scenario.yaml",
				`tmula run access.log --target http://localhost:3000 --skip "POST /pay"`}},
		{"a bug of the server", args, ready, refused(""), "", nil},
		{"the login itself", args, ready, blockedAt(runspec.SignInID("login"), "POST /login", verdict.FixLogin), "",
			[]string{"tmula run access.log --target http://localhost:3000 --curl requests.txt",
				"tmula run access.log --target http://localhost:3000 --auth-source env:TOKEN"}},
		{"everybody at once", append(slices.Clone(args), "--users", "50"), closed, &verdict.Analysis{Outcome: verdict.OutcomeBug}, "",
			[]string{"tmula run access.log --target http://localhost:3000 --probe"}},
		{"everybody at once, without an error", append(slices.Clone(args), "--users", "50"), closed, &verdict.Analysis{Outcome: verdict.OutcomeHeld}, "",
			[]string{"tmula run access.log --target http://localhost:3000 --probe"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			var rep cliReport
			rep.Run.ID, rep.Verdict, rep.Run.KillReason = "run-1", c.v, c.stopped
			if c.stopped != "" {
				rep.Run.Status = "killed"
			}
			src := source{kind: kindLog, file: "access.log"}
			if slices.Contains(c.args, "--curl") {
				src.pasted = make([]fill.Request, 1)
			}
			for _, f := range nextCommands(english, c.args, src, c.run, rep) {
				if f.what == "" {
					t.Errorf("command %q does not say what it is for", f.command)
				}
				got = append(got, f.command)
			}
			// A result with something to compare is what the next run is held against.
			again := "tmula " + strings.Join(c.args, " ")
			if o := c.v.Outcome; c.stopped == "" && (o == verdict.OutcomeHeld || o == verdict.OutcomeBug) {
				again += " --baseline run-1"
			}
			if want := append(c.want, again); !slices.Equal(got, want) {
				t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestShellWord(t *testing.T) {
	for word, want := range map[string]string{
		"access.log":            "access.log",
		"http://localhost:3000": "http://localhost:3000",
		"POST /checkout":        `"POST /checkout"`,
		"GET /product/{id}":     `"GET /product/{id}"`,
		"":                      `""`,
		"it's $HOME":            `'it'\''s $HOME'`,
		"/tmp/my logs/a.log":    `"/tmp/my logs/a.log"`,
	} {
		if got := shellWord(word); got != want {
			t.Errorf("shellWord(%q) = %s, want %s", word, got, want)
		}
	}
}
