package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/fill"
	"github.com/chordpli/tmula/server/internal/importer"
	"github.com/chordpli/tmula/server/internal/runspec"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// initOptions are the flags of `tmula init`.
type initOptions struct {
	target, out string
	force       bool
	curl, site  string
	from        string
	format      string
}

// initFlags declares the flags of `tmula init`; commands says in which order help shows
// them.
func initFlags(l lang) (*flag.FlagSet, *initOptions) {
	fs, o := newFlags("tmula init", l), &initOptions{format: "auto"}
	fs.StringVar(&o.target, "target", "", l.say(
		"`URL` of the server to test, e.g. http://localhost:3000; a log does not name one",
		"시험할 서버의 `주소`. 예: http://localhost:3000. 로그에는 적혀 있지 않아요"))
	fs.StringVar(&o.out, "out", "", l.say(
		"write the scenario to this `file` (default: print it)",
		"시나리오를 이 `파일`에 써요(기본값: 화면에 출력)"))
	fs.BoolVar(&o.force, "force", false, l.say(
		"replace the file named by --out if there is one",
		"--out 파일이 이미 있으면 덮어써요"))
	curlFlag(fs, &o.curl, l)
	siteFlag(fs, &o.site, l)
	fs.StringVar(&o.from, "from", "", l.say(
		"the `file` to read; naming it without this flag does the same",
		"읽을 `파일`. 이 플래그 없이 파일만 적어도 돼요"))
	fs.Func("format", l.say(
		"what `kind` of file it is, in case tmula gets it wrong: accesslog, openapi or har",
		"파일의 `종류`. tmula가 잘못 알아볼 때 써요. accesslog, openapi, har 중 하나"),
		func(v string) error {
			if !slices.Contains([]string{"auto", kindLog, kindOpenAPI, kindHAR}, v) {
				return errors.New(l.say("choose accesslog, openapi or har", "accesslog, openapi, har 중에서 고르세요"))
			}
			o.format = v
			return nil
		})
	return fs, o
}

// initScenario implements `tmula init`: it turns a log or an API description into a
// scenario, a file in which the user can correct the journey before it is run.
func initScenario(args []string) error {
	l := langOf(args)
	fs, o := initFlags(l)
	files, err := parseFlags(fs, args, l)
	if err != nil {
		return err
	}
	// A big log takes a while, so what a typo can spoil is looked at before it is read.
	if err := o.check(files, l); err != nil {
		return err
	}
	var pasted []fill.Request
	if o.curl != "" {
		if pasted, err = readCurl(o.curl, l); err != nil {
			return err
		}
	}
	src, err := o.read(l)
	if err != nil {
		return err
	}
	src.pasted = pasted
	if src.kind == kindScenario {
		line := commandLine([]string{"run", src.file})
		return l.fail(
			fmt.Sprintf("%s is a scenario already. Run it: %s", src.file, line),
			fmt.Sprintf("%s 파일은 이미 시나리오예요. 바로 실행할 수 있어요: %s", src.file, line))
	}
	sc := src.sc
	if sc.Target = cmp.Or(o.target, sc.Target); sc.Target == "" {
		line := commandLine(withFlag(append([]string{"init"}, args...), "target", "http://localhost:3000"))
		return l.fail(
			fmt.Sprintf("%s does not say which server to test. Add its address: %s", src.file, line),
			fmt.Sprintf("%s 파일에는 시험할 서버의 주소가 없어요. 주소를 붙여 주세요: %s", src.file, line))
	}

	if sc.Probe == nil {
		sc.Probe = &domain.Probe{} // or the file would run something else than what it was made from
	}
	if signsIn(pasted) {
		sc = withoutLogin(sc)
	}

	// Placeholders for passwords are fine here: the user fills them in, in the file.
	spec, err := scenariofile.ExpandScaffold(sc)
	if err != nil {
		return err
	}
	if pasted != nil {
		(&runOptions{curl: o.curl}).fillIn(&spec, &src, l)
		sc = sending(sc, spec)
	}
	doc, err := importer.Marshal(sc)
	if err != nil {
		return err
	}
	todo := leftToDo(src, sc, spec, l)
	doc = append(scenarioHeader(src, todo, l), doc...)

	s := screenOf(os.Stderr)
	whatWasRead(s, l, src, stepCount(spec))
	printParagraphs(s.w, "", s.width, unreadableLines(src.log, l))
	if len(todo) > 0 {
		fmt.Fprintln(s.w)
		printParagraphs(s.w, "", s.width, todo)
	}
	if o.out == "" {
		_, err = os.Stdout.Write(doc)
		return err
	}
	// Whoever recorded a login has it in there, so it is nobody else's business. A file that
	// is replaced would keep its rights.
	if info, err := os.Stat(o.out); err == nil && info.Mode().IsRegular() {
		if err := os.Chmod(o.out, info.Mode().Perm()&0o700); err != nil {
			return err
		}
	}
	if err := os.WriteFile(o.out, doc, 0o600); err != nil {
		return err
	}
	line := commandLine([]string{"run", o.out})
	fmt.Fprintln(s.w)
	printParagraphs(s.w, "", s.width, []string{l.say(
		fmt.Sprintf("Wrote %s. To run it: %s", o.out, line),
		fmt.Sprintf("%s 파일을 썼어요. 이렇게 실행해요: %s", o.out, line))})
	return nil
}

