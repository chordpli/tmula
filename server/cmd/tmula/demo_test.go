package main

import (
	"bytes"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/verdict"
)

// demoWith fills in what a test has to replace: no window opens, and the demo ends
// after its result.
func demoWith(o demoOptions) demoOptions {
	if o.openBrowser == nil {
		o.openBrowser = func(string) error { return nil }
	}
	if o.interrupted == nil {
		o.interrupted = func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }
	}
	o.leave = true
	return o
}

// TestDemo plays the whole demo with a shorter climb: the shop, its log, the run in the
// console, the answer, and what had been planted.
func TestDemo(t *testing.T) {
	var opened string
	o := demoWith(demoOptions{addr: "127.0.0.1:0", forSec: 12, openBrowser: func(url string) error { opened = url; return nil }})
	var rep cliReport
	var progress string
	out, err := captureStdoutErr(t, func() (err error) {
		progress, err = captureStderr(t, func() (err error) { rep, err = playDemo(o, english); return err })
		return err
	})
	if err != nil {
		t.Fatalf("demo: %v\n%s%s", err, progress, out)
	}
	v := rep.Verdict
	if v == nil || v.Outcome != verdict.OutcomeBroke || v.Step != "post_checkout" || v.StepByID(v.Step).Cause != verdict.CauseLoad {
		t.Fatalf("the demo has to find that the checkout breaks first, and that it is the load:\n%s%s", progress, out)
	}
	for _, want := range []string{
		v.Text["en"].Headline,
		"found      The checkout has only 2 database connections",
		"What was planted in the shop",
		" access.log --target http://localhost:3000",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the result lacks %q:\n%s", want, out)
		}
	}
	// The console shows this very run, live.
	if !strings.HasPrefix(opened, "http://127.0.0.1:") || !strings.HasSuffix(opened, "/?run="+rep.Run.ID) {
		t.Errorf("the browser got %q, want the page of run %s", opened, rep.Run.ID)
	}
	if !strings.Contains(progress, opened) {
		t.Errorf("the address is not on the screen, and not every machine has a browser:\n%s", progress)
	}
}

// TestDemoInterrupted: Ctrl-C ends the demo without an error and without a tour of the
// faults it had no time to find. --no-browser opens nothing.
func TestDemoInterrupted(t *testing.T) {
	o := demoWith(demoOptions{addr: "127.0.0.1:0", forSec: 60, noBrowser: true, openBrowser: func(string) error {
		t.Error("--no-browser opened a browser")
		return nil
	}})
	o.interrupted = func() (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx, cancel
	}
	began := time.Now()
	out := captureStdout(t, func() error { _, err := playDemo(o, english); return err })
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("it took %s to stop", took)
	}
	if strings.Contains(out, "What was planted") {
		t.Errorf("an interrupted demo cannot say what it found:\n%s", out)
	}
}

func TestDemoMisuse(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--for", "0s"}, "--for 0s does not work: write a time of at least a second"},
		{[]string{"access.log"}, "tmula access.log --target http://localhost:3000"},
		{[]string{"--addr", taken.Addr().String()}, taken.Addr().String()},
	} {
		if err := runDemo(c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("tmula demo %s: err = %v, want it to contain %q", strings.Join(c.args, " "), err, c.want)
		}
	}
}

// TestDemoLength: `tmula demo` says how long the climb takes the way `tmula run` does,
// and scripts that still use its former flag go on working.
func TestDemoLength(t *testing.T) {
	for args, want := range map[string]int{"--for 90": 90, "--for 2m": 120, "--duration 45s": 45} {
		fs, o := demoFlags(english)
		if _, err := parseFlags(fs, strings.Fields(args), english); err != nil || o.forSec != want {
			t.Errorf("tmula demo %s: %d s, %v; want %d s", args, o.forSec, err, want)
		}
	}
}

// TestReveal: the demo is honest about what it missed.
func TestReveal(t *testing.T) {
	v := &verdict.Analysis{Outcome: verdict.OutcomeBroke, Step: "pay", Steps: []verdict.Step{
		{ID: "pay", Label: "POST /checkout", Cause: verdict.CauseLoad},
		{ID: "cart", Label: "POST /cart", Cause: verdict.CauseUnclear},
		{ID: "product", Label: "GET /product/{id}", OnlyURLs: []string{"/product/1042"}},
	}}
	for l, want := range map[lang][3]string{
		english: {"found      The checkout", "not found  One of", "found      Product 1042"},
		korean:  {"찾음     결제는", "못 찾음  장바구니", "찾음     상품 1042번"},
	} {
		var out bytes.Buffer
		reveal(screen{w: &out, width: 80}, l, v)
		for _, w := range want {
			if !strings.Contains(out.String(), "\n  "+w) {
				t.Errorf("%s: %q is missing:\n%s", l, w, out.String())
			}
		}
		for _, line := range strings.Split(out.String(), "\n") {
			if cells(line) > 80 {
				t.Errorf("%s: longer than the terminal is wide: %q", l, line)
			}
		}
	}
}
