package main

import (
	"errors"
	"flag"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLangOf(t *testing.T) {
	cases := []struct {
		name                string
		args                []string
		all, messages, lang string
		want                lang
	}{
		{name: "nothing set", want: english},
		{name: "LANG", lang: "ko_KR.UTF-8", want: korean},
		{name: "LC_MESSAGES goes before LANG", messages: "ko_KR.UTF-8", lang: "en_US.UTF-8", want: korean},
		{name: "LC_ALL goes before both", all: "C", messages: "ko_KR.UTF-8", lang: "ko_KR.UTF-8", want: english},
		{name: "another language", lang: "de_DE.UTF-8", want: english},
		{name: "the flag goes before the terminal", args: []string{"access.log", "--lang", "en"}, lang: "ko_KR.UTF-8", want: english},
		{name: "the flag with an equals sign", args: []string{"--lang=ko"}, want: korean},
		{name: "a file called lang", args: []string{"lang", "ko"}, want: english},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("LC_ALL", c.all)
			t.Setenv("LC_MESSAGES", c.messages)
			t.Setenv("LANG", c.lang)
			if got := langOf(c.args); got != c.want {
				t.Errorf("langOf(%q) = %q, want %q", c.args, got, c.want)
			}
		})
	}
}

func testFlags() (fs *flag.FlagSet, peak *float64, yes *bool, wait *time.Duration) {
	fs = newFlags("tmula test", english)
	return fs, fs.Float64("peak", 0, "how hard"), fs.Bool("yes", false, "don't ask"), fs.Duration("timeout", 0, "how long")
}

// TestParseFlagsAnywhere: `tmula run access.log --peak 120` is how people write it, and
// Go's own parser would silently ignore the peak.
func TestParseFlagsAnywhere(t *testing.T) {
	fs, peak, yes, wait := testFlags()
	rest, err := parseFlags(fs, []string{"--yes", "access.log", "--peak", "120", "other.log", "--timeout=90s"}, english)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rest, []string{"access.log", "other.log"}) {
		t.Errorf("arguments = %q, want both files", rest)
	}
	if *peak != 120 || !*yes || *wait != 90*time.Second {
		t.Errorf("peak=%v yes=%v timeout=%v, want 120, true, 1m30s", *peak, *yes, *wait)
	}
}

// TestFlagErrors: every complaint names the flag and says what to do instead.
func TestFlagErrors(t *testing.T) {
	cases := []struct {
		args   []string
		en, ko string
	}{
		{[]string{"--peek", "3"}, `unknown flag --peek. Did you mean --peak?`, `혹시 --peak인가요?`},
		{[]string{"--quux"}, `All flags: tmula test --help`, `tmula test --help`},
		{[]string{"--peak"}, `--peak needs a value`, `--peak 뒤에 값이 필요해요`},
		{[]string{"--peak", "lots"}, `--peak lots does not work: it takes a number`, `숫자를 써 주세요`},
		{[]string{"--timeout", "5"}, `--timeout 5 does not work: write it like 90s or 10m`, `90s나 10m처럼`},
		{[]string{"--yes=maybe"}, `--yes maybe does not work: it stands alone, without a value`, `값 없이 혼자 쓰는`},
		{[]string{"--lang", "fr"}, `--lang fr does not work: choose en or ko`, ``},
	}
	for _, c := range cases {
		for l, want := range map[lang]string{english: c.en, korean: c.ko} {
			fs, _, _, _ := testFlags()
			_, err := parseFlags(fs, c.args, l)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s %q: err = %v, want it to say %q", l, c.args, err, want)
			}
		}
	}
	fs, _, _, _ := testFlags()
	if _, err := parseFlags(fs, []string{"-h"}, english); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("-h: err = %v, want flag.ErrHelp so that the caller prints the help", err)
	}
}

// TestLengthFlag: seconds with or without a unit, or minutes. Half a second is a typo,
// and a log file is not a time.
func TestLengthFlag(t *testing.T) {
	for value, want := range map[string]int{
		"40": 40, "40s": 40, "2m": 120, "1m30s": 90, "1500ms": 2,
		"0": 0, "0s": 0, "-5": 0, "500ms": 0, "long": 0, "": 0, "NaN": 0, "99999999999": 0,
	} {
		var seconds int
		fs := newFlags("tmula test", english)
		lengthFlag(fs, &seconds, "for", "", english)
		_, err := parseFlags(fs, []string{"--for", value}, english)
		if seconds != want || (err == nil) != (want > 0) {
			t.Errorf("--for %s = %d s, %v; want %d s", value, seconds, err, want)
		}
		if err != nil && !strings.Contains(err.Error(), "like 40, 40s or 2m") {
			t.Errorf("--for %s: err = %v, want it to show how to write a time", value, err)
		}
	}
}

// TestFlagsOfOtherTools: people who come from another load testing tool write its flags.
func TestFlagsOfOtherTools(t *testing.T) {
	for name, want := range map[string]string{
		"duration": "for", "vus": "users", "concurrency": "users", "rps": "peak", "rate": "peak", "url": "target",
	} {
		fs, _ := runFlags(english)
		if _, err := parseFlags(fs, []string{"--" + name, "30"}, english); err == nil || !strings.Contains(err.Error(), "Did you mean --"+want+"?") {
			t.Errorf("--%s: err = %v, want a hint at --%s", name, err, want)
		}
	}
	// The former flag of the demo works, but is not a name to hand on.
	fs, _ := demoFlags(english)
	if _, err := parseFlags(fs, []string{"--duratoin", "30"}, english); err == nil || strings.Contains(err.Error(), "--duration") {
		t.Errorf("err = %v, want no hint at a flag that help does not list", err)
	}
}

func TestNearest(t *testing.T) {
	known := []string{"run", "demo", "init", "serve", "bench", "version", "help"}
	for word, want := range map[string]string{
		"rnu":      "run",
		"runn":     "run",
		"dmeo":     "demo",
		"sever":    "serve",
		"ver":      "version", // the start of a word is enough
		"versoin":  "version",
		"access":   "",
		"x":        "",
		"tun":      "run",
		"deploy":   "",
		"validate": "",
	} {
		if got := nearest(word, known); got != want {
			t.Errorf("nearest(%q) = %q, want %q", word, got, want)
		}
	}
}