// sending puts what the steps of a run send back into the file that the run came from.
func sending(sc scenariofile.Scenario, spec runspec.RunSpec) scenariofile.Scenario {
	sc.Skip = spec.Skip
	if sc.Graph != nil {
		sc.Templates = spec.Templates
		return sc
	}
	sc.Flow = slices.Clone(sc.Flow)
	for i := range sc.Flow {
		step := &sc.Flow[i]
		t := spec.Templates[scenariofile.TemplateID(step.ID)]
		step.Request, step.Headers, step.Body = t.Method+" "+t.Path, t.Headers, scenariofile.Payload(t.PayloadTemplate)
	}
	return sc
}

// check finds out which file is meant, and whether the other flags can work.
func (o *initOptions) check(files []string, l lang) error {
	if o.from != "" {
		files = append([]string{o.from}, files...)
	}
	switch {
	case len(files) == 0:
		return l.fail(
			"what should become a scenario? Name an access log, e.g. tmula init access.log --target http://localhost:3000 --out scenario.yaml. More: tmula init --help",
			"무엇을 시나리오로 바꿀까요? 액세스 로그를 적어 주세요. 예: tmula init access.log --target http://localhost:3000 --out scenario.yaml. 더 보기: tmula init --help")
	case len(files) > 1 && strings.Contains(files[1], "://"):
		return l.fail(
			fmt.Sprintf("if %s is the server to test, write --target %s", files[1], files[1]),
			fmt.Sprintf("%s 서버를 시험하려면 이렇게 쓰세요: --target %s", files[1], files[1]))
	case len(files) > 1:
		return l.fail(
			fmt.Sprintf("one file at a time, please; there is also %q", files[1]),
			fmt.Sprintf("파일은 하나만 쓸 수 있어요. %q도 적혀 있어요", files[1]))
	case strings.Contains(files[0], "://"):
		return l.fail(
			fmt.Sprintf("%s is an address, not a file. Try: tmula init access.log --target %s", files[0], files[0]),
			fmt.Sprintf("%s 자리에는 파일이 와야 해요. 주소는 이렇게 써요: tmula init access.log --target %s", files[0], files[0]))
	}
	o.from = files[0]
	if o.target != "" {
		target, err := domain.ParseTarget(o.target)
		if err != nil {
			return l.fail(
				fmt.Sprintf("%q is not the address of a server. Write it like http://localhost:3000", o.target),
				fmt.Sprintf("%q 부분은 서버 주소가 아니에요. 이렇게 써 주세요: http://localhost:3000", o.target))
		}
		o.target = target.String()
	}
	if info, err := os.Stat(o.out); err == nil && info.Mode().IsRegular() && !o.force {
		return l.fail(
			fmt.Sprintf("%s already exists. Use --force to replace it", o.out),
			fmt.Sprintf("%s 파일이 이미 있어요. 덮어쓰려면 --force를 붙이세요", o.out))
	}
	return nil
}

// addressesInAFile is how many different addresses a step has in a file that people read.
const addressesInAFile = 50

// read turns the file into a journey. readSource tells what a file is by itself, unless
// the user knows better.
func (o *initOptions) read(l lang) (source, error) {
	how := importer.AccessLogOptions{Site: o.site, MaxInputs: addressesInAFile}
	if o.format == "auto" {
		return readSource(o.from, how, l)
	}
	if o.site != "" && o.format == kindOpenAPI {
		return source{}, noSites(o.from, l)
	}
	f := os.Stdin
	if o.from != "-" {
		var err error
		if f, err = os.Open(o.from); err != nil {
			return source{}, err
		}
		defer f.Close()
	}
	src := source{file: o.from, kind: o.format}
	var err error
	if src.sc, src.log, err = importStream(f, o.format, o.from, how, math.MaxInt64); err != nil {
		return source{}, l.about(o.from, err)
	}
	src.notes = siteNote(src, l)
	return src, nil
}

