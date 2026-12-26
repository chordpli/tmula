package repometa

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// job is what became of a workflow that uses the action.
type job struct {
	args []string // what tmula was called with, nil if it was not called
	code int      // the exit code of the step: anything but 0 fails the job
	said string
}

// runAction does what GitHub does with the step of action.yml that runs tmula: the inputs
// go into its variables, and bash runs its script. In the place of tmula there is a script
// that notes how it was called and ends with the given exit code.
func runAction(t *testing.T, inputs map[string]string, tmulaEnds string) job {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skipf("the action needs bash: %v", err)
	}
	var action struct {
		Inputs map[string]struct {
			Default string `json:"default"`
		} `json:"inputs"`
		Runs struct {
			Steps []struct {
				Name string            `json:"name"`
				Env  map[string]string `json:"env"`
				Run  string            `json:"run"`
			} `json:"steps"`
		} `json:"runs"`
	}
	if err := yaml.Unmarshal([]byte(readRootFile(t, "action.yml")), &action); err != nil {
		t.Fatal(err)
	}
	for name := range inputs {
		if _, ok := action.Inputs[name]; !ok {
			t.Fatalf("the action has no input %q", name)
		}
	}
	at := slices.IndexFunc(action.Runs.Steps, func(s struct {
		Name string            `json:"name"`
		Env  map[string]string `json:"env"`
		Run  string            `json:"run"`
	}) bool {
		return s.Name == "Run the journey"
	})
	if at < 0 {
		t.Fatal("no step of the action runs the journey")
	}
	step := action.Runs.Steps[at]

	dir := t.TempDir()
	write := func(name, text string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("tmula", "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$CALLED\"\nexit "+tmulaEnds+"\n", 0o700)
	called := filepath.Join(dir, "called")

	cmd := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", write("step.sh", step.Run, 0o600))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "CALLED="+called,
		"RUNNER_TEMP="+dir, "GITHUB_ENV="+filepath.Join(dir, "env"), "GITHUB_STEP_SUMMARY="+filepath.Join(dir, "page"))
	input := regexp.MustCompile(`^\$\{\{ inputs\.([\w-]+) \}\}$`)
	for name, value := range step.Env {
		m := input.FindStringSubmatch(value)
		if m == nil {
			t.Fatalf("%s: %s is not an input", name, value)
		}
		text, given := inputs[m[1]]
		if !given {
			text = action.Inputs[m[1]].Default
		}
		cmd.Env = append(cmd.Env, name+"="+text)
	}

	out, err := cmd.CombinedOutput()
	j := job{said: string(out)}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		j.code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	if text, err := os.ReadFile(called); err == nil {
		j.args = strings.Split(strings.TrimSuffix(string(text), "\n"), "\n")
	}
	return j
}

// What fails the job has to be what fail-on says. With a baseline the default used to fail
// it for every problem, old or new, and 'none' failed it for new ones.
func TestWhatFailsTheJob(t *testing.T) {
	const fine, noAnswer, problem, isNew = "0", "1", "2", "3"
	for _, c := range []struct {
		failOn, baseline, known string
		tmulaEnds               string
		anyProblem              bool // tmula is asked to stop for every problem
		code                    int
	}{
		{"", "", "", problem, true, 2},
		{"", "", "", fine, true, 0},
		{"", "main.json", "", isNew, false, 3},
		{"findings", "", "known.yaml", problem, true, 2},
		{"findings", "main.json", "", problem, true, 2},
		{"new", "main.json", "known.yaml", isNew, false, 3},
		{"none", "", "", fine, false, 0},
		{"none", "main.json", "", isNew, false, 0},
		// tmula takes known issues only with a gate, and names them in its result.
		{"none", "", "known.yaml", problem, true, 0},
		// Nothing was tested, so nothing is fine.
		{"none", "", "", noAnswer, false, 1},
		{"none", "main.json", "", "127", false, 127},
	} {
		inputs := map[string]string{"scenario": "shop.yaml", "fail-on": c.failOn, "baseline-file": c.baseline, "known-issues": c.known}
		if c.failOn == "" {
			delete(inputs, "fail-on")
		}
		j := runAction(t, inputs, c.tmulaEnds)
		if j.code != c.code || slices.Contains(j.args, "--fail-on-findings") != c.anyProblem {
			t.Errorf("fail-on %q, baseline %q, known issues %q: tmula %v ended with %s and the job with %d, want %d\n%s",
				c.failOn, c.baseline, c.known, j.args, c.tmulaEnds, j.code, c.code, j.said)
		}
		for flag, file := range map[string]string{"--baseline-file": c.baseline, "--known-issues": c.known} {
			if at := slices.Index(j.args, flag); (at >= 0) != (file != "") || at >= 0 && j.args[at+1] != file {
				t.Errorf("fail-on %q: %s should be %q in %v", c.failOn, flag, file, j.args)
			}
		}
	}
	for failOn, want := range map[string]string{"new": "baseline-file", "nothing": "'nothing'"} {
		if j := runAction(t, map[string]string{"scenario": "shop.yaml", "fail-on": failOn}, fine); j.code != 1 || j.args != nil || !strings.Contains(j.said, want) {
			t.Errorf("fail-on %s: %+v, want to hear about %s before anything is sent", failOn, j, want)
		}
	}
}

// extra-args is typed the way it would be in a terminal, so quotes keep words together. But
// it is not a place to run commands from.
func TestExtraArgsOfTheAction(t *testing.T) {
	for typed, want := range map[string][]string{
		`--skip "POST /checkout" --skip 'GET /a "b"'`:    {"--skip", "POST /checkout", "--skip", `GET /a "b"`},
		"  --auth-source env:TOKEN\n--curl login.txt\n":  {"--auth-source", "env:TOKEN", "--curl", "login.txt"},
		"--skip * --lang=ko $(touch pwned) `id` ; $HOME": {"--skip", "*", "--lang=ko", "$(touch", "pwned)", "`id`", ";", "$HOME"},
		" \n ": nil,
	} {
		j := runAction(t, map[string]string{"scenario": "my shop.yaml", "target": "http://localhost:3000", "extra-args": typed}, "0")
		head, tail := []string{"run", "my shop.yaml", "--target", "http://localhost:3000", "--fail-on-findings"}, []string{"--yes", "--summary"}
		all := slices.Concat(head, want, tail)
		if j.code != 0 || len(j.args) != len(all)+1 || !slices.Equal(j.args[:len(all)], all) {
			t.Errorf("%q: tmula got\n%q, want\n%q\n%s", typed, j.args, all, j.said)
		}
	}
	if j := runAction(t, map[string]string{"scenario": "shop.yaml", "extra-args": `--skip "POST /checkout`}, "0"); j.code == 0 || j.args != nil || !strings.Contains(j.said, "extra-args") {
		t.Errorf("a quote that is left open: %+v", j)
	}
	if j := runAction(t, map[string]string{"extra-args": "--get /health --target http://localhost:3000"}, "0"); j.code != 0 || !slices.Contains(j.args, "/health") {
		t.Errorf("a single page without a file: %+v", j)
	}
	if j := runAction(t, nil, "0"); j.code != 1 || j.args != nil || !strings.Contains(j.said, "scenario") {
		t.Errorf("nothing to run: %+v", j)
	}
}
