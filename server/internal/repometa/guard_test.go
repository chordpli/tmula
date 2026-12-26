package repometa

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGuard: the hook for Claude Code stops an agent that is about to send load to a
// server outside the network, however it writes the command, and leaves all others alone.
func TestGuard(t *testing.T) {
	for _, tool := range []string{"bash", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("the hook needs %s: %v", tool, err)
		}
	}
	hook := filepath.Join(repoRoot(t), ".claude", "hooks", "tmula-guard.sh")
	dir := t.TempDir()
	for name, text := range map[string]string{
		"access.log":   `10.0.0.1 - - [24/Dec/2026:08:00:00 +0900] "GET / HTTP/1.1" 200 12 "https://shop.example.com/" "Mozilla/5.0"` + "\n",
		"json.log":     "{\"target\": \"https://shop.example.com\", \"status\": 200}\n{\"status\": 200}\n",
		"near.yaml":    "# https://shop.example.com\ntarget: http://localhost:3000 # a copy of https://shop.example.com\nflow: [{ id: a, request: GET / }]\n",
		"far.yaml":     "seed: 2\ntarget: \"https://shop.example.com\"\nflow: [{ id: a, request: GET / }]\n",
		"far.json":     `{"target": "https://shop.example.com", "flow": [{"id": "a", "request": "GET /"}]}`,
		"far-caps.yml": "Target: https://shop.example.com\nflow: [{ id: a, request: GET / }]\n",
		"far-flow.yml": "{target: https://shop.example.com, flow: [{id: a, request: GET /}]}\n",
		"near.oas":     "openapi: 3.0.0\ninfo: { license: { url: https://example.com/license } }\nservers:\n  - url: http://localhost:3000\npaths:\n  /a: { get: { description: see https://shop.example.com } }\n",
		"far.oas":      "openapi: 3.0.0\nservers:\n  - description: live\n    url: https://shop.example.com/v1\npaths:\n  /a: { get: {} }\n",
		"no-host.oas":  "openapi: 3.0.0\nservers:\n  - url: /api/v3\npaths:\n  /a: { get: {} }\n",
		"far.har":      `{"log": {"entries": [{"request": {"method": "GET", "url": "https://shop.example.com/"}}]}}`,
		"near.har":     `{"log": {"entries": [{"request": {"method": "GET", "url": "http://localhost:3000/"}}, {"request": {"method": "GET", "url": "https://stats.example.com/"}}]}}`,
		"known.yaml":   "- { category: fails, where: a, reason: b }\n",

		"far-last.yaml":    "{flow: [{id: a, request: GET /}], target: \"https://shop.example.com\"}\n",
		"far-bom.yaml":     "\ufefftarget: https://shop.example.com\nflow: [{ id: a, request: GET / }]\n",
		"far-bom.json":     "\ufeff" + `{"target": "https://shop.example.com", "flow": [{"id": "a", "request": "GET /"}]}`,
		"far-doc.yaml":     "--- {target: https://shop.example.com, flow: [{id: a, request: GET /}]}\n",
		"far-flow.oas":     "openapi: 3.0.0\nservers: [{ url: https://shop.example.com/v1 }]\npaths:\n  /a: { get: {} }\n",
		"far-all-flow.oas": "{openapi: 3.0.0, servers: [{url: 'https://shop.example.com/v1'}], paths: {/a: {get: {}}}}\n",
		"far-comment.oas":  "openapi: 3.0.0\r\nservers:\r\n# the live one\r\n\r\n- url: https://shop.example.com/v1\r\npaths:\r\n  /a: { get: {} }\r\n",
		"far-below.yaml":   "target:\n  https://shop.example.com\nflow: [{ id: a, request: GET / }]\n",
		"far-moved.yaml":   "  target: https://shop.example.com\n  flow: [{ id: a, request: GET / }]\n",
		"near-host.yaml": "flow:\n  - id: a\n    request: POST /\n    headers:\n      Host: shop.example.com\n    body:\n      target: shop.example.com\n" +
			"target: http://localhost:3000\n",
		"far.yaml.gz":     zipped(t, "target: https://shop.example.com\nflow: [{ id: a, request: GET / }]\n"),
		"odd.json":        `{"servers": 5, "paths": {}}`,
		"users.csv":       "token\nx\n",
		"sub/near.yaml":   "target: https://shop.example.com\nflow: [{ id: a, request: GET / }]\n",
		"sub/second.yaml": "target: http://localhost:3000\nflow: [{ id: a, request: GET / }]\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// ask returns what the hook says to a command, or "" if it lets it pass.
	ask := func(t *testing.T, command string, env ...string) string {
		t.Helper()
		input, err := json.Marshal(map[string]any{"cwd": dir, "tool_input": map[string]string{"command": command}})
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", hook)
		cmd.Env = append(append(os.Environ(), "CLAUDE_PROJECT_DIR="+dir, "TMULA_ALLOW_TARGET="), env...)
		cmd.Stdin = bytes.NewReader(input)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		switch {
		case err == nil && len(out) == 0:
			return ""
		case errors.As(err, &exit) && exit.ExitCode() == 2:
			return string(out)
		}
		t.Fatalf("%s: %v\n%s", command, err, out)
		return ""
	}

	passes := []string{
		"ls -la",
		"tmula",
		"tmula version && curl https://shop.example.com",
		"tmula access.log",
		"tmula far.yaml", // only looks
		"tmula run access.log",
		"tmula run json.log",
		"tmula run near.yaml",
		"tmula run near-host.yaml",
		"tmula run near.oas",
		"tmula run near.har",
		"tmula run no-host.oas",
		"tmula run --peak 200 near.yaml --known-issues known.yaml > far.yaml",
		"tmula run access.log --target http://localhost:3000 --curl far.yaml",
		"tmula access.log --target 192.168.0.7:8080 --yes",
		"tmula bench --get / --target http://[::1]:8080",
		"tmula run --help | head -20",
		"tmula help run",
		"tmula init access.log --target https://shop.example.com --out journey.yaml",
		"tmula serve --allow-host tmula.example.com",
		"docker build -t tmula . && docker run --rm -p 127.0.0.1:8080:8080 tmula",
		"go test ./server/cmd/tmula -run TestFar",
		`git commit -m "Explain tmula run access.log"`,
		`grep -rn "tmula run missing.yaml" docs`,
		"tmula run near.yaml --seed $(date +%s) --summary $(pwd)/out.md",
		"cd sub && tmula run second.yaml",
		"(cd sub && ls); tmula run near.yaml",
		"cat access.log | tmula run - --target http://localhost:3000",
		"git commit -m \"$(cat <<'EOF'\nSay what tmula run missing.yaml does\nEOF\n)\"",
	}
	each := func(name string, commands []string, check func(t *testing.T, command string)) {
		t.Run(name, func(t *testing.T) { // every question starts a shell and Python, so all at once
			for _, command := range commands {
				t.Run("", func(t *testing.T) {
					t.Parallel()
					check(t, command)
				})
			}
		})
	}
	each("passes", passes, func(t *testing.T, command string) {
		if said := ask(t, command); said != "" {
			t.Errorf("%s\nwas blocked: %s", command, said)
		}
	})

	stopped := []string{
		"tmula run access.log --target https://shop.example.com --yes",
		"tmula run access.log --target https://shop.example.com",
		"tmula access.log --target https://shop.example.com --yes",
		"tmula access.log --yes --target=shop.example.com",
		"tmula access.log -target shop.example.com:8080",
		"tmula bench --get / --target https://shop.example.com",
		"tmula run far.yaml",
		"tmula run far.json",
		"tmula run far-caps.yml",
		"tmula run far-flow.yml",
		"tmula run far.oas",
		"tmula run far.har",
		"tmula far.yaml --json --yes",
		"tmula run --yes ./far.yaml",
		"go run ./server/cmd/tmula run far.yaml",
		"cd /; ./bin/tmula run " + filepath.Join(dir, "far.yaml") + "; ls",
		"true && (tmula run near.yaml; tmula run far.yaml) | tee out.txt",
		"tmula run access.log \\\n  --target https://shop.example.com",
		"tmula version\ntmula run far.yaml",
		`bash -c "tmula run access.log --target https://shop.example.com"`,
		"echo it's on; tmula run access.log --target https://shop.example.com",
		"tmula run access.log --target http://localhost@shop.example.com",

		// A command in the middle of another one.
		"tmula run access.log --seed $(date +%s) --target https://shop.example.com --yes",
		"tmula run near.yaml --peak $((50*2)) --target https://shop.example.com --yes",
		"tmula run near.yaml --auth-source $(pwd)/users.csv --target https://shop.example.com --yes",
		"tmula run near.yaml --seed `date +%s` --target https://shop.example.com --yes",
		"tmula run <(envsubst < near.yaml) --target https://shop.example.com --yes",
		"tmula run near.yaml > >(tee out.txt) --target https://shop.example.com --yes",
		`OUT="$(tmula run far.yaml --yes)"`,
		"echo $(tmula run near.yaml --yes) && tmula run far.yaml --yes",
		// Other shapes of a file.
		"tmula run far-last.yaml",
		"tmula run far-bom.yaml",
		"tmula run far-bom.json",
		"tmula run far-doc.yaml",
		"tmula run far-flow.oas",
		"tmula run far-all-flow.oas",
		"tmula run far-comment.oas",
		"tmula run far-below.yaml",
		"tmula run far-moved.yaml",
		"tmula run far.yaml.gz",
		"cd sub && tmula run near.yaml",
		"(cd sub; tmula run near.yaml --yes)",
		// Other names for the program and its flags.
		"go run ./server/cmd/tmula/ run far.yaml",
		"go run github.com/chordpli/tmula/server/cmd/tmula@latest run far.yaml",
		"T=./bin/tmula; $T run far.yaml --yes",
		"alias t=tmula; t run far.yaml",
		"$(which tmula) run far.yaml --yes",
		"`which tmula` run far.yaml --yes",
		`"$(command -v tmula)" run far.yaml --yes`,
		"tmula far.yaml -json",
		"tmula far.yaml --json=true",
	}
	each("stopped", stopped, func(t *testing.T, command string) {
		if said := ask(t, command); !strings.Contains(said, "'shop.example.com'") {
			t.Errorf("%s\nshould have been blocked, the hook said %q", command, said)
		}
	})
	unknown := []string{
		"tmula run missing.yaml",
		`tmula run "$D/near.yaml"`,
		"tmula run access.log --target $URL",
		`tmula run access.log --target "$(cat url.txt)" --yes`,
		"tmula access.log --target https://{region}.example.com",
		"cat far.yaml | tmula run - --yes",
		"tmula run - < far.yaml",
		"echo far.yaml | xargs tmula run --yes",
		"echo https://shop.example.com | xargs tmula run near.yaml --yes --target",
		`U=https://shop.example.com; bash -c "tmula run near.yaml --target $U --yes"`,
		`OUT="$(tmula run $F --yes)"`,
		"cd sub && tmula run far.yaml",
		"tmula run odd.json",
	}
	each("unknown", unknown, func(t *testing.T, command string) {
		if said := ask(t, command); !strings.Contains(said, "can't tell where this run goes") {
			t.Errorf("%s\nshould have been blocked, the hook said %q", command, said)
		}
	})

	far := "tmula run access.log --yes --target https://shop.example.com"
	if said := ask(t, far, "TMULA_ALLOW_TARGET=other.test, shop.example.com"); said != "" {
		t.Errorf("a host the user has opened in the environment is blocked: %s", said)
	}
	allow := filepath.Join(dir, ".tmula-allow")
	if err := os.WriteFile(allow, []byte("# shop.example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ask(t, far) == "" {
		t.Error("a comment in .tmula-allow has opened a host")
	}
	if err := os.WriteFile(allow, []byte("# our test shop\nshop.example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if said := ask(t, far); said != "" {
		t.Errorf("a host the user has opened in .tmula-allow is blocked: %s", said)
	}
}

func zipped(t *testing.T, text string) string {
	t.Helper()
	var b strings.Builder
	w := gzip.NewWriter(&b)
	if _, err := w.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}
