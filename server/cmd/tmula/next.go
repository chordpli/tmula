package main

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/fill"
	"github.com/chordpli/tmula/server/internal/runspec"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// followUp is a command worth typing after a result, and what it is for.
type followUp struct{ what, command string }

// nextCommands turns the advice of a result into commands that can be pasted. args is
// the command that led to it, without the program's name.
func nextCommands(l lang, args []string, src source, ready api.RunSpec, rep cliReport) []followUp {
	v := rep.Verdict
	if v == nil {
		return nil
	}
	var out []followUp
	add := func(en, ko string, args []string) {
		out = append(out, followUp{l.say(en, ko), commandLine(args)})
	}
	if rep.Run.Status == "killed" || v.Outcome == verdict.OutcomeStopped || v.Outcome == verdict.OutcomeUnsure {
		add("Run it again", "다시 실행하기", args) // this one can't tell what to change
		return out
	}
	switch v.Outcome {
	case verdict.OutcomeHeld:
		if ready.Probe != nil && !v.Capped {
			// The climb has ten levels, so the next one begins about where this one ended.
			further := 4 * ready.Probe.PeakRPS
			add("Push up to "+rate(further)+" requests/s", "초당 "+rate(further)+"건까지 올려 보기",
				withFlag(args, "peak", strconv.FormatFloat(further, 'f', -1, 64)))
		}
	case verdict.OutcomeThin:
		if w := ready.Workload; w != nil {
			seconds := w.DurationSeconds
			if p := ready.Probe; p != nil && w.Arrival.RampSeconds == p.CrowdSeconds {
				seconds = p.CrowdSeconds // --for is the climb, the time at the top follows from it
			}
			add("Run twice as long", "두 배 오래 돌려 보기", withFlag(args, "for", strconv.Itoa(2*seconds)))
		}
	case verdict.OutcomeBlocked, verdict.OutcomeBug:
		if v.Fix == verdict.FixAddress || v.Fix == "" {
			break // nothing here makes it the right server, or mends a bug
		}
		step, login, logins := v.StepByID(v.Step), v.Fix == verdict.FixLogin, v.Fix == verdict.FixLogins
		empty := !logins && slices.Contains(fill.Missing(ready.Graph, ready.Templates), v.Step)
		if src.learned() && src.pasted == nil && (login || empty) {
			add("Fill it in: paste requests copied from your browser (right-click, Copy as cURL) into a file",
				"내용 채우기: 브라우저에서 복사한 요청(오른쪽 클릭, cURL로 복사)을 파일에 붙여 넣고",
				withFlag(args, "curl", "requests.txt"))
		}
		if login {
			add("With a token, once it is in $TOKEN", "$TOKEN에 토큰을 넣었다면",
				withFlag(args, "auth-source", "env:TOKEN"))
		} else if (v.Fix == verdict.FixRequest || logins) && src.learned() && src.file != "" && !(empty && src.pasted == nil) {
			// Anything else a step sends can only be changed in a file.
			en, ko := "Write the journey to a file, correct this step there and run the file", "여정을 파일로 저장해서 이 단계를 고친 뒤, 그 파일로 실행하기"
			if logins {
				en, ko = "Write the journey to a file, list the logins there under auth and run the file", "여정을 파일로 저장해서 auth에 계정들을 적은 뒤, 그 파일로 실행하기"
			}
			add(en, ko,
				slices.Concat([]string{"init", src.file, "--target", ready.TargetEnv.BaseURL}, flagOf(args, "curl"), flagOf(args, "site"), []string{"--out", "scenario.yaml"}))
		}
		if !runspec.IsSignIn(step.ID) && stepCount(ready) > 1 { // nobody gets anywhere without signing in, or without a step
			add("Leave this step out", "이 단계 빼고 실행하기", append(slices.Clone(args), "--skip", step.Label))
		}
	case verdict.OutcomeUnreachable:
		env := ready.TargetEnv
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		check := api.CheckTarget(ctx, env.BaseURL, "", env.SkipTLSVerify)
		if check.Problem == verdict.ProblemTLS && !env.SkipTLSVerify {
			add("Accept the certificate, if it is one of yours", "직접 만든 인증서라면, 확인하지 않고 실행하기",
				append(slices.Clone(args), "--insecure"))
		}
		if check.Suggest != "" {
			add("From inside a container, this machine goes by another name", "컨테이너 안에서는 이 컴퓨터를 다른 이름으로 불러요",
				withFlag(args, "target", check.Suggest))
		}
	}
	if ready.Probe == nil && v.Outcome != verdict.OutcomeUnreachable {
		en, ko := "Did the crowd break it, or does it fail for a single visitor too? Let one go first",
			"몰려서 무너졌는지, 혼자여도 실패하는지 가리기: 한 명부터 보내기"
		if v.Peak.AtOnce == 1 {
			en, ko = "See what a crowd does to it: one visitor first, then more and more", "사람이 몰리면 어떤지 보기: 한 명부터 점점 늘리기"
		} else if v.Outcome == verdict.OutcomeHeld {
			en, ko = "See whether the crowd made it slower: one visitor first, then more and more", "사람이 몰려서 느려졌는지 보기: 한 명부터 점점 늘리기"
		}
		add(en, ko, append(withoutFlags(args, "users", "open", "ramp-to", "for"), "--probe"))
	}
	switch v.Outcome {
	case verdict.OutcomeBroke, verdict.OutcomeBug, verdict.OutcomeHeld:
		add("After a change: the same run again, compared with this one", "고친 뒤에 똑같이 다시 실행해서 이번 결과와 비교하기",
			withFlag(withoutFlags(args, "baseline-file"), "baseline", rep.Run.ID))
	default:
		add("Run it again", "다시 실행하기", args)
	}
	return out
}

