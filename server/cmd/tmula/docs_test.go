package main

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/gate"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// docs are the pages that tell people what to type.
var docs = []string{
	"README.md", "README.ko.md", "docs/guide.en.md", "docs/guide.ko.md", "examples/README.md",
	"examples/shop/scenario.yaml", "examples/ticketing/scenario.yaml", ".claude/skills/tmula/SKILL.md",
}

func readDoc(t *testing.T, name string) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("..", "..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

var (
	fenced = regexp.MustCompile("(?ms)^```([a-z]*)\n(.*?)^```$")
	inline = regexp.MustCompile("`([^`\n]+(?:\n[^`\n]+)?)`")
	word   = regexp.MustCompile(`(?:"[^"]*"|[^\s"])+`)
)

// snippets returns the code between single backticks, outside of the fenced blocks.
func snippets(text string) []string {
	var out []string
	for _, m := range inline.FindAllStringSubmatch(fenced.ReplaceAllString(text, ""), -1) {
		out = append(out, strings.Join(strings.Fields(m[1]), " "))
	}
	return out
}

// commandsIn returns the calls of tmula a page shows, without their comments.
func commandsIn(text string) []string {
	var out []string
	for _, m := range fenced.FindAllStringSubmatch(text, -1) {
		out = append(out, strings.Split(m[2], "\n")...)
	}
	for line := range strings.Lines(text) { // in the comments of a scenario
		if line, ok := strings.CutPrefix(line, "#   "); ok {
			out = append(out, line)
		}
	}
	out = append(out, snippets(text)...)
	comment := regexp.MustCompile(`\s+# .*$`)
	for i := range out {
		out[i] = strings.TrimSpace(comment.ReplaceAllString(out[i], ""))
	}
	return slices.DeleteFunc(out, func(line string) bool { return line != "tmula" && !strings.HasPrefix(line, "tmula ") })
}

// TestCommandsInTheDocs reads every command of the documentation the way tmula would.
func TestCommandsInTheDocs(t *testing.T) {
	seen := 0
	for _, name := range docs {
		for _, line := range commandsIn(readDoc(t, name)) {
			seen++
			args := word.FindAllString(line, -1)[1:]
			for i := range args {
				args[i] = strings.ReplaceAll(args[i], `"`, "")
			}
			if i := slices.Index(args, ">"); i >= 0 { // the shell takes that
				args = args[:i]
			}
			if err := readable(args); err != nil {
				t.Errorf("%s: %s\n%v", name, line, err)
			}
		}
	}
	if seen < 60 {
		t.Errorf("only %d commands found, so this test does not look at the right places", seen)
	}
}

// readable checks a command without carrying it out.
func readable(args []string) error {
	if len(args) == 0 {
		return nil
	}
	c := commandNamed(args[0])
	switch {
	case c != nil:
		args = args[1:]
	case strings.Contains(args[0], "."): // tmula access.log
		c = commandNamed("run")
	default:
		return fmt.Errorf("there is no command %q", args[0])
	}
	if slices.Contains(args, "--help-all") || c.flags == nil {
		return nil
	}
	if c.name != "run" {
		_, err := parseFlags(c.flags(english), args, english)
		return err
	}
	fs, o := runFlags(english)
	if _, err := parseFlags(fs, args, english); err != nil {
		return err
	}
	return o.check(english)
}

// TestFlagsInTheDocs: a flag that a sentence mentions has to exist.
func TestFlagsInTheDocs(t *testing.T) {
	known := map[string]bool{"help-all": true, "add-host": true} // the second is one of docker run
	for _, c := range commands() {
		if c.flags != nil {
			c.flags(english).VisitAll(func(f *flag.Flag) { known[f.Name] = f.Usage != "" })
		}
	}
	for _, name := range docs {
		for _, code := range snippets(readDoc(t, name)) {
			for _, m := range regexp.MustCompile(`(?:^| )--([a-z-]+)`).FindAllStringSubmatch(code, -1) {
				if !known[m[1]] {
					t.Errorf("%s: there is no flag --%s (in %q)", name, m[1], code)
				}
			}
		}
	}
}

// TestYAMLInTheDocs reads every scenario, list of known issues and pipeline of the
// documentation with the code that reads the real ones.
func TestYAMLInTheDocs(t *testing.T) {
	var action struct {
		Inputs map[string]any `json:"inputs"`
	}
	if err := yaml.Unmarshal([]byte(readDoc(t, "action.yml")), &action); err != nil || len(action.Inputs) == 0 {
		t.Fatalf("action.yml has the inputs %v, %v", action.Inputs, err)
	}
	kinds := map[string]int{}
	for _, name := range docs {
		for _, m := range fenced.FindAllStringSubmatch(readDoc(t, name), -1) {
			if m[1] != "yaml" {
				continue
			}
			var err error
			switch text := m[2]; {
			case strings.Contains(text, "uses: chordpli/tmula@"):
				kinds["pipeline"]++
				err = knownInputs(text, action.Inputs)
			case strings.HasPrefix(text, "- category:"):
				kinds["known issues"]++
				_, err = gate.ParseKnownIssues([]byte(text))
			case strings.HasPrefix(text, "target:"):
				kinds["scenario"]++
				err = runnable(text)
			default:
				err = fmt.Errorf("nobody knows what this is")
			}
			if err != nil {
				t.Errorf("%s: %v\n%s", name, err, m[2])
			}
		}
	}
	if kinds["pipeline"] < 4 || kinds["known issues"] != 2 || kinds["scenario"] < 6 {
		t.Errorf("found %v, so this test does not look at the right places", kinds)
	}
}

func runnable(text string) error {
	sc, err := scenariofile.Parse([]byte(text))
	if err != nil {
		return err
	}
	spec, err := scenariofile.Expand(sc)
	if err != nil {
		return err
	}
	_, err = spec.Ready()
	return err
}

// knownInputs checks what a pipeline passes to the action.
func knownInputs(text string, inputs map[string]any) error {
	with := regexp.MustCompile(`(?m)uses: chordpli/tmula@.*\n\s+with:\n((?:\s+[a-z-]+:.*\n)+)`).FindStringSubmatch(text)
	if with == nil {
		return fmt.Errorf("no inputs found")
	}
	var passed map[string]any
	if err := yaml.Unmarshal([]byte(with[1]), &passed); err != nil {
		return err
	}
	for name := range passed {
		if _, ok := inputs[name]; !ok {
			return fmt.Errorf("the action has no input %q, only %v", name, slices.Sorted(maps.Keys(inputs)))
		}
	}
	return nil
}

// TestKeysInTheDocs: what a sentence shows of a scenario, such as `open: { from: 20 }`,
// has to be a part of one.
func TestKeysInTheDocs(t *testing.T) {
	const flow = "target: http://localhost:3000\nflow: [{ id: a, request: GET / }]\n"
	auth := func(strategy string) string {
		return flow + "auth: { strategy: " + strategy + ", SNIPPET }\n"
	}
	login := "auth: { strategy: login, users: [{ subject: a, token: b }], login: { flow: [{ id: in, request: POST /login }], SNIPPET } }\n"
	places := map[string]string{ // by the first key
		"open": flow + "SNIPPET", "users": flow + "SNIPPET", "limits": flow + "SNIPPET", "metrics": flow + "SNIPPET",
		"probe": flow + "SNIPPET", "deviationRate": flow + "SNIPPET",
		"thinkMs": flow + "open: { rate: 1, SNIPPET }", "source": auth("pool"), "usersPattern": auth("pool"),
		"mint": auth("mint"), "exec": auth("exec"), "signup": auth("bootstrap-signup"), "login": auth("login"),
		"scope": flow + login, "capture": flow + login,
		"body":    "target: http://localhost:3000\nflow: [{ id: a, request: GET /, SNIPPET }]\n",
		"extract": "target: http://localhost:3000\nflow: [{ id: a, request: GET /, SNIPPET }]\n",
		"headers": "target: http://localhost:3000\nflow: [{ id: a, request: GET /, SNIPPET }]\n",
	}
	// These belong somewhere else: into a request to the API, and into a workflow of GitHub.
	elsewhere := map[string]func(code string) error{
		"targetEnv": func(code string) error { return yaml.UnmarshalStrict([]byte(code), &api.RunSpec{}) },
		"TOKEN":     func(string) error { return nil },
	}
	key := regexp.MustCompile(`^([a-zA-Z]+): \S`)
	seen := 0
	for _, name := range docs {
		for _, code := range snippets(readDoc(t, name)) {
			m := key.FindStringSubmatch(code)
			if m == nil {
				continue
			}
			if check := elsewhere[m[1]]; check != nil {
				if err := check(code); err != nil {
					t.Errorf("%s: %s\n%v", name, code, err)
				}
				continue
			}
			place, ok := places[m[1]]
			if strings.HasPrefix(code, "users: [") {
				place = auth("pool")
			}
			if !ok {
				t.Errorf("%s: where in a scenario does this belong? %s", name, code)
				continue
			}
			seen++
			code = strings.NewReplacer("[…]", "[{ id: b, request: POST /b }]", "…", "x").Replace(code)
			if _, err := scenariofile.Parse([]byte(strings.Replace(place, "SNIPPET", code, 1))); err != nil {
				t.Errorf("%s: %s\n%v", name, code, err)
			}
		}
	}
	if seen < 20 {
		t.Errorf("only %d snippets found, so this test does not look at the right places", seen)
	}
}
