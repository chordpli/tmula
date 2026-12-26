package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/safety"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// confirmTarget asks before a run goes to a server outside this machine and its
// private networks: real people may be using it. Where nobody can answer, --yes has
// to say it in advance. An agent can write that as easily as a person, so there the user
// has to have opened the server. load says how much is going to be sent.
func confirmTarget(ctx context.Context, ready api.RunSpec, load string, yes bool, l lang) error {
	u, err := url.Parse(ready.TargetEnv.BaseURL)
	if err != nil {
		return err
	}
	agent := os.Getenv("CLAUDECODE") != "" // Claude Code sets it for the commands it runs
	if yes && !agent || safety.Private(ctx, u.Hostname()) || yes && openedByUser(u.Hostname()) {
		return nil
	}
	sent := whatIsSent(ready, load, l)
	if yes {
		return l.fail(
			fmt.Sprintf("%s is not on this machine, and the run sends %s. An agent may not decide that with --yes. If this is a server for tests, the user can open it with a file .tmula-allow in this folder that has a line %s", u.Hostname(), sent, u.Hostname()),
			fmt.Sprintf("%s 서버는 이 컴퓨터에 있지 않아요. 이 실행은 %s 보내요. 에이전트가 붙인 --yes로는 보내지 않아요. 시험해도 되는 서버라면 사용자가 이 폴더의 .tmula-allow 파일에 %s 한 줄을 적어 주세요", u.Hostname(), sent, u.Hostname()))
	}
	if _, tty := terminalSize(os.Stdin); !tty {
		return l.fail(
			fmt.Sprintf("%s is not on this machine, and the run sends %s. If you may do that to it, add --yes", u.Hostname(), sent),
			fmt.Sprintf("%s 서버는 이 컴퓨터에 있지 않아요. 이 실행은 %s 보내요. 그래도 되는 서버라면 --yes를 붙이세요", u.Hostname(), sent))
	}
	question := l.say(
		fmt.Sprintf("%s is not on this machine. The run sends %s. Continue? [y/N]", u.Hostname(), sent),
		fmt.Sprintf("%s 서버는 이 컴퓨터에 있지 않아요. 이 실행은 %s 보내요. 계속할까요? [y/N]", u.Hostname(), sent))
	room := screenOf(os.Stderr).width - len(" yes ")
	yes, err = ask(os.Stdin, os.Stderr, strings.Join(wrap(question, room), "\n")+" ")
	if err != nil {
		return err
	}
	if !yes {
		return l.fail("the run was not started", "실행하지 않았어요")
	}
	return nil
}

// openedByUser reports whether the user has said that a server may be tested: with a line
// in .tmula-allow, or with TMULA_ALLOW_TARGET. .claude/hooks/tmula-guard reads the same.
func openedByUser(host string) bool {
	hosts := strings.Split(os.Getenv("TMULA_ALLOW_TARGET"), ",")
	file, _ := os.ReadFile(".tmula-allow")
	for line := range strings.Lines(string(file)) {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			hosts = append(hosts, line)
		}
	}
	return slices.ContainsFunc(strings.Fields(strings.Join(hosts, " ")), func(h string) bool {
		return strings.EqualFold(h, host) || h == "all" || h == "*"
	})
}

// loginFrom says where a scenario takes its login from on this machine, "" if it brings
// its own. A file from somebody else could name any variable.
func loginFrom(sc scenariofile.Scenario) string {
	if sc.Auth == nil || sc.Auth.Source == nil {
		return ""
	}
	if sc.Auth.Source.Env != "" {
		return "$" + sc.Auth.Source.Env
	}
	return sc.Auth.Source.File
}

// ask puts a yes-or-no question. No answer is a no.
func ask(in io.Reader, out io.Writer, question string) (bool, error) {
	fmt.Fprint(out, question)
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	// ㅛ is what the y key types while the keyboard is set to Korean.
	return slices.Contains([]string{"y", "yes", "네", "예", "ㅛ"}, strings.ToLower(strings.TrimSpace(answer))), nil
}

// peakRate is how many requests per second a run with arriving visitors reaches.
func peakRate(ready api.RunSpec) float64 {
	a := ready.Workload.Arrival
	return max(a.StartRate, a.PeakRate) * ready.RequestsPerVisit()
}

// howMany says how much a run sends at most.
func howMany(ready api.RunSpec, l lang) string {
	if ready.Workload == nil {
		n := ready.PoolSize()
		return l.say(plural(n, "visitor")+" at once", "방문자 "+comma(n)+"명을 한꺼번에")
	}
	rps := rate(peakRate(ready))
	return l.say("up to "+rps+" requests/s", "초당 "+rps+"건까지")
}

// whatIsSent sums up what a server is about to get: the requests that may change
// something there, and how many at most.
func whatIsSent(ready api.RunSpec, load string, l lang) string {
	var writes []string
	add := func(label string) {
		method, _, _ := strings.Cut(label, " ")
		if !slices.Contains([]string{http.MethodGet, http.MethodHead, http.MethodOptions}, strings.ToUpper(method)) && !slices.Contains(writes, label) {
			writes = append(writes, label)
		}
	}
	before, after := ready.AroundTheJourney()
	for _, n := range slices.Concat(before, after) {
		add(n.Label)
	}
	for _, n := range ready.Graph.Nodes {
		if t, ok := ready.Templates[n.APITemplateID]; ok {
			add(t.Name())
		}
	}
	if len(writes) == 0 {
		return l.say(load+", all of them only reading", "읽기 요청만 "+load)
	}
	if pool := ready.CredentialPool; pool != nil && pool.Strategy == domain.CredBootstrapSignup {
		load = l.say(load+", with a new account for every visitor", "방문자마다 새 계정을 만들면서 "+load)
	}
	count, list := len(writes), some(writes, l)
	kinds := "1 kind of write request"
	if count > 1 {
		kinds = fmt.Sprintf("%d kinds of write requests", count)
	}
	return l.say(
		fmt.Sprintf("%s (%s) and %s", kinds, list, load),
		fmt.Sprintf("쓰기 요청 %d종류(%s)를 포함해 %s", count, list, load))
}