// shownLines is how many unreadable lines are shown. The first ones tell what is wrong
// with all of them, as a rule.
const shownLines = 3

func unreadableLines(st *importer.AccessLogStats, l lang) []string {
	if st == nil {
		return nil
	}
	var out []string
	for _, s := range st.SkippedSamples[:min(len(st.SkippedSamples), shownLines)] {
		out = append(out, l.say(
			fmt.Sprintf("Line %d is unreadable: %s", s.Line, s.Text),
			fmt.Sprintf("%d번째 줄은 읽을 수 없어요: %s", s.Line, s.Text)))
	}
	return out
}

// leftOut says which steps the importer would rather not send, and why.
func leftOut(spec runspec.RunSpec, l lang) []string {
	var deleting []domain.ID
	var open []string
	for _, n := range spec.Graph.Nodes {
		address := spec.Templates[n.APITemplateID].Path
		_, query, _ := strings.Cut(address, "?")
		switch {
		case !slices.Contains(spec.Skip, n.ID):
		case fill.IsOpen(query): // the name of a step has no query
			open = append(open, spec.StepLabel(n.ID)+"?"+query)
		case fill.IsOpen(address):
			open = append(open, spec.StepLabel(n.ID))
		default:
			deleting = append(deleting, n.ID)
		}
	}
	var out []string
	if len(open) > 0 {
		out = append(out, l.say(
			"Left out, because it takes a real value where the {…} is: "+some(open, l)+".",
			"주소의 {…} 자리에 넣을 실제 값이 없어서 뺐어요: "+some(open, l)+"."))
	}
	if len(deleting) > 0 {
		out = append(out, l.say(
			"Left out, because a test should not delete anything unasked: "+stepNames(spec, deleting, l)+".",
			"시험이 멋대로 지우면 안 되니 뺐어요: "+stepNames(spec, deleting, l)+"."))
	}
	return out
}

// leftToDo says what only the user can fill in.
func leftToDo(src source, sc scenariofile.Scenario, spec runspec.RunSpec, l lang) []string {
	var out []string
	left := func(id domain.ID) bool { return slices.Contains(spec.Skip, id) }
	switch blank := slices.DeleteFunc(fill.Missing(spec.Graph, spec.Templates), left); {
	case len(blank) == 0:
	case sc.Graph != nil:
		var steps []string
		for _, id := range blank {
			steps = append(steps, spec.StepLabel(id))
		}
		out = append(out, l.say(
			"A log does not show what was sent, so these steps have no body yet: "+strings.Join(steps, ", ")+". Most servers refuse them like that. Put the body next to the path, for example:",
			"로그에는 무엇을 보냈는지가 없어서 이 단계들은 본문이 비어 있어요: "+strings.Join(steps, ", ")+". 이대로는 서버가 대부분 거절해요. path 옆에 본문을 써 주세요. 예:")+
			"\n  body: { item: 7 }")
	default:
		steps := stepNames(spec, blank, l)
		out = append(out, l.say(
			"These steps have no body: "+steps+". If the server expects one, put it next to the request, for example:",
			"이 단계들은 본문이 비어 있어요: "+steps+". 서버가 본문을 받는다면 request 옆에 써 주세요. 예:")+
			"\n  body: { item: 7 }")
	}
	if notes := leftOut(spec, l); len(notes) > 0 {
		out = append(append(out, notes...), l.say(
			"To send one all the same, complete its address and take it off the list under skip.",
			"그래도 보내려면 주소를 채우고 skip 목록에서 지우세요."))
	}
	if steps, who := madeUp(src, l); steps != "" {
		out = append(out, l.say(
			"The log names real people, and a test must not ask for them. These steps ask for somebody made up ("+who+"): "+steps+". Put a test account there if the server has to know them.",
			"로그에 실제 사람의 이메일이나 전화번호가 있어서, 이 단계에는 지어낸 값("+who+")을 넣었어요: "+steps+". 서버에 있는 사람이어야 하면 그 자리에 시험용 계정을 넣으세요."))
	}
	var cut []domain.ID
	for _, n := range spec.Graph.Nodes {
		if len(spec.Templates[n.APITemplateID].Seen) == addressesInAFile {
			cut = append(cut, n.ID)
		}
	}
	if len(cut) > 0 {
		out = append(out, l.say(
			fmt.Sprintf("To keep the file short, these steps have only their %d most popular addresses: %s. A run of the log itself takes up to 1,000 for each.", addressesInAFile, stepNames(spec, cut, l)),
			fmt.Sprintf("파일이 길어지지 않게, 이 단계에는 가장 많이 찾은 주소 %d개만 담았어요: %s. 로그로 바로 실행하면 단계마다 1,000개까지 써요.", addressesInAFile, stepNames(spec, cut, l))))
	}
	if auth, _ := json.Marshal(sc.Auth); bytes.Contains(auth, []byte("REPLACE_ME")) {
		out = append(out, l.say(
			"Visitors have to sign in: put a test account where REPLACE_ME stands under auth. If you have a token, you can add --auth-source env:TOKEN to the run instead.",
			"로그인이 필요해요. auth 아래의 REPLACE_ME 자리에 시험용 계정을 넣어 주세요. 토큰이 있으면 그 대신 실행할 때 --auth-source env:TOKEN을 붙여도 돼요."))
	}
	if secrets := api.Secrets(spec); (src.kind == kindHAR || src.pasted != nil) && len(secrets) > 0 {
		names := strings.Join(secrets, ", ")
		out = append(out, l.say(
			"The file holds what the browser sent, logins included ("+names+"). Don't share it.",
			"브라우저가 보낸 내용이 로그인 정보까지 그대로 들어 있어요("+names+"). 이 파일은 공유하지 마세요."))
	}
	for _, adv := range sc.AuthAdvisories {
		out = append(out, l.say("Note: ", "참고: ")+adv.Message()[string(l)]+".")
	}
	return out
}

