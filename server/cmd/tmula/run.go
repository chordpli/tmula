package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/auth"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/importer"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/scenariofile"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// errSaid ends a command that has already told on the screen why it failed.
var errSaid = errors.New("see the result above")

// codedError puts one of the errors main has an exit code for into the user's words.
type codedError struct {
	kind error
	text string
}

func (e codedError) Error() string { return e.text }
func (e codedError) Unwrap() error { return e.kind }

// runOptions are the flags of `tmula run`.
type runOptions struct {
	target, get, post string
	yes, insecure     bool
	curl, site        string

	peak             float64
	forSec           int
	skip             []string
	keepGoing, probe bool

	json    bool
	summary string
	timeout time.Duration

	failOnFindings          bool
	baselineFile, baseline  string
	knownIssues             string
	authSource, authFormat  string
	keepAccounts, allowExec bool
	users                   int
	open, rampTo            float64
	seed                    int64
	engine                  string

	given map[string]bool // the flags that stand on the command line
}

// runFlags declares the flags of `tmula run`; commands says in which order help shows
// them.
func runFlags(l lang) (*flag.FlagSet, *runOptions) {
	fs, o := newFlags("tmula run", l), &runOptions{}
	fs.StringVar(&o.target, "target", "", l.say(
		"`URL` of the server to test, e.g. http://localhost:3000",
		"시험할 서버의 `주소`. 예: http://localhost:3000"))
	fs.StringVar(&o.get, "get", "", l.say(
		"test this one `path` with GET instead of a file",
		"파일 대신 이 `경로` 하나만 GET으로 시험해요"))
	fs.StringVar(&o.post, "post", "", l.say(
		"test this one `path` with POST instead of a file",
		"파일 대신 이 `경로` 하나만 POST로 시험해요"))
	fs.BoolVar(&o.yes, "yes", false, l.say(
		"don't ask before sending requests to a server outside this machine and your private network",
		"내 컴퓨터도 사설 네트워크도 아닌 서버로 보낼 때 묻지 않아요"))
	fs.BoolVar(&o.insecure, "insecure", false, l.say(
		"accept any certificate, for a test server with one of its own",
		"인증서를 확인하지 않아요. 자체 인증서를 쓰는 시험 서버에 써요"))

	curlFlag(fs, &o.curl, l)
	siteFlag(fs, &o.site, l)

	fs.Float64Var(&o.peak, "peak", 0, l.say(
		"climb to `N` requests per second (default: ten times the busiest minute in the log, but at least 50 and at most 1000)",
		"초당 `N`건까지 늘려요(기본값: 로그에서 가장 붐빈 1분의 10배, 적어도 50, 많아도 1000)"))
	lengthFlag(fs, &o.forSec, "for", l.say(
		"take this `time` for the climb, e.g. 40, 40s or 2m (default 40s)",
		"이 `시간`에 걸쳐 늘려요. 예: 40, 40s, 2m(기본값 40s)"), l)
	fs.Func("skip", l.say(
		"leave out a `step`, e.g. --skip \"POST /checkout\"; repeat it for more steps",
		"`단계` 하나를 빼요. 예: --skip \"POST /checkout\". 여러 번 쓸 수 있어요"),
		func(v string) error { o.skip = append(o.skip, v); return nil })
	fs.BoolVar(&o.keepGoing, "keep-going", false, l.say(
		"send the crowd even if a step fails for a single visitor",
		"한 사람만 와도 실패하는 단계가 있어도 부하를 보내요"))
	fs.BoolVar(&o.probe, "probe", false, l.say(
		"run a scenario file the way a log is run: one visitor alone, a growing crowd, alone again",
		"시나리오 파일도 로그처럼 시험해요. 한 명씩, 점점 많은 사람, 다시 한 명씩"))

	fs.BoolVar(&o.json, "json", false, l.say("print the whole report as JSON", "보고서 전체를 JSON으로 출력해요"))
	fs.StringVar(&o.summary, "summary", "", l.say(
		"append the result as Markdown to this `file` (default: $GITHUB_STEP_SUMMARY)",
		"결과를 마크다운으로 이 `파일` 끝에 붙여요(기본값: $GITHUB_STEP_SUMMARY)"))
	fs.DurationVar(&o.timeout, "timeout", 0, l.say(
		"give up after this `time`, e.g. 10m (default: the length of the run plus 2m)",
		"이 `시간`이 지나면 포기해요. 예: 10m(기본값: 실행 길이에 2분을 더한 시간)"))

	fs.BoolVar(&o.failOnFindings, "fail-on-findings", false, l.say(
		"exit with 2 if a step breaks or keeps failing",
		"무너지거나 계속 실패하는 단계가 있으면 종료 코드 2로 끝내요"))
	fs.StringVar(&o.baseline, "baseline", "", l.say(
		"compare with an earlier run by its `run id`, and exit with 3 if a problem is new or clearly worse",
		"예전 실행의 `실행 ID`를 주면 그 결과와 비교해서, 새로 생겼거나 뚜렷이 나빠진 문제가 있으면 종료 코드 3으로 끝내요"))
	fs.StringVar(&o.baselineFile, "baseline-file", "", l.say(
		"the same with a saved `report` (from an earlier run with --json)",
		"저장한 `보고서`(예전에 --json으로 받은 파일)와 비교해요"))
	fs.StringVar(&o.knownIssues, "known-issues", "", l.say(
		"YAML `file` of known problems that are let through until a given day",
		"정한 날까지 넘어가도 되는 문제를 적은 YAML `파일`"))

	fs.StringVar(&o.authSource, "auth-source", "", l.say(
		"sign in with the token from this `source`: env:NAME or file:PATH; replaces the auth block of a scenario",
		"이 `출처`의 토큰으로 로그인해요. env:이름 또는 file:경로. 시나리오의 auth 블록 대신 써요"))
	fs.StringVar(&o.authFormat, "auth-format", "", l.say(
		"`format` of that source: tokens (one per line), csv or jsonl",
		"그 출처의 `형식`. tokens(한 줄에 하나), csv, jsonl"))
	fs.BoolVar(&o.keepAccounts, "keep-accounts", false, l.say(
		"keep the accounts a scenario signs up instead of deleting them afterwards",
		"시나리오가 가입시킨 계정을 끝난 뒤 지우지 않고 남겨요"))
	fs.BoolVar(&o.allowExec, "allow-exec", false, l.say(
		"allow a scenario to get tokens from a command on this machine; only for files you trust",
		"시나리오가 이 컴퓨터의 명령으로 토큰을 받아 오게 허용해요. 믿는 파일에만 쓰세요"))

	fs.IntVar(&o.users, "users", 0, l.say(
		"send `N` visitors at once, each making one visit",
		"방문자 `N`명을 한꺼번에 보내요. 한 사람이 한 번씩 방문해요"))
	fs.Float64Var(&o.open, "open", 0, l.say(
		"let `N` new visitors arrive every second, for as long as --for says",
		"--for로 정한 시간 동안 1초마다 새 방문자 `N`명을 보내요"))
	fs.Float64Var(&o.rampTo, "ramp-to", 0, l.say(
		"start with --open visitors per second and end with `N`",
		"--open으로 정한 수에서 시작해 초당 `N`명까지 늘려요"))
	fs.Int64Var(&o.seed, "seed", 0, l.say(
		"`number` that picks the visits; the same number plays the same visits (default 1)",
		"방문을 고르는 `숫자`. 같은 숫자면 같은 방문을 해요(기본값 1)"))
	fs.StringVar(&o.engine, "engine", "", l.say(
		"let the tmula that runs at this `URL` do the work",
		"이 `주소`에 떠 있는 tmula에게 실행을 맡겨요"))
	return fs, o
}

