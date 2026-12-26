package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/chordpli/tmula/server/internal/bench"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// benchOptions are the flags of `tmula bench`.
type benchOptions struct {
	target, get, post string
	users, maxSteps   int
	timeout           time.Duration
	forSec            int
	seed              int64
	json, yes         bool
}

func benchFlags(l lang) (*flag.FlagSet, *benchOptions) {
	fs, o := newFlags("tmula bench", l), &benchOptions{}
	fs.StringVar(&o.target, "target", "", l.say("`URL` of the server to send to", "요청을 보낼 서버 `주소`"))
	fs.StringVar(&o.get, "get", "", l.say("send GET to this `path` instead of a scenario", "시나리오 대신 이 `경로`로 GET을 보내요"))
	fs.StringVar(&o.post, "post", "", l.say("send POST to this `path` instead of a scenario", "시나리오 대신 이 `경로`로 POST를 보내요"))
	fs.IntVar(&o.users, "users", 50, l.say("send `N` visitors at once (default 50)", "방문자 `N`명을 한꺼번에 보내요(기본값 50)"))
	o.forSec = 5
	lengthFlag(fs, &o.forSec, "for", l.say("go on for this `time`, e.g. 20, 20s or 1m (default 5s)", "이 `시간` 동안 계속해요. 예: 20, 20s, 1m(기본값 5s)"), l)
	fs.IntVar(&o.maxSteps, "max-steps", 0, l.say(
		"let each of them take at most `N` steps (default: the length of the scenario)",
		"한 방문자가 많아야 `N`단계까지 가요(기본값: 시나리오 길이)"))
	fs.DurationVar(&o.timeout, "timeout", 10*time.Second, l.say("give up on an answer after this `time` (default 10s)", "답을 이 `시간`까지만 기다려요(기본값 10s)"))
	fs.Int64Var(&o.seed, "seed", 0, l.say("`number` that picks the visits (default 1)", "방문을 고르는 `숫자`(기본값 1)"))
	fs.BoolVar(&o.json, "json", false, l.say("print the result as JSON", "결과를 JSON으로 출력해요"))
	fs.BoolVar(&o.yes, "yes", false, l.say("send to a server that is not on this machine without asking", "이 컴퓨터에 있지 않은 서버에도 묻지 않고 보내요"))
	return fs, o
}

// runBench implements `tmula bench`: it sends a scenario or a single request as fast as
// this machine can, without the engine's rate cap, and prints how fast that was.
func runBench(args []string) error {
	l := langOf(args)
	fs, o := benchFlags(l)
	files, err := parseFlags(fs, args, l)
	if err != nil {
		return err
	}
	if len(files) > 1 {
		return l.fail(
			fmt.Sprintf("one file at a time, please; there is also %q", files[1]),
			fmt.Sprintf("파일은 하나만 쓸 수 있어요. %q도 적혀 있어요", files[1]))
	}
	file := ""
	if len(files) == 1 {
		file = files[0]
	}

	if o.users <= 0 {
		return l.fail("--users has to be 1 or more", "--users는 1 이상이어야 해요")
	}
	sc, err := buildScenario(file, o.target, o.get, o.post, l)
	if err != nil {
		return err
	}
	if sc.Target == "" {
		return l.fail(
			"where to send it? Add --target http://localhost:3000",
			"어디로 보낼까요? 주소를 붙여 주세요: --target http://localhost:3000")
	}

	spec, err := scenariofile.Expand(sc)
	if err != nil {
		return err
	}

	spec.Users, spec.UserCount, spec.Workload, spec.Probe = nil, o.users, nil, nil
	spec.CredentialPool, spec.LoginFlow = nil, nil // so what the steps say stays as it is
	if spec, err = spec.Ready(); err != nil {
		return err
	}
	load := l.say(
		fmt.Sprintf("as many as this machine can in %d seconds", o.forSec),
		fmt.Sprintf("%d초 동안 이 컴퓨터가 보낼 수 있는 만큼", o.forSec))
	if err := confirmTarget(context.Background(), spec, load, o.yes, l); err != nil {
		return err
	}

	ms := o.maxSteps
	if ms <= 0 {
		ms = spec.MaxSteps
	}

	sd := o.seed
	if sd == 0 {
		sd = spec.Seed
	}

	opts := bench.Options{
		BaseURL:   spec.TargetEnv.BaseURL,
		Graph:     spec.Graph,
		Templates: spec.Templates,
		Start:     spec.Start,
		Users:     o.users,
		MaxSteps:  ms,
		Timeout:   o.timeout,
		For:       time.Duration(o.forSec) * time.Second,
		Seed:      sd,
	}

	ctx := context.Background()
	result, err := bench.Run(ctx, opts)
	if err != nil {
		return fmt.Errorf("bench: %w", err)
	}

	if o.json {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(result)
	}
	printBench(os.Stdout, l, result)
	return nil
}