// guideURL is where the guide is, up to its language. Who has only the program has no other
// way to it.
const guideURL = "https://github.com/chordpli/tmula/blob/main/docs/guide."

// scenarioHeader is the comment at the top of the file: what is left to do, and what the
// words mean that only a learned scenario has.
func scenarioHeader(src source, todo []string, l lang) []byte {
	var b bytes.Buffer
	name := filepath.Base(src.file)
	parts := [][]string{{l.say(
		"Generated by `tmula init` from "+name+". To run it: tmula run <this file>",
		name+" 파일로 `tmula init`이 만들었어요. 실행 방법: tmula run <이 파일>")}, todo}
	if src.log != nil {
		parts = append(parts, []string{l.say(
			"weight: how often visitors went from one step to the next.\n"+
				"seen: the addresses they asked for, and how often. Yours ask for the same. Without it, or with a value like {{.id}} in path, they ask for path.\n"+
				"probe: how hard to push. The load climbs to peakRps requests per second; busiestRps is what the busiest minute of the log had.",
			"weight: 방문자가 한 단계에서 다음 단계로 간 비율이에요.\n"+
				"seen: 방문자가 요청한 주소와 횟수예요. 시험할 때도 이대로 요청해요. seen을 지우거나 path에 {{.id}} 같은 값을 넣으면 path로 요청해요.\n"+
				"probe: 얼마나 세게 밀지예요. 요청을 초당 peakRps건까지 늘려요. busiestRps는 로그에서 가장 붐빈 1분의 초당 요청 수예요.")})
	} else {
		parts = append(parts, []string{l.say(
			fmt.Sprintf("probe: one visitor at a time, then a growing crowd, then one at a time again. The load climbs to %d requests per second. To push harder, write for example:\n  probe: { peakRps: 200 }", domain.DefaultPeakRPS),
			fmt.Sprintf("probe: 먼저 한 명씩, 다음에 점점 많은 사람이, 다시 한 명씩 방문해요. 요청을 초당 %d건까지 늘려요. 더 세게 밀려면 이렇게 쓰세요.\n  probe: { peakRps: 200 }", domain.DefaultPeakRPS))})
	}
	parts = append(parts, []string{l.say(
		"The guide has everything else that a file can say, like the list of logins under auth:\n  "+guideURL+"en.md",
		"auth에 적는 계정 목록처럼 여기에 더 쓸 수 있는 것은 가이드에 있어요.\n  "+guideURL+"ko.md")})
	for i, p := range parts {
		if i > 0 && len(p) > 0 {
			fmt.Fprintln(&b, "#")
		}
		printParagraphs(&b, "# ", 78, p)
	}
	return b.Bytes()
}