func curlFlag(fs *flag.FlagSet, to *string, l lang) {
	fs.StringVar(to, "curl", "", l.say(
		"fill in what people send, and their login, from this `file` of requests copied from the browser (right-click, Copy as cURL); - reads them from the terminal",
		"브라우저에서 복사한 요청(오른쪽 클릭, cURL로 복사)이 든 `파일`로 사람들이 보내는 내용과 로그인을 채워요. -를 쓰면 터미널에서 읽어요"))
}

func siteFlag(fs *flag.FlagSet, to *string, l lang) {
	fs.StringVar(to, "site", "", l.say(
		"take this `site` from a log or a recording that has requests to several",
		"로그나 기록에 여러 사이트가 섞여 있으면 이 `사이트`를 골라요"))
}

// runScenario implements `tmula run`: one command from what the user has to the
// answer.
func runScenario(args []string) error {
	return playRun(append([]string{"run"}, args...), untilInterrupted)
}

// untilInterrupted returns a context that ends with the first Ctrl-C. After that the
// key does what it always does, so pressing it again quits at once.
func untilInterrupted() (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	return ctx, stop
}

// exampleTarget is the address in a command that still lacks one.
const exampleTarget = "http://localhost:3000"

// lookFlags change what is learned from a file. Whoever writes any other flag has a run
// in mind: `tmula shop.yaml --fail-on-findings` that only took a look would let every
// change pass.
var lookFlags = map[string]bool{"lang": true, "curl": true, "site": true, "skip": true, "auth-source": true, "auth-format": true}

