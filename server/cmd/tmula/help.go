package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

// command is one word after `tmula`.
type command struct {
	name string
	what func(lang) string // what it is for, in one line
	run  func(args []string) error
	// quiet commands talk to a person and keep the engine's own log to themselves.
	quiet bool

	// usage, about, examples, flags and groups make up its help. A command with short
	// shows only those flags at first: the few that most people need.
	usage    string
	about    func(lang) string
	examples func(lang) []example
	flags    func(lang) *flag.FlagSet
	groups   []flagGroup
	short    []string
}

type example struct{ what, line string }

// flagGroup is a part of a command's flags under a title, the most used first.
type flagGroup struct {
	title func(lang) string
	names []string
	note  func(lang) string
}

func both(en, ko string) func(lang) string { return func(l lang) string { return l.say(en, ko) } }

// commands lists them in the order help shows them.
func commands() []command {
	return []command{
		{
			name: "run", run: runScenario, quiet: true,
			what:  both("send the visits in your log to a server and see what breaks", "로그 속 방문을 서버로 보내서 무엇이 무너지는지 봐요"),
			usage: "tmula run <file> --target <URL> [flags]",
			about: both(
				"The file is an access log (nginx, Apache and others, also .gz), an OpenAPI document, a HAR recording from the browser, or a scenario. "+
					"First one visitor at a time walks through the site, then a growing crowd, then the visits that failed once more, alone. The comparison shows whether the crowd broke it or it fails for a single visitor too.",
				"파일은 액세스 로그(nginx, Apache 등, .gz도 돼요), OpenAPI 문서, 브라우저에서 저장한 HAR, 시나리오 중 하나예요. "+
					"먼저 한 명씩 보내 보고, 사람을 점점 늘리고, 실패한 방문은 다시 혼자 보내 봐요. 이 셋을 비교하면 몰려서 무너졌는지, 한 사람만 와도 실패하는지 알 수 있어요."),
			examples: func(l lang) []example {
				return []example{
					{l.say("Climb to ten times your busiest minute and see what breaks first", "가장 붐빈 1분의 10배까지 늘리며 무엇이 먼저 무너지는지 봐요"), "tmula run access.log --target http://localhost:3000"},
					{l.say("Only look at what visitors do in the log; nothing is sent", "로그 속 방문자들이 무엇을 하는지 보기만 해요. 아무것도 보내지 않아요"), "tmula access.log"},
					{l.say("Push harder, without the step that charges credit cards", "카드 결제 단계는 빼고 더 세게 밀어요"), `tmula run access.log --target http://localhost:3000 --peak 200 --skip "POST /checkout"`},
					{l.say("No log yet? An API description or a browser recording works too", "로그가 아직 없으면 API 문서나 브라우저 기록도 돼요"), "tmula run openapi.yaml --target http://localhost:3000"},
					{l.say("Test a single page", "페이지 하나만 시험해요"), "tmula run --get /health --target http://localhost:3000"},
				}
			},
			flags: func(l lang) *flag.FlagSet { fs, _ := runFlags(l); return fs },
			short: []string{"target", "curl", "peak", "for", "skip", "yes"},
			groups: []flagGroup{
				{title: both("Where to", "어디로"), names: []string{"target", "yes", "insecure", "get", "post"}},
				{title: both("What it sends", "무엇을"), names: []string{"curl", "skip", "site"}},
				{title: both("How hard", "얼마나 세게"), names: []string{"peak", "for", "keep-going", "probe"}},
				{title: both("Output", "출력"), names: []string{"lang", "json", "summary", "timeout"}},
				{title: both("Signing in", "로그인"), names: []string{"auth-source", "auth-format", "keep-accounts", "allow-exec"}},
				{
					title: both("In CI", "CI에서"),
					names: []string{"fail-on-findings", "baseline", "baseline-file", "known-issues"},
					note: both(
						"Exit codes: 1 an error or no answer, 2 there is a problem (--fail-on-findings), 3 there is a new or worse one (--baseline, --baseline-file), otherwise 0, even if something breaks.",
						"종료 코드: 1 오류가 났거나 답을 얻지 못함, 2 문제가 있음(--fail-on-findings), 3 새롭거나 더 나빠진 문제가 있음(--baseline, --baseline-file), 그 밖에는 무너진 단계가 있어도 0."),
				},
				{title: both("To set the load yourself", "부하를 직접 정할 때"), names: []string{"users", "open", "ramp-to", "seed", "engine"}},
			},
		},
		{
			name: "demo", run: runDemo, quiet: true,
			what:  both("see it find the faults of a small sample shop, in a minute", "작은 쇼핑몰의 고장을 찾는 모습을 1분쯤 보여 줘요"),
			usage: "tmula demo [flags]",
			flags: func(l lang) *flag.FlagSet { fs, _ := demoFlags(l); return fs },
			groups: []flagGroup{
				{title: both("Flags", "플래그"), names: []string{"for", "addr", "no-browser", "lang"}},
			},
		},
		{
			name: "init", run: initScenario, quiet: true,
			what:  both("turn a log or an API description into a file you can edit", "로그나 API 문서를 고쳐 쓸 수 있는 파일로 바꿔요"),
			usage: "tmula init <file> --target <URL> [flags]",
			about: both(
				"The file is an access log, an OpenAPI document or a HAR recording from the browser. What comes out is a scenario: every step with what it sends, how often visitors take which way, and how hard to push. Change what you like and run it.",
				"파일은 액세스 로그, OpenAPI 문서, 브라우저에서 저장한 HAR 중 하나예요. 이걸로 시나리오를 만들어요. 단계마다 무엇을 보내는지, 방문자가 어느 길로 얼마나 가는지, 얼마나 세게 밀지가 들어 있어요. 원하는 대로 고쳐서 실행하세요."),
			examples: func(l lang) []example {
				return []example{
					{l.say("Write what a log says about your visitors to a file, then run it", "로그에서 알아낸 방문자들의 여정을 파일로 저장하고 실행해요"), "tmula init access.log --target http://localhost:3000 --out scenario.yaml"},
					{"", "tmula run scenario.yaml"},
				}
			},
			flags: func(l lang) *flag.FlagSet { fs, _ := initFlags(l); return fs },
			groups: []flagGroup{
				{title: both("Flags", "플래그"), names: []string{"target", "out", "force", "curl", "site", "format", "from", "lang"}},
			},
		},
		{
			name: "serve", run: func(args []string) error { return serve(args, false) },
			what:  both("start the web console without a browser (servers, Docker)", "브라우저 없이 웹 콘솔만 켜요(서버, Docker)"),
			usage: "tmula serve [flags]",
			examples: func(l lang) []example {
				return []example{
					{l.say("On this machine only", "이 컴퓨터에서만"), "tmula serve"},
					{l.say("For everyone on the network", "네트워크에 있는 모두에게"), "tmula serve --addr :8080"},
				}
			},
			flags: func(l lang) *flag.FlagSet { fs, _ := serveFlags(l); return fs },
			groups: []flagGroup{
				{title: both("Flags", "플래그"), names: []string{"addr", "allow-host", "store", "allow-exec", "no-browser", "lang", "version"}},
				{title: both("To share the load between machines", "여러 컴퓨터가 부하를 나눌 때"), names: []string{"role", "workers", "db-dsn"}},
			},
		},
		{
			name: "bench", run: runBench, quiet: true,
			what:  both("measure how many requests this machine can send", "이 컴퓨터가 요청을 얼마나 보낼 수 있는지 재요"),
			usage: "tmula bench <scenario file> [flags]",
			examples: func(l lang) []example {
				return []example{
					{l.say("With 50 visitors at once", "방문자 50명으로"), "tmula bench --target http://localhost:3000 --get /health"},
				}
			},
			flags: func(l lang) *flag.FlagSet { fs, _ := benchFlags(l); return fs },
			groups: []flagGroup{
				{title: both("Flags", "플래그"), names: []string{"target", "yes", "get", "post", "users", "for", "max-steps", "timeout", "seed", "json", "lang"}},
			},
		},
		{
			name: "version", quiet: true,
			what: both("print the version", "버전을 출력해요"),
			run:  func([]string) error { fmt.Println(version); return nil },
		},
		{
			name: "help", quiet: true,
			what: both("explain a command, e.g. tmula help run", "명령 하나를 자세히 알려 줘요. 예: tmula help run"),
			run:  help,
		},
	}
}

