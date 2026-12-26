package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/demo"
	"github.com/chordpli/tmula/server/internal/fill"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// demoOptions are the flags of `tmula demo`, and what a test has to replace: the
// browser, so that no window opens, and the wait at the end.
type demoOptions struct {
	addr        string
	forSec      int
	noBrowser   bool
	openBrowser func(url string) error
	interrupted func() (context.Context, context.CancelFunc)
	leave       bool // end after the result instead of waiting for Ctrl-C
}

func demoFlags(l lang) (*flag.FlagSet, *demoOptions) {
	fs, o := newFlags("tmula demo", l), &demoOptions{}
	lengthFlag(fs, &o.forSec, "for", l.say(
		"take this `time` for the climb, e.g. 40, 40s or 2m (default 40s)",
		"이 `시간`에 걸쳐 늘려요. 예: 40, 40s, 2m(기본값 40s)"), l)
	lengthFlag(fs, &o.forSec, "duration", "", l) // its former name
	fs.StringVar(&o.addr, "addr", "", addrUsage(l))
	fs.BoolVar(&o.noBrowser, "no-browser", false, noBrowserUsage(l))
	return fs, o
}

// runDemo implements `tmula demo`: what `tmula run` does, on a shop that comes with
// tmula, so that everybody sees an answer before they have to find their own log.
func runDemo(args []string) error {
	l := langOf(args)
	fs, o := demoFlags(l)
	rest, err := parseFlags(fs, args, l)
	switch {
	case err != nil:
		return err
	case len(rest) > 0:
		return l.fail(
			fmt.Sprintf("the demo brings its own log. For yours: tmula %s --target %s", shellWord(rest[0]), exampleTarget),
			fmt.Sprintf("데모는 자기 로그를 써요. 내 로그를 시험하려면: tmula %s --target %s", shellWord(rest[0]), exampleTarget))
	}
	o.interrupted = untilInterrupted
	o.openBrowser = openBrowser
	if _, tty := terminalSize(os.Stdout); !tty {
		o.noBrowser = true
	}
	_, err = playDemo(*o, l)
	return err
}

func playDemo(o demoOptions, l lang) (cliReport, error) {
	ln, _, err := listenConsole(o.addr, l)
	if err != nil {
		return cliReport{}, err
	}
	shop := &demoShop{}
	defer shop.close()
	eng := serveEngine(ln, api.WithDemo(shop.open), api.WithStore(ownFolder()))
	defer eng.stop()
	target, log, err := shop.open(context.Background())
	if err != nil {
		return cliReport{}, err
	}

	run := &runOptions{target: target, forSec: o.forSec}
	src := source{kind: kindLog, file: "shop-access.log"}
	if src.sc, src.log, err = importScenarioStats(log, src.kind, src.file); err != nil {
		return cliReport{}, err
	}
	if src.pasted, err = fill.Parse(demo.Requests); err != nil {
		return cliReport{}, err
	}
	spec, err := run.build(&src, l)
	if err != nil {
		return cliReport{}, err
	}
	src.notes = nil // where the bodies come from is of no interest here
	ready, err := spec.Ready()
	if err != nil {
		return cliReport{}, err
	}

	stop, release := o.interrupted()
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), plannedTime(ready)+runGrace)
	defer cancel()
	fmt.Fprintln(os.Stderr, l.say(
		"A small shop with three planted faults has just opened on this machine.",
		"일부러 고장 낸 곳이 셋 있는 작은 쇼핑몰을 이 컴퓨터에 열었어요."))
	rep, err := watchRun(ctx, stop, eng, src, spec, ready, l, func(runID string) {
		address := consoleURL(ln.Addr().String()) + "/?run=" + runID
		fmt.Fprintln(os.Stderr, l.say("Watch it in the browser: ", "브라우저에서 보기: ")+address)
		fmt.Fprintln(os.Stderr)
		if !o.noBrowser {
			// The address is on the screen, so a machine without a browser loses nothing.
			_ = o.openBrowser(address)
		}
	})
	if err != nil {
		return cliReport{}, err
	}
	printResult(screenOf(os.Stdout), l, rep, nil)
	if stop.Err() != nil {
		return rep, nil
	}
	if rep.Run.Status != "killed" { // somebody may have stopped it in the browser
		reveal(screenOf(os.Stdout), l, rep.Verdict)
	}
	fmt.Println()
	fmt.Println(l.say("Now with your own log", "이제 내 로그로 해 보기"))
	fmt.Println("  " + commandLine([]string{"access.log", "--target", exampleTarget}))
	if !o.leave {
		fmt.Fprintln(os.Stderr, "\n"+l.say(
			"The shop and the console stay open. Press Ctrl-C to close them.",
			"쇼핑몰과 콘솔은 계속 열려 있어요. 닫으려면 Ctrl-C를 누르세요."))
		<-stop.Done()
	}
	return rep, nil
}

// reveal tells what was wrong with the shop and whether the run found it.
func reveal(s screen, l lang, v *verdict.Analysis) {
	step := func(label string) verdict.Step {
		for _, st := range v.Steps {
			if st.Label == label {
				return st
			}
		}
		return verdict.Step{}
	}
	checkout := step("POST /checkout")
	planted := []struct {
		found bool
		what  string
	}{
		{v.Outcome == verdict.OutcomeBroke && v.Step == checkout.ID && checkout.Cause == verdict.CauseLoad, l.say(
			fmt.Sprintf("The checkout has only %d database connections, so it gives up in a crowd.", demo.CheckoutConns),
			fmt.Sprintf("결제는 데이터베이스 연결이 %d개뿐이라 사람이 몰리면 포기해요.", demo.CheckoutConns))},
		{step("POST /cart").Cause == verdict.CauseBug, l.say(
			fmt.Sprintf("One of the %d servers behind the cart is broken, crowd or not.", demo.CartServers),
			fmt.Sprintf("장바구니를 맡은 서버 %d대 중 1대가 고장이에요. 사람 수와는 상관없어요.", demo.CartServers))},
		{step("GET /product/{id}").AlwaysFails("/product/" + demo.BrokenProduct), l.say(
			fmt.Sprintf("Product %s can't be opened. All others can.", demo.BrokenProduct),
			fmt.Sprintf("상품 %s번만 열리지 않아요. 나머지 상품은 괜찮아요.", demo.BrokenProduct))},
	}
	fmt.Fprintf(s.w, "\n%s\n", s.paint(bold, l.say("What was planted in the shop", "쇼핑몰에 심어 둔 고장")))
	missed := l.say("not found", "못 찾음")
	margin := cells(missed) + 4
	for _, p := range planted {
		mark, st := l.say("found", "찾음"), green
		if !p.found {
			mark, st = missed, yellow
		}
		what := strings.Join(wrap(p.what, s.width-margin), "\n"+strings.Repeat(" ", margin))
		fmt.Fprintf(s.w, "  %s  %s\n", s.paint(st, padRight(mark, cells(missed))), what)
	}
}

// openBrowser opens a page in the default browser.
func openBrowser(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "linux":
		return exec.Command("xdg-open", url).Start()
	default:
		return fmt.Errorf("no browser opener for %s", runtime.GOOS)
	}
}