// inBrowser tells how to see a finished run in the console. Results are kept on this
// machine, so a console started later finds them; a remote engine is its own console.
func inBrowser(l lang, engine, runID string) followUp {
	what := l.say("See the curve and every failure in the browser", "곡선과 실패한 요청을 브라우저에서 보기")
	if engine != "" {
		return followUp{what, strings.TrimRight(engine, "/") + "/?run=" + runID}
	}
	return followUp{what, commandLine(nil)}
}

// commandLine writes a command of ours so that it can be pasted into a shell. The
// program is called the way the user called it: it may not be on the PATH.
func commandLine(args []string) string {
	words := []string{shellWord(os.Args[0])}
	for _, a := range args {
		words = append(words, shellWord(a))
	}
	return strings.Join(words, " ")
}

func shellWord(s string) string {
	const plain = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:=,@%+"
	switch {
	case s != "" && strings.Trim(s, plain) == "":
		return s
	case !strings.ContainsAny(s, "\"$`\\!"):
		return `"` + s + `"`
	default:
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
}

// withFlag gives a flag a new value.
func withFlag(args []string, name, value string) []string {
	return append(withoutFlags(args, name), "--"+name, value)
}

// flagOf returns a flag of a command together with its value, and nothing if it isn't there.
func flagOf(args []string, name string) []string {
	for i, a := range args {
		given, value, joined := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch {
		case !strings.HasPrefix(a, "-") || given != name:
		case joined:
			return []string{"--" + name, value}
		case i+1 < len(args):
			return []string{"--" + name, args[i+1]}
		}
	}
	return nil
}

// withoutFlags removes flags together with their values.
func withoutFlags(args []string, names ...string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		name, _, joined := strings.Cut(strings.TrimLeft(args[i], "-"), "=")
		if !strings.HasPrefix(args[i], "-") || !slices.Contains(names, name) {
			out = append(out, args[i])
		} else if !joined {
			i++
		}
	}
	return out
}