// playRun carries out a command line that starts with "run", or with the file itself:
// `tmula access.log --target URL` is the short way to write the same. The file alone sends
// nothing and shows what was learned from it.
func playRun(words []string, interrupted func() (context.Context, context.CancelFunc)) error {
	l := langOf(words)
	args, short := words, true
	if words[0] == "run" {
		args, short = words[1:], false
	}
	fs, o := runFlags(l)
	files, err := parseFlags(fs, args, l)
	if err != nil {
		return err
	}
	o.given = given(fs)
	if err := o.check(l); err != nil {
		return err
	}
	// Everything a typo can spoil is read before the run: that has to fail in
	// seconds, not after minutes of load.
	gates, err := loadGates(o, l)
	if err != nil {
		return err
	}
	src, err := o.source(files, l)
	if err != nil {
		return err
	}
	look := short
	for name := range o.given {
		look = look && lookFlags[name]
	}
	switch {
	case look:
		o.target = cmp.Or(src.sc.Target, exampleTarget)
		if src.learned() && src.sc.Auth != nil && o.authSource == "" && !signsIn(src.pasted) {
			src.sc.Auth = nil // its secrets are missing, which is no reason not to look
			src.notes = append(src.notes, loginNote(l))
		}
	case o.target == "" && src.sc.Target == "":
		return noTarget(words, src, l)
	}
	spec, err := o.build(&src, l)
	if err != nil {
		return err
	}
	ready, err := spec.Ready()
	if err != nil {
		return err
	}
	probe := ready.Probe != nil
	if err := gates.usable(probe, l); err != nil {
		return err
	}
	for _, note := range []string{madeUpNote(src, l), sentEmpty(ready, src, l)} {
		if note != "" {
			src.notes = append(src.notes, note)
		}
	}
	if look {
		return showJourney(screenOf(os.Stdout), l, withFlag(words, "target", o.target), src, ready)
	}

	load := howMany(ready, l)
	if from := loginFrom(src.sc); from != "" && o.authSource == "" {
		load = l.say(load+", signed in with what "+from+" holds", from+"에 든 값으로 로그인해서 "+load)
	}
	if err := confirmTarget(context.Background(), ready, load, o.yes, l); err != nil {
		return err
	}
	var rep cliReport
	var late error
	if rep.Verdict = o.unreachable(ready); rep.Verdict != nil {
		rep.Run.Status = "completed" // as when a run finds nobody there
	} else {
		eng, err := o.startEngine()
		if err != nil {
			return err
		}
		defer eng.stop()
		if o.baseline != "" {
			if err := gates.fetch(context.Background(), eng, o.baseline, l); err != nil {
				return notRunning(l, o.engine, err)
			}
			if err := gates.usable(probe, l); err != nil {
				return err
			}
		}
		if rep, late, err = o.send(eng, src, spec, ready, l, interrupted); err != nil {
			return err
		}
	}

	now := time.Now()
	result := gates.check(rep, probe, now)
	if o.json {
		// A script that counts them should find an empty list, not null.
		if rep.Findings == nil {
			rep.Findings = []domain.Finding{}
		}
		if rep.Notes == nil {
			rep.Notes = []domain.Text{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return err
		}
	} else {
		o.print(l, rep, nextCommands(l, words, src, ready, rep))
		result.print(screenOf(os.Stdout), l, now)
	}
	if result != nil {
		for _, k := range result.Expired {
			fmt.Fprintln(os.Stderr, l.say("warning: ", "주의: ")+expiredNote(l, k))
		}
	}
	// The summary is written before anything below can end the command: a run that
	// went wrong is exactly when a CI job needs it.
	o.summarize(l, markdownReport(l, rep, result.markdown(l, now)))
	if late != nil {
		return late
	}
	return o.judge(l, rep, result, probe)
}

// noTarget asks for the address by showing the command with one.
func noTarget(words []string, src source, l lang) error {
	line := commandLine(append(slices.Clone(words), "--target", exampleTarget))
	en, ko := "where should the requests go? "+line, "요청을 어디로 보낼까요? "+line
	if src.file != "" {
		look := commandLine([]string{src.file})
		en += "\nTo see what is in the file first, without sending anything: " + look
		ko += "\n아무것도 보내지 않고 파일에 무엇이 있는지 먼저 보려면: " + look
	}
	return l.fail(en, ko)
}

// unreachable asks the target for one page before any load goes there, and returns the
// answer of a run that would meet nobody. A server that takes long may only be waking
// up, so that is no reason to give up. An engine elsewhere may reach what this machine
// can't.
func (o *runOptions) unreachable(ready api.RunSpec) *verdict.Analysis {
	if o.engine != "" {
		return nil
	}
	env := ready.TargetEnv
	switch problem := api.CheckTarget(context.Background(), env.BaseURL, "", env.SkipTLSVerify).Problem; problem {
	case verdict.ProblemRefused, verdict.ProblemNotFound, verdict.ProblemTLS:
		v := verdict.Analyze(verdict.Input{Target: domain.WithoutLogin(env.BaseURL), Problem: problem,
			Requests: []verdict.Request{{Phase: verdict.Alone, Class: obs.TransportClass, Failed: true}}})
		return &v
	default:
		return nil
	}
}

// startEngine returns what will play the run: the engine the user named, or one in this
// process that keeps the result on this machine.
func (o *runOptions) startEngine() (*engine, error) {
	if o.engine != "" {
		return remoteEngine(o.engine), nil
	}
	return localEngine(api.WithAllowExec(o.allowExec), api.WithStore(ownFolder()))
}

// send lets the engine play the run. late says that the time was up before the run was
// over; the report then covers what was sent until then.
func (o *runOptions) send(eng *engine, src source, spec, ready api.RunSpec, l lang, interrupted func() (context.Context, context.CancelFunc)) (rep cliReport, late, err error) {
	limit := cmp.Or(o.timeout, plannedTime(ready)+runGrace)
	ctx, cancel := context.WithTimeoutCause(context.Background(), limit, tookTooLong(l, limit, spec))
	defer cancel()

	stop, release := interrupted()
	defer release()
	rep, err = watchRun(ctx, stop, eng, src, spec, ready, l, nil)
	switch {
	case err != nil && ctx.Err() != nil:
		return rep, nil, context.Cause(ctx)
	case err != nil:
		return rep, nil, notRunning(l, o.engine, err)
	case ctx.Err() != nil && rep.Run.Status == "killed" && stop.Err() == nil:
		return rep, context.Cause(ctx), nil
	}
	return rep, nil, nil
}

// watchRun plays a run and shows how it goes, on stderr: stdout is for the result.
// started, if given, learns the id as soon as there is one.
func watchRun(ctx, stop context.Context, eng *engine, src source, spec, ready api.RunSpec, l lang, started func(runID string)) (cliReport, error) {
	s := screenOf(os.Stderr)
	introduce(s, l, src, ready)
	runID, err := eng.start(ctx, spec)
	if err != nil {
		return cliReport{}, err
	}
	if started != nil {
		started(runID)
	}
	p := newProgress(s, l, ready)
	rep, err := eng.follow(ctx, stop, runID, func(v api.Live) {
		switch pool := ready.CredentialPool; {
		case stop.Err() != nil && pool != nil && pool.Strategy == domain.CredBootstrapSignup && !pool.KeepAccounts:
			p.stopping(l.say(
				"Stopping. The accounts made for this run are deleted first; Ctrl-C again quits at once and leaves them there.",
				"멈추고 있어요. 먼저 이번에 만든 계정을 지워요. 한 번 더 누르면 바로 끝나고, 계정은 그대로 남아요."))
		case stop.Err() != nil:
			p.stopping(l.say(
				"Stopping. The result so far comes in a moment; Ctrl-C again quits at once.",
				"멈추고 있어요. 그때까지의 결과를 곧 보여 줄게요. 한 번 더 누르면 바로 끝나요."))
		case ctx.Err() != nil:
			p.stopping(l.say(
				"The time is up. The result so far comes in a moment.",
				"시간이 다 됐어요. 그때까지의 결과를 곧 보여 줄게요."))
		}
		p.show(v)
	})
	p.close()
	return rep, err
}

// check finds flags that contradict each other or cannot mean anything.
func (o *runOptions) check(l lang) error {
	for _, f := range []struct {
		name  string
		value float64
	}{
		{"peak", o.peak}, {"users", float64(o.users)}, {"open", o.open}, {"ramp-to", o.rampTo},
	} {
		if o.given[f.name] && !(f.value > 0) { // written this way to catch NaN too
			return l.fail(fmt.Sprintf("--%s must be more than 0", f.name), fmt.Sprintf("--%s에는 0보다 큰 수를 넣어 주세요", f.name))
		}
	}
	switch {
	case o.users > 0 && (o.probe || o.peak > 0):
		return l.fail(
			"--users sends everybody at once, --probe and --peak let the crowd grow. Choose one of them",
			"--users는 모두를 한꺼번에 보내고, --probe와 --peak는 사람을 점점 늘려요. 하나만 고르세요")
	case o.users > 0 && (o.open > 0 || o.rampTo > 0):
		return l.fail(
			"--users sends everybody at once, --open and --ramp-to let new visitors keep coming. Choose one of them",
			"--users는 모두를 한꺼번에 보내고, --open과 --ramp-to는 새 방문자를 계속 보내요. 하나만 고르세요")
	case o.users > 0 && o.forSec > 0:
		return l.fail(
			fmt.Sprintf("--users sends everybody once, so it takes no --for. To let new visitors come for %d seconds: --open 5 --for %d", o.forSec, o.forSec),
			fmt.Sprintf("--users는 모두를 한 번씩만 보내서 --for를 함께 쓸 수 없어요. %d초 동안 새 방문자를 계속 보내려면 이렇게 쓰세요: --open 5 --for %d", o.forSec, o.forSec))
	case o.peak > 0 && (o.open > 0 || o.rampTo > 0):
		return l.fail(
			"--peak counts requests per second, --open and --ramp-to count new visitors per second. Choose one of them",
			"--peak는 초당 요청 수이고, --open과 --ramp-to는 초당 새 방문자 수예요. 하나만 고르세요")
	case o.baseline != "" && o.baselineFile != "":
		return l.fail(
			"--baseline (the id of an earlier run) and --baseline-file (a saved report) both name a run to compare with. Choose one of them",
			"--baseline(예전 실행의 ID)과 --baseline-file(저장한 보고서)은 둘 다 비교할 실행을 정해요. 하나만 고르세요")
	case o.knownIssues != "" && !o.gated():
		return l.fail(
			"--known-issues lets problems pass that would stop the run: add --fail-on-findings, --baseline or --baseline-file",
			"--known-issues는 실행을 실패로 끝낼 문제를 넘어가게 해요. --fail-on-findings, --baseline, --baseline-file 중 하나와 함께 쓰세요")
	}
	return nil
}

// source finds out what the journey is made from: a file, or --get and --post, and what
// was copied from a browser to fill it in.
func (o *runOptions) source(files []string, l lang) (source, error) {
	src, err := o.journey(files, l)
	if err == nil && o.curl != "" {
		src.pasted, err = readCurl(o.curl, l)
	}
	return src, err
}

func (o *runOptions) journey(files []string, l lang) (source, error) {
	switch {
	case len(files) > 1:
		if extra := files[1]; strings.Contains(extra, "://") {
			return source{}, l.fail(
				fmt.Sprintf("if the requests should go to %s, write --target %s", extra, extra),
				fmt.Sprintf("요청을 %s 서버로 보내려면 이렇게 쓰세요: --target %s", extra, extra))
		}
		return source{}, l.fail(
			fmt.Sprintf("one file at a time, please; there is also %q", files[1]),
			fmt.Sprintf("파일은 하나만 쓸 수 있어요. %q도 적혀 있어요", files[1]))
	case len(files) == 1 && strings.Contains(files[0], "://"):
		return source{}, l.fail(
			fmt.Sprintf("%s is an address, not a file. Try: tmula run access.log --target %s", files[0], files[0]),
			fmt.Sprintf("%s 자리에는 파일이 와야 해요. 주소는 이렇게 써요: tmula run access.log --target %s", files[0], files[0]))
	case len(files) == 1 && (o.get != "" || o.post != ""):
		return source{}, l.fail(
			fmt.Sprintf("%s says what visitors do, --get and --post test a single page without a file. Choose one of them", files[0]),
			fmt.Sprintf("%s 파일에는 방문자가 하는 일이 있고, --get과 --post는 파일 없이 페이지 하나만 시험해요. 하나만 고르세요", files[0]))
	case len(files) == 1:
		return readSource(files[0], importer.AccessLogOptions{Site: o.site}, l)
	case o.get != "" && o.post != "":
		return source{}, l.fail(
			"use only one of --get and --post: together they would be a journey, which takes a file",
			"--get과 --post 중 하나만 쓰세요. 둘 다 시험하려면 파일이 필요해요")
	case o.get == "" && o.post == "":
		return source{}, l.fail(
			"what should be tested? Name an access log, e.g. tmula run access.log --target http://localhost:3000. More: tmula run --help",
			"무엇을 시험할까요? 액세스 로그를 적어 주세요. 예: tmula run access.log --target http://localhost:3000. 더 보기: tmula run --help")
	case o.site != "":
		return source{}, l.fail(
			"--site chooses among the sites in a file, and with --get or --post there is none. The server to test goes after --target",
			"--site는 파일에 섞인 사이트 중 하나를 고를 때 써요. --get과 --post에는 파일이 없어요. 시험할 서버는 --target 뒤에 적어 주세요")
	}
	request := "GET " + o.get
	if o.post != "" {
		request = "POST " + o.post
	}
	return source{kind: kindRequest, sc: scenariofile.Scenario{
		Flow: []scenariofile.Step{{ID: "step", Request: request}},
	}}, nil
}

// build turns the journey and the flags into the run. What the user should know about
// that goes to the notes of src.
func (o *runOptions) build(src *source, l lang) (api.RunSpec, error) {
	sc := src.sc
	address := cmp.Or(o.target, sc.Target)
	target, err := domain.ParseTarget(address)
	if err != nil {
		return api.RunSpec{}, l.fail(
			fmt.Sprintf("%q is not the address of a server. Write it like http://localhost:3000", address),
			fmt.Sprintf("%q 부분은 서버 주소가 아니에요. 이렇게 써 주세요: http://localhost:3000", address))
	}
	sc.Target = target.String()
	if err := o.setLoad(&sc, src.kind, l); err != nil {
		return api.RunSpec{}, err
	}
	if o.seed != 0 {
		sc.Seed = o.seed
	}
	derivedLogin := src.learned() && sc.Auth != nil
	// --auth-source supplies the whole credential pool, so the scenario's own auth
	// block is dropped BEFORE it is expanded: one that an importer wrote still
	// carries REPLACE_ME_* placeholders, and the flag is there to avoid filling them.
	// The same goes for a login that was copied from the browser.
	if o.authSource != "" {
		sc.Auth = nil
	} else if derivedLogin && signsIn(src.pasted) {
		sc = withoutLogin(sc)
	}

	// A credential file (auth.source.file) is looked for next to the scenario and
	// must stay below that folder.
	dir := ""
	if src.file != "" {
		dir = filepath.Dir(src.file)
	}
	expand := scenariofile.ExpandFrom
	if o.engine != "" && sourceBackedAuth(sc.Auth) {
		// Only the reference to the credentials crosses the wire; the engine's
		// workers read them on their own machines.
		expand = scenariofile.ExpandRef
	}
	spec, err := expand(sc, dir)
	if err != nil {
		if derivedLogin && strings.Contains(err.Error(), "REPLACE_ME") {
			return api.RunSpec{}, o.needsLogin(*src, l)
		}
		return api.RunSpec{}, err
	}

	if from := loginFrom(sc); from != "" {
		src.notes = append(src.notes, l.say("Visitors sign in with what "+from+" holds.", "방문자는 "+from+"에 든 값으로 로그인해요."))
	}
	if src.pasted != nil {
		o.fillIn(&spec, src, l)
	}
	if notes := leftOut(spec, l); src.learned() && len(notes) > 0 {
		line := o.asFile(*src)
		src.notes = append(append(src.notes, notes...), l.say(
			"To send them all the same, write the journey to a file and change it there: "+line,
			"그래도 보내려면 여정을 파일로 저장해서 고치세요: "+line))
	}
	if o.authSource != "" {
		pool, err := resolveAuthSourceFlag(o.authSource, o.authFormat, l)
		if err != nil {
			return api.RunSpec{}, err
		}
		spec.CredentialPool = pool
		spec.LoginFlow = nil // the flag brings credentials, it never logs in
		spec.Experiment.Params.AuthStrategy = pool.Strategy
	}
	// --keep-accounts is the only way to run a signup flow that declares no
	// teardown, so it has to be set before the run is validated.
	if o.keepAccounts && spec.CredentialPool != nil {
		spec.CredentialPool.KeepAccounts = true
	}
	if p := spec.CredentialPool; o.engine != "" && p != nil && p.Source == nil && p.Strategy != domain.CredMint {
		return api.RunSpec{}, l.fail(
			"passwords and tokens are never sent to another machine, so this run needs to go without --engine. "+
				"If the engine has workers: write auth: { source: { env: TOKEN } } into the scenario file and set that variable on each of them",
			"비밀번호와 토큰은 다른 컴퓨터로 보내지 않아서, 이 실행은 --engine 없이 돌려야 해요. "+
				"워커가 있는 엔진이라면 시나리오 파일에 auth: { source: { env: TOKEN } }를 적고, 워커마다 그 환경 변수를 채워 두세요")
	}
	warnMintManagedIdP(spec, l)

	skip, err := stepsNamed(o.skip, spec, l)
	if err != nil {
		return api.RunSpec{}, err
	}
	spec.Skip = append(spec.Skip, skip...)
	spec.TargetEnv.SkipTLSVerify = spec.TargetEnv.SkipTLSVerify || o.insecure
	spec.Experiment.Name = src.name() // the console lists its runs by name
	return spec, nil
}

// setLoad decides how many visitors come and in which order. Whatever does not say
// so itself becomes a probe: that is the run which answers "what breaks first? Did the
// crowd break it, or does it fail for a single visitor too?".
func (o *runOptions) setLoad(sc *scenariofile.Scenario, kind string, l lang) error {
	arrivals := o.open > 0 || o.rampTo > 0
	switch kind {
	case kindScenario:
	case kindRequest:
		if !arrivals {
			sc.Probe = &domain.Probe{}
		}
	default:
		sc.Open = nil
		if sc.Probe == nil {
			sc.Probe = &domain.Probe{}
		}
	}
	// The flags go before the file, which may ask for another kind of load.
	switch {
	case o.users > 0:
		sc.Users, sc.Probe, sc.Open = o.users, nil, nil
	case arrivals || o.probe || o.peak > 0:
		sc.Users = 0
		if sc.Probe == nil && !arrivals {
			sc.Probe = &domain.Probe{}
		}
	}
	if o.peak > 0 {
		sc.Probe.PeakRPS, sc.Open = o.peak, nil
	}
	if o.keepGoing {
		if sc.Probe == nil {
			return l.fail(
				"--keep-going is about the visitor who goes first, alone. This run has none: add --probe",
				"--keep-going은 한 사람을 먼저 혼자 보내 보는 실행에만 써요. --probe를 함께 붙이세요")
		}
		sc.Probe.KeepGoing = true
	}
	switch {
	case arrivals:
		if sc.Open == nil {
			sc.Open = &scenariofile.Open{}
		}
		if o.rampTo > 0 {
			sc.Open.From, sc.Open.To = o.open, o.rampTo
		} else {
			sc.Open.Rate = o.open
		}
		if o.forSec > 0 {
			sc.Open.ForSeconds = o.forSec
		}
		if sc.Open.ForSeconds == 0 {
			return l.fail(
				"for how many seconds should visitors arrive? Add --for 60",
				"방문자를 몇 초 동안 보낼까요? 시간을 붙여 주세요: --for 60")
		}
	case o.forSec == 0:
	case sc.Open != nil:
		sc.Open.ForSeconds = o.forSec
	case sc.Probe != nil:
		sc.Probe.CrowdSeconds = o.forSec
	default:
		return l.fail(
			"--for needs to know what to send: add --probe, or --open with the number of new visitors per second",
			"--for만으로는 무엇을 보낼지 알 수 없어요. --probe를 붙이거나, --open으로 초당 새 방문자 수를 정하세요")
	}
	return nil
}

// asFile is the command that writes the journey of this run to a file, where everything
// can be changed.
func (o *runOptions) asFile(src source) string {
	line := []string{"init", src.file}
	for _, f := range [...]struct{ name, value string }{{"target", o.target}, {"site", o.site}, {"curl", o.curl}} {
		if f.value != "" && (f.name != "target" || f.value != src.sc.Target) { // the file may say it already
			line = append(line, "--"+f.name, f.value)
		}
	}
	return commandLine(append(line, "--out", "scenario.yaml"))
}

// withoutLogin takes the login that a description asks for out of its journey: a real one
// was copied from the browser.
func withoutLogin(sc scenariofile.Scenario) scenariofile.Scenario {
	sc.Auth, sc.Flow = nil, slices.Clone(sc.Flow)
	for i, step := range sc.Flow {
		headers := maps.Clone(step.Headers)
		maps.DeleteFunc(headers, func(_, value string) bool { return usesToken.MatchString(value) })
		sc.Flow[i].Headers = headers
		sc.Flow[i].Request = keyInQuery.ReplaceAllString(step.Request, "")
	}
	return sc
}

// needsLogin explains that a description or recording names a login but not its
// secrets, and how to go on.
func (o *runOptions) needsLogin(src source, l lang) error {
	line := o.asFile(src)
	return l.fail(
		fmt.Sprintf("%s says that visitors have to sign in, but not with what.\n"+
			"With a token at hand, add: --auth-source env:TOKEN (and put it into $TOKEN)\n"+
			"Signed in in your browser? Copy a request there as cURL, paste it into a file and add: --curl <file>\n"+
			"To sign in with a name and a password, write the journey to a file and fill them in there:\n"+
			"  %s", src.file, line),
		fmt.Sprintf("%s 파일에는 로그인이 필요하다고 되어 있는데, 무엇으로 로그인할지는 없어요.\n"+
			"토큰이 있으면 $TOKEN에 넣고 이렇게 붙이세요: --auth-source env:TOKEN\n"+
			"브라우저에서 로그인해 두었다면 요청 하나를 cURL로 복사해 파일에 붙여 넣고 이렇게 붙이세요: --curl <파일>\n"+
			"아이디와 비밀번호로 로그인하려면 여정을 파일로 저장해서 그 안에 채우세요.\n"+
			"  %s", src.file, line))
}

var (
	// usesToken finds the place of a visitor's token in a step.
	usesToken = regexp.MustCompile(`\{\{[^{}]*\.token\b`)
	// keyInQuery is that place in an address. An importer puts it last.
	keyInQuery = regexp.MustCompile(`[?&][^?&={}]+=\{\{[^{}]*\.token\b[^{}]*\}\}$`)
)

// stepsNamed finds the steps the user means. A step goes by the name it has in the
// results ("POST /checkout"), by its path alone if no other step shares it, or by its
// id in the scenario.
func stepsNamed(names []string, spec api.RunSpec, l lang) ([]domain.ID, error) {
	var out []domain.ID
	for _, name := range names {
		var labels []string
		var exact, byPath []domain.ID
		for _, n := range spec.Graph.Nodes {
			if n.APITemplateID == "" {
				continue
			}
			label := spec.StepLabel(n.ID)
			labels = append(labels, label)
			_, path, _ := strings.Cut(label, " ")
			switch {
			case string(n.ID) == name || strings.EqualFold(label, name):
				exact = append(exact, n.ID)
			case path == name:
				byPath = append(byPath, n.ID)
			}
		}
		if len(exact) == 0 && len(byPath) == 1 {
			exact = byPath
		}
		if len(exact) == 0 {
			return nil, l.fail(
				fmt.Sprintf("there is no step %q. The steps are: %s", name, strings.Join(labels, ", ")),
				fmt.Sprintf("%q라는 단계는 없어요. 단계는 이래요: %s", name, strings.Join(labels, ", ")))
		}
		out = append(out, exact...)
	}
	return out, nil
}

// runGrace is how long a run may take beyond what it plans: for signing visitors in,
// and for a machine or an engine that is busy with something else.
const runGrace = 2 * time.Minute

// recoverLimit is the longest the engine waits for the target to recover after the
// crowd of a probe.
const recoverLimit = 20

// plannedTime is the longest a run takes when nothing goes wrong.
func plannedTime(ready api.RunSpec) time.Duration {
	seconds := 0
	if ready.Workload != nil {
		seconds = ready.Workload.DurationSeconds
	}
	if p := ready.Probe; p != nil {
		seconds += p.AloneSeconds + recoverLimit + p.ReplaySeconds + 3*p.PatienceSeconds
	}
	return time.Duration(seconds) * time.Second
}

// print shows the result to a person.
func (o *runOptions) print(l lang, rep cliReport, next []followUp) {
	if rep.Verdict == nil {
		if rep.Run.Status != "failed" {
			printReport(os.Stdout, l, rep)
			return
		}
		// A run that failed has no numbers worth showing, and the command ends with the
		// reason. What it left behind on the server has to be told all the same.
		printNotes(screenOf(os.Stdout), l, rep)
		return
	}
	if rep.Verdict.Outcome != verdict.OutcomeUnreachable {
		next = append(next, inBrowser(l, o.engine, rep.Run.ID))
	}
	printResult(screenOf(os.Stdout), l, rep, next)
}

// gated reports whether a flag makes the exit code depend on what the run finds.
func (o *runOptions) gated() bool {
	return o.failOnFindings || o.baseline != "" || o.baselineFile != ""
}

// summarize appends the result to a Markdown file, if there is one to write to. A
// problem with that file must not hide how the run went, so it is only mentioned.
func (o *runOptions) summarize(l lang, md string) {
	path := summaryPath(o.summary)
	if path == "" {
		return
	}
	if err := writeSummary(path, md); err != nil {
		fmt.Fprintln(os.Stderr, l.say("warning: ", "주의: ")+err.Error())
		return
	}
	// GITHUB_STEP_SUMMARY can be set on a developer's machine too, where the file
	// would otherwise grow unnoticed.
	fmt.Fprintln(os.Stderr, l.say("The result was added to "+path, path+" 파일에 결과를 덧붙였어요"))
}

// judge decides how the command ends. The first that applies wins:
//
//	1  the run was cut short, or nothing was tested: no gate may call that a success
//	2  --fail-on-findings: there is a problem
//	3  --baseline and --baseline-file: a problem is new or clearly worse
func (o *runOptions) judge(l lang, rep cliReport, result *checked, probe bool) error {
	said := func(text string) error {
		if o.json || rep.Verdict == nil {
			return errors.New(text)
		}
		return errSaid
	}
	switch s := rep.Run.Status; {
	case rep.Run.KillReason == stoppedByUser:
		return said(l.say("the run was stopped before its end", "실행을 끝까지 하지 않고 멈췄어요"))
	case s == "failed" || s == "killed":
		text := l.say("the run failed", "실행이 실패했어요")
		if s == "killed" {
			text = l.say("the run was stopped before its end", "실행이 끝나기 전에 멈췄어요")
		}
		if rep.Run.KillReason != "" {
			text += ": " + rep.reason(l)
		}
		return errors.New(text)
	case !conclusive(rep, probe):
		return said(rep.Verdict.Text[string(l)].Headline)
	}
	return result.err(l)
}

// signInsAtOnce is how many visitors the engine signs in at the same time
// (api.loginMaxPrewarmConcurrency and bootstrapMaxConcurrency).
const signInsAtOnce = 16

// tookTooLong explains why a run was cut off. Visitors are signed in before any load
// is sent, a few at a time to spare the login server, so with many of them that alone
// can take all the time there is.
func tookTooLong(l lang, limit time.Duration, spec api.RunSpec) error {
	en := fmt.Sprintf("the run was not over after %s. ", limit)
	ko := fmt.Sprintf("%s 안에 실행이 끝나지 않았어요. ", limit)
	// Visitors who keep coming sign in on arrival, which is a part of the run.
	if p := spec.CredentialPool; p != nil && (p.Strategy == domain.CredLogin || p.Strategy == domain.CredBootstrapSignup) &&
		spec.Probe == nil && !spec.IsOpen() {
		en += fmt.Sprintf("It has to sign in %s visitors first, %d at a time. ", comma(spec.PoolSize()), signInsAtOnce)
		ko += fmt.Sprintf("먼저 %s명을 %d명씩 로그인시켜야 해요. ", comma(spec.PoolSize()), signInsAtOnce)
	}
	return l.fail(en+"Give it more time with --timeout", ko+"--timeout으로 시간을 더 주세요")
}

// warnMintManagedIdP prints a stderr warning when a mint run coexists with a
// mint-managed-idp advisory: the importer flagged that the token issuer's signing key is
// not the operator's, so a forged token will be rejected. It warns rather than blocks —
// an operator who genuinely holds the key (a self-hosted issuer the importer could not
// tell apart) may proceed — but the footgun is surfaced before any traffic is sent.
func warnMintManagedIdP(spec api.RunSpec, l lang) {
	if spec.CredentialPool == nil || spec.CredentialPool.Strategy != domain.CredMint {
		return
	}
	for _, adv := range spec.AuthAdvisories {
		if adv.Code == domain.AdvisoryMintManagedIDP {
			fmt.Fprintln(os.Stderr, l.say("warning: ", "주의: ")+adv.Message()[string(l)])
		}
	}
}

// sourceBackedAuth reports whether the scenario's auth is a pool backed by an
// external SOURCE (a file or env reference) rather than inline secrets. Only this
// form may fan out to a remote engine: it carries a reference, never a secret. An
// inline-users pool or a login flow is not source-backed (their secrets are
// in-process), so it stays rejected against --engine.
func sourceBackedAuth(a *scenariofile.Auth) bool {
	if a == nil || a.Source == nil {
		return false
	}
	// The pool strategy (empty defaults to "pool") is the only one that takes a
	// source; login/bootstrap with a source is a malformed document that expand
	// rejects, so it never reaches the engine as a source pool.
	return a.Strategy == "" || a.Strategy == string(domain.CredPool)
}

// resolveAuthSourceFlag turns a --auth-source value ("file:./pool.csv" or
// "env:VAR") plus an optional --auth-format into a fully resolved pre-supplied
// credential pool. It resolves the source the SAME way scenariofile.Expand
// resolves a scenario auth.source — in-process, into inline domain.Credential
// entries — so the secret stays on this host and never crosses the wire.
//
// The format is inferred when --auth-format is empty: a .csv or .jsonl file
// extension picks csv/jsonl, otherwise tokens (one secret per line) — env has no
// extension to infer from, so it too defaults to tokens.
//
// A complaint about the value never repeats it: whoever forgets the "env:", or writes
// env:$TOKEN, has put the token itself there.
func resolveAuthSourceFlag(flagVal, format string, l lang) (*domain.CredentialPool, error) {
	scheme, ref, _ := strings.Cut(flagVal, ":")
	file := ""
	if scheme == "file" {
		file = ref
	}
	f := auth.FormatOf(auth.Format(format), file, auth.Tokens)

	var src auth.CredentialSource
	switch {
	case scheme == "file" && ref != "":
		if _, err := os.Stat(ref); errors.Is(err, os.ErrNotExist) {
			return nil, l.fail(fmt.Sprintf("there is no file %q", ref), fmt.Sprintf("%q 파일이 없어요", ref))
		}
		// The file is rooted at its own directory, so an operator may point anywhere
		// on the host (a CLI flag is trusted operator input, unlike a
		// scenario-embedded path). auth.FileSource's symlink/size guards apply.
		path, err := filepath.Abs(ref)
		if err != nil {
			return nil, err
		}
		src = auth.FileSource{Root: filepath.Dir(path), Path: filepath.Base(path), Format: f}
	case scheme == "env" && ref != "" && os.Getenv(ref) == "":
		return nil, l.fail(
			"--auth-source names a variable that is empty. Fill it with export TOKEN=... and write env:TOKEN, without a $",
			"--auth-source에 적은 환경 변수가 비어 있어요. export TOKEN=...로 채우고, $ 없이 env:TOKEN이라고 쓰세요")
	case scheme == "env" && ref != "":
		src = auth.EnvSource{Var: ref, Format: f}
	default:
		return nil, l.fail(
			"--auth-source takes env:TOKEN, the name of a variable, or file:tokens.txt, a file with one token per line",
			"--auth-source에는 env:TOKEN(환경 변수의 이름)이나 file:tokens.txt(한 줄에 토큰 하나인 파일)를 쓰세요")
	}

	entries, err := src.Load(context.Background())
	if err != nil {
		return nil, err
	}
	return &domain.CredentialPool{ID: "cli-pool", Strategy: domain.CredPool, Entries: entries}, nil
}

// cliReport is the slice of the report the CLI prints. It mirrors the control
// plane's JSON without importing every type, so the CLI stays decoupled.
type cliReport struct {
	Run struct {
		ID         string `json:"id"`
		Status     string `json:"status"`
		KillReason string `json:"killReason"`
		// KillText is the reason in the languages of the user, if it was made for one.
		KillText domain.Text `json:"killText,omitempty"`
		Mode     string      `json:"mode"`
	} `json:"run"`
	Stats struct {
		Total        int            `json:"total"`
		Errors       int            `json:"errors"`
		ErrorRate    float64        `json:"errorRate"`
		P50          float64        `json:"p50"`
		P95          float64        `json:"p95"`
		P99          float64        `json:"p99"`
		Max          float64        `json:"max"`
		StatusCounts map[string]int `json:"statusCounts"`
	} `json:"stats"`
	// Going is set while the run still works out its answer or deletes its test accounts.
	Going    bool             `json:"going,omitempty"`
	Findings []domain.Finding `json:"findings"`
	Workers  int              `json:"workers"`
	// Notes are remarks that never stop a pipeline, like the one that a token may have
	// expired.
	Notes []domain.Text `json:"notes"`
	// ServerMetrics / MetricsError mirror the report's optional Prometheus
	// correlation (RunSpec metrics opt-in); the markdown summary tabulates them.
	ServerMetrics []cliMetricSeries `json:"serverMetrics"`
	MetricsError  string            `json:"metricsError"`
	// Verdict is the answer. An older engine behind --engine sends none.
	Verdict *verdict.Analysis `json:"verdict,omitempty"`
}

// reason says why a run ended before its time.
func (r cliReport) reason(l lang) string {
	return cmp.Or(r.Run.KillText[string(l)], r.Run.KillReason)
}

// cliMetricSeries is one fetched server-side series as the CLI consumes it.
type cliMetricSeries struct {
	Name   string `json:"name"`
	Points []struct {
		TS int64   `json:"ts"`
		V  float64 `json:"v"`
	} `json:"points"`
}

// formatStatusCounts renders status tallies in ascending code order: "200:313 500:8".
func formatStatusCounts(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s:%d", k, m[k]))
	}
	return strings.Join(parts, " ")
}