// buildScenario reads the file or, when there is none, makes a scenario of the single
// request in --get or --post. A --target goes before the one in the file.
func buildScenario(file, target, get, post string, l lang) (scenariofile.Scenario, error) {
	if file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return scenariofile.Scenario{}, l.fail(
				fmt.Sprintf("cannot read %s: %v", file, err),
				fmt.Sprintf("%s 파일을 읽을 수 없어요: %v", file, err))
		}
		sc, err := scenariofile.Parse(data)
		if err == nil && target != "" {
			sc.Target = target
		}
		return sc, err
	}
	switch {
	case get == "" && post == "":
		return scenariofile.Scenario{}, l.fail(
			"what to send? Name a scenario file, or a path: --get /health",
			"무엇을 보낼까요? 시나리오 파일이나 --get /health 같은 경로를 적어 주세요")
	case get != "" && post != "":
		return scenariofile.Scenario{}, l.fail(
			"one request at a time, please: --get or --post",
			"한 번에 요청 하나만 쓸 수 있어요. --get과 --post 중 하나를 고르세요")
	}
	request := "GET " + get
	if post != "" {
		request = "POST " + post
	}
	return scenariofile.Scenario{Target: target, Flow: []scenariofile.Step{{ID: "step", Request: request}}}, nil
}

func printBench(w io.Writer, l lang, r bench.Result) {
	fmt.Fprintln(w, l.say(
		fmt.Sprintf("%s requests/s with %s at once.", rate(r.AchievedRPS), plural(r.TargetConcurrency, "visitor")),
		fmt.Sprintf("방문자 %s명을 한꺼번에 보내니 초당 %s건이 오갔어요.", comma(r.TargetConcurrency), rate(r.AchievedRPS))))
	fmt.Fprintln(w, l.say(
		fmt.Sprintf("  %s in %s. Half were answered within %s, 95%% within %s, 99%% within %s.",
			plural(r.TotalRequests, "request"), millis(l, r.DurationMs), millis(l, r.P50), millis(l, r.P95), millis(l, r.P99)),
		fmt.Sprintf("  %s 동안 %s건을 보냈어요. 절반은 %s, 95%%는 %s, 99%%는 %s 안에 답을 받았어요.",
			millis(l, r.DurationMs), comma(r.TotalRequests), millis(l, r.P50), millis(l, r.P95), millis(l, r.P99))))
	if r.ErrorRate > 0 {
		fmt.Fprintln(w, l.say(
			fmt.Sprintf("  %.1f%% of them failed. An error is often quicker than an answer, so the numbers may flatter.", 100*r.ErrorRate),
			fmt.Sprintf("  %.1f%%는 실패했어요. 오류는 제대로 된 답보다 빨리 올 때가 많아서, 실제보다 좋게 나온 숫자일 수 있어요.", 100*r.ErrorRate)))
	}
}
