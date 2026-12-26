package main

import (
	"flag"
	"strings"
	"testing"
)

// TestHelpShowsEveryFlagOnce: a flag that no group lists is a flag nobody can find. One
// without a description is a former name, which still works and is not to be found.
func TestHelpShowsEveryFlagOnce(t *testing.T) {
	for _, c := range commands() {
		if c.flags == nil {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			fs := c.flags(english)
			listed := make(map[string]int)
			for _, g := range c.groups {
				for _, name := range g.names {
					listed[name]++
					if fs.Lookup(name) == nil {
						t.Errorf("help lists --%s, which the command does not have", name)
					}
				}
			}
			fs.VisitAll(func(f *flag.Flag) {
				want := 1
				if f.Usage == "" {
					want = 0
				}
				if listed[f.Name] != want {
					t.Errorf("help lists --%s %d times, want %d", f.Name, listed[f.Name], want)
				}
			})
			for _, name := range c.short {
				if listed[name] != 1 {
					t.Errorf("the short help shows --%s, which no group lists", name)
				}
			}
		})
	}
}

// TestHelpInBothLanguages: every command explains itself, in words and with its flags,
// and the Korean text is not the English one.
func TestHelpInBothLanguages(t *testing.T) {
	text := func(args ...string) string {
		out, err := captureStdoutErr(t, func() error { return run(args) })
		if err != nil {
			t.Fatalf("tmula %s: %v", strings.Join(args, " "), err)
		}
		return out
	}
	en, ko := text("help", "--lang", "en"), text("help", "--lang", "ko")
	for _, c := range commands() {
		if !strings.Contains(en, "  "+c.name+" ") || !strings.Contains(ko, "  "+c.name+" ") {
			t.Errorf("the overview leaves out %q", c.name)
		}
		if c.what(english) == c.what(korean) {
			t.Errorf("%q is described in one language only", c.name)
		}
		if c.flags == nil {
			continue
		}
		// `tmula help run` and `tmula run --help` are the same page.
		first := text("help", c.name, "--lang", "en")
		if other := text(c.name, "--help", "--lang", "en"); other != first {
			t.Errorf("tmula %s --help differs from tmula help %s", c.name, c.name)
		}
		if n := len(c.short); n > 0 && (strings.Count(first, "\n  --") != n || !strings.Contains(first, "tmula "+c.name+" --help-all")) {
			t.Errorf("the short help of %s shows other flags than %q, or not where the others are:\n%s", c.name, c.short, first)
		}
		page, korean := text(c.name, "--help-all", "--lang", "en"), text(c.name, "--help-all", "--lang", "ko")
		c.flags(english).VisitAll(func(f *flag.Flag) {
			if f.Usage == "" {
				return
			}
			if !strings.Contains(page, "  --"+f.Name) || !strings.Contains(korean, "  --"+f.Name) {
				t.Errorf("the help of %s does not show --%s", c.name, f.Name)
			}
			_, usage := flag.UnquoteUsage(c.flags("ko").Lookup(f.Name))
			if _, same := flag.UnquoteUsage(f); usage == same {
				t.Errorf("--%s of %s is described in one language only", f.Name, c.name)
			}
		})
	}
	for _, line := range strings.Split(en+ko+text("run", "--help", "--lang", "ko"), "\n") {
		if cells(line) > 80 && !strings.Contains(line, "tmula run ") {
			t.Errorf("%d columns, want at most 80: %q", cells(line), line)
		}
	}
}