// printParagraphs breaks texts into lines. One that begins with a space is an example
// and stays as it is.
func printParagraphs(w io.Writer, before string, width int, paragraphs []string) {
	for _, p := range paragraphs {
		for _, text := range strings.Split(p, "\n") {
			lines := []string{text}
			if !strings.HasPrefix(text, " ") {
				lines = wrap(text, width-len(before))
			}
			for _, line := range lines {
				fmt.Fprintln(w, before+line)
			}
		}
	}
}

// importScenarioStats is importStream for a file that is in memory already.
func importScenarioStats(data []byte, format, name string) (scenariofile.Scenario, *importer.AccessLogStats, error) {
	return importStream(bytes.NewReader(data), format, name, importer.AccessLogOptions{}, math.MaxInt64)
}

// importStream turns what r holds into a scenario. An access log is learned line by
// line and comes with a report of what the learner kept and left out; an OpenAPI or
// HAR document has to be read whole, up to maxDocument bytes, and has no report.
func importStream(r io.Reader, format, name string, how importer.AccessLogOptions, maxDocument int64) (scenariofile.Scenario, *importer.AccessLogStats, error) {
	none := scenariofile.Scenario{}
	in, err := importer.Open(r)
	if err != nil {
		return none, nil, err
	}
	kind := format
	if kind == "" || kind == "auto" {
		head, _ := in.Peek(in.Size()) // an error comes up again when reading on
		if kind = sniffFormat(name, head); kind == "" {
			line, _, _ := strings.Cut(strings.TrimSpace(string(head)), "\n")
			if line == "" { // a server that nobody visited rotates its log all the same
				return none, nil, domain.Tell("the file is empty", "빈 파일이에요")
			}
			return none, nil, domain.Tell(
				fmt.Sprintf("this is neither an access log nor an OpenAPI document nor a HAR recording. It begins with %.80q", line),
				fmt.Sprintf("액세스 로그도, OpenAPI 문서도, HAR 기록도 아니에요. 첫 줄은 이래요: %.80q", line))
		}
	}
	switch kind {
	case "accesslog":
		sc, stats, err := importer.FromAccessLogReader(in, how)
		if err != nil {
			return none, nil, err
		}
		return sc, &stats, nil
	case "openapi", "har":
		data, err := io.ReadAll(http.MaxBytesReader(nil, io.NopCloser(in), maxDocument))
		if err != nil {
			return none, nil, err
		}
		var sc scenariofile.Scenario
		if kind == "har" {
			sc, err = importer.FromHAR(data, how.Site)
		} else {
			sc, err = importer.FromOpenAPI(data)
		}
		return sc, nil, err
	default:
		return none, nil, domain.Tell(
			fmt.Sprintf("there is no format %q. It can be accesslog, openapi or har", format),
			fmt.Sprintf("%q 형식은 없어요. accesslog, openapi, har 중에서 골라 주세요", format))
	}
}

// documentMaxBytes bounds an uploaded OpenAPI or HAR document, which has to be held
// in memory. A file on disk has no such limit: it is the user's own memory.
const documentMaxBytes = 64 << 20

// importRunSpecWithStats converts an uploaded API description or access log
// into a RunSpec plus optional coverage stats for the web import endpoint
// (POST /api/import). Inputs that name no host (access logs, server-less OpenAPI
// specs) leave the target blank for the user to fill in. Access-log imports carry
// the learner's coverage mapped onto the wire type; spec conversions return nil
// stats, which omits the field from the response.
func importRunSpecWithStats(r io.Reader, format string) (runspec.RunSpec, *api.ImportStats, error) {
	sc, stats, err := importStream(r, format, "", importer.AccessLogOptions{}, documentMaxBytes)
	if err != nil {
		return runspec.RunSpec{}, nil, err
	}
	named := sc.Target != ""
	if !named {
		sc.Target = "http://localhost:9000" // nothing expands without a target
	}
	// ExpandScaffold, not Expand: the importer deliberately emits REPLACE_ME_* secrets
	// for every derived security scheme, and this is the scaffold the web import flow
	// surfaces for the operator to fill. The placeholder gate fires when they RUN it, not
	// here — gating at import would 400 every auth-carrying spec upload.
	spec, err := scenariofile.ExpandScaffold(sc)
	if err != nil {
		return runspec.RunSpec{}, nil, err
	}
	if !named {
		spec.TargetEnv.BaseURL = ""
	}
	// The steps of a document have no names, and the console would show their ids.
	for i, n := range spec.Graph.Nodes {
		if n.APITemplateID != "" {
			spec.Graph.Nodes[i].Label = spec.StepLabel(n.ID)
		}
	}
	var sites []api.ImportSite
	for _, s := range sc.Sites {
		sites = append(sites, api.ImportSite(s))
	}
	if stats == nil {
		if len(sites) > 0 {
			return spec, &api.ImportStats{Sites: sites}, nil
		}
		return spec, nil, nil
	}
	// The response carries the numbers too, but whoever operates the engine sees only
	// its log.
	slog.Info("import", "format", stats.Format, "requests", stats.Requests, "visits", stats.Sessions,
		"steps", len(sc.Templates), "leftOut", strings.Join(stats.LeftOut(domain.English), ", "))
	report := toImportStats(*stats)
	report.Sites = sites
	return spec, report, nil
}