func commandNamed(name string) *command {
	for _, c := range commands() {
		if c.name == name {
			return &c
		}
	}
	return nil
}

// help implements `tmula help`, with and without the name of a command.
func help(args []string) error {
	l := langOf(args)
	fs := newFlags("tmula help", l)
	all := fs.Bool("all", false, "")
	words, err := parseFlags(fs, args, l)
	if err != nil {
		words = nil // "tmula help --help"
	}
	s := screenOf(os.Stdout)
	if len(words) == 0 {
		overview(s, l)
		return nil
	}
	c := commandNamed(words[0])
	switch {
	case c == nil:
		return unknownCommand(words[0], l)
	case c.flags == nil:
		fmt.Fprintf(s.w, "tmula %s: %s\n", c.name, c.what(l))
	default:
		explain(s, l, *c, *all)
	}
	return nil
}

func overview(s screen, l lang) {
	for _, line := range wrap(l.say(
		"tmula finds out what breaks first when your site gets busy: did the crowd break it, or does it fail for a single visitor too?",
		"tmula는 사이트가 붐빌 때 무엇이 가장 먼저 무너지는지 찾아요. 몰려서 무너졌는지, 한 사람만 와도 실패하는지도 알려 줘요."), s.width) {
		fmt.Fprintln(s.w, line)
	}
	fmt.Fprintf(s.w, "\n%s\n", s.paint(bold, l.say("Start here", "여기서 시작하세요")))
	for _, e := range []example{
		{l.say("See it work on a sample shop, about a minute", "예제 쇼핑몰로 1분쯤 구경하기"), "tmula demo"},
		{l.say("See what visitors do in your own log; nothing is sent", "내 로그 속 방문자들이 무엇을 하는지 보기. 아무것도 보내지 않아요"), "tmula access.log"},
		{l.say("Test your server with these visitors", "그 방문자들로 내 서버 시험하기"), "tmula access.log --target http://localhost:3000"},
		{l.say("Do the same in the browser", "같은 일을 브라우저에서 하기"), "tmula"},
	} {
		fmt.Fprintf(s.w, "  %s\n      %s\n", e.what, e.line)
	}
	fmt.Fprintf(s.w, "\n%s\n", s.paint(bold, l.say("Commands", "명령")))
	for _, c := range commands() {
		item(s, c.name, 11, c.what(l))
	}
	fmt.Fprintf(s.w, "\n%s\n", l.say("More about one of them: tmula help run", "하나를 자세히 보려면: tmula help run"))
}

func explain(s screen, l lang, c command, all bool) {
	fmt.Fprintf(s.w, "%s %s\n", l.say("Usage:", "사용법:"), c.usage)
	if c.about != nil {
		fmt.Fprintln(s.w)
		for _, line := range wrap(c.about(l), s.width) {
			fmt.Fprintln(s.w, line)
		}
	}
	if c.examples != nil {
		fmt.Fprintln(s.w)
		for _, e := range c.examples(l) {
			if e.what != "" { // else it goes with the one before
				fmt.Fprintln(s.w, "  "+e.what)
			}
			fmt.Fprintln(s.w, "      "+e.line)
		}
	}
	fs := c.flags(l)
	groups := c.groups
	if len(c.short) > 0 && !all {
		groups = []flagGroup{{
			title: both("The flags you may need", "자주 쓰는 플래그"), names: c.short,
			note: both("All others: tmula "+c.name+" --help-all", "나머지 플래그: tmula "+c.name+" --help-all"),
		}}
	}
	for _, g := range groups {
		fmt.Fprintf(s.w, "\n%s\n", s.paint(bold, g.title(l)))
		for _, name := range g.names {
			value, usage := flag.UnquoteUsage(fs.Lookup(name))
			item(s, strings.TrimSpace("--"+name+" "+strings.ToUpper(value)), 24, usage)
		}
		if g.note != nil {
			if len(c.short) > 0 && !all {
				fmt.Fprintln(s.w)
			}
			for _, line := range wrap(g.note(l), s.width-2) {
				fmt.Fprintln(s.w, "  "+line)
			}
		}
	}
}

// item prints a name and what it means in two columns.
func item(s screen, name string, width int, text string) {
	line := "  " + padRight(name, width)
	if cells(name) > width {
		fmt.Fprintln(s.w, line)
		line = strings.Repeat(" ", 2+width)
	}
	for _, part := range wrap(text, max(s.width-width-4, 30)) {
		fmt.Fprintln(s.w, line+"  "+part)
		line = strings.Repeat(" ", 2+width)
	}
}