// toImportStats maps the learner's coverage report onto the wire type
// field-for-field. The api package cannot name the importer's type directly
// (the injection keeps those packages decoupled), so the mapping lives here.
func toImportStats(stats importer.AccessLogStats) *api.ImportStats {
	out := &api.ImportStats{
		Format:           stats.Format,
		Requests:         stats.Requests,
		Skipped:          stats.Skipped,
		Unreadable:       stats.Unreadable,
		Assets:           stats.Assets,
		Bots:             stats.Bots,
		Checks:           stats.Checks,
		NeverWorked:      stats.NeverWorked,
		Deletes:          stats.Deletes,
		Deleting:         stats.Deleting,
		OtherSites:       stats.OtherSites,
		BotsKept:         stats.BotsKept,
		OneClient:        stats.OneClient,
		Truncated:        stats.Truncated,
		Sessions:         stats.Sessions,
		Clients:          stats.Clients,
		DroppedEndpoints: stats.DroppedEndpoints,
		AverageRPS:       stats.AverageRPS,
		BusiestRPS:       stats.BusiestRPS,
		VisitSeconds:     stats.VisitSeconds,
		From:             stats.From.Format(time.RFC3339),
		To:               stats.To.Format(time.RFC3339),
	}
	for _, f := range stats.Failing {
		out.Failing = append(out.Failing, api.ImportFailing(f))
	}
	for _, s := range stats.SkippedSamples {
		out.SkippedSamples = append(out.SkippedSamples, api.ImportSkippedSample{
			Line:   s.Line,
			Text:   s.Text,
			Reason: s.Reason,
		})
	}
	return out
}

// sniffFormat infers the format from the file name and then from the content, of
// which data may be only the beginning. It returns "" when it finds nothing.
func sniffFormat(name string, data []byte) string {
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".har") {
		return "har"
	}
	if strings.HasSuffix(lower, ".log") || strings.HasSuffix(lower, ".jsonl") {
		return "accesslog"
	}
	if kind := documentFormat(data); kind != "" {
		return kind
	}
	if importer.LooksLikeAccessLog(data) {
		return "accesslog"
	}
	return ""
}

// openAPIKeyRE finds the top-level keys of an OpenAPI document written in YAML.
var openAPIKeyRE = regexp.MustCompile(`(?m)^["']?(openapi|swagger|paths)["']?[ \t]*:`)

// documentFormat tells the two kinds of documents by their top-level keys: a HAR is
// JSON with a "log" object that holds "entries", OpenAPI/Swagger has "openapi",
// "swagger" or "paths". It looks at the keys and not for the words, because a real
// browser HAR was once taken for OpenAPI and an API can well have a "log" of its
// own; and one by one, because a big document is cut off somewhere.
func documentFormat(data []byte) string {
	if openAPIKeyRE.Match(data) {
		return "openapi"
	}
	doc := json.NewDecoder(bytes.NewReader(data))
	if t, err := doc.Token(); err != nil || t != json.Delim('{') {
		return ""
	}
	found := ""
	for {
		key, err := doc.Token()
		if err != nil {
			return found
		}
		switch key {
		case "openapi", "swagger", "paths":
			return "openapi"
		case "log":
			if bytes.Contains(data, []byte(`"entries"`)) {
				found = "har"
			}
		case json.Delim('}'):
			return found
		}
		var value json.RawMessage
		if doc.Decode(&value) != nil {
			return found
		}
	}
}
