package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/chordpli/tmula/server/internal/fill"
	"github.com/chordpli/tmula/server/internal/importer"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// What a journey can be made from. The first three are the importer's own names.
const (
	kindLog      = "accesslog"
	kindOpenAPI  = "openapi"
	kindHAR      = "har"
	kindScenario = "scenario"
	kindRequest  = "request" // --get or --post
)

// source is where the journey of a run comes from.
type source struct {
	kind string
	file string // as the user wrote it
	sc   scenariofile.Scenario
	log  *importer.AccessLogStats // what was read, for a log
	// pasted are requests that were copied from a browser, to fill in what the file
	// does not say.
	pasted []fill.Request
	notes  []string // what else to tell the user before the run
}

// learned reports whether the journey was made up from something that does not say
// how much load to send.
func (s source) learned() bool { return s.kind != kindScenario }

// name is what the journey is called in a list.
func (s source) name() string {
	if s.file == "" {
		return s.sc.Flow[0].Request
	}
	return filepath.Base(s.file)
}

// longRead is the size in bytes above which the user is told that a file is being
// read: a log takes about a second for every 50 MB, a packed one ten times that.
const longRead = 10 << 20

// readSource turns the file the user names into a journey, whatever it is. Its
// beginning tells what it is, and a log is then read line by line: some are bigger
// than the memory.
//
// how says what to take from a log; from a recording it can only choose the site.
func readSource(file string, how importer.AccessLogOptions, l lang) (source, error) {
	f, err := os.Open(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return source{}, l.fail(fmt.Sprintf("there is no file %q", file), fmt.Sprintf("%q 파일이 없어요", file))
	case errors.Is(err, fs.ErrPermission): // the usual case for /var/log/nginx
		copied := "sudo cat " + shellWord(file) + " > ~/access-copy.log"
		return source{}, l.fail(
			fmt.Sprintf("you may not read %q. Make a copy for yourself: %s", file, copied),
			fmt.Sprintf("%q 파일을 읽을 권한이 없어요. 읽을 수 있는 사본을 만드세요: %s", file, copied))
	case err != nil:
		return source{}, fmt.Errorf("read %q: %w", file, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err == nil && info.IsDir() {
		return source{}, l.fail(
			fmt.Sprintf("%q is a folder. Name one log file in it", file),
			fmt.Sprintf("%q 자리에는 폴더가 있어요. 그 안의 로그 파일 하나를 적어 주세요", file))
	}
	if err == nil && info.Size() > longRead {
		mb := comma(int(info.Size() >> 20))
		fmt.Fprintln(os.Stderr, l.say(
			fmt.Sprintf("Reading %s (%s MB). This takes a moment.", file, mb),
			fmt.Sprintf("%s 파일(%s MB)을 읽고 있어요. 잠시만 기다려 주세요.", file, mb)))
	}
	in, err := importer.Open(f)
	if err != nil {
		return source{}, l.about(file, err)
	}
	head, err := in.Peek(in.Size())
	first, _, _ := strings.Cut(strings.TrimSpace(string(head)), "\n")
	switch {
	case first == "" && err != nil && !errors.Is(err, io.EOF):
		return source{}, fmt.Errorf("read %q: %w", file, err)
	case first == "":
		return source{}, l.fail(fmt.Sprintf("%q is empty", file), fmt.Sprintf("%q 파일이 비어 있어요", file))
	}

	src := source{file: file, kind: kindOf(file, head)}
	switch {
	case how.Site != "" && (src.kind == kindOpenAPI || src.kind == kindScenario):
		return source{}, noSites(file, l)
	case src.kind == "", src.kind == kindLog && !importer.LooksLikeAccessLog(head):
		return source{}, l.fail(
			fmt.Sprintf("%q is nothing tmula can read. It begins with %.80q.\n"+
				"It takes access logs (nginx, Apache, Caddy, Traefik, AWS load balancer, CloudFront, JSON lines), OpenAPI documents, HAR recordings and scenario files", file, first),
			fmt.Sprintf("%q 파일은 tmula가 읽을 수 없는 형식이에요. 첫 줄은 %.80q예요.\n"+
				"액세스 로그(nginx, Apache, Caddy, Traefik, AWS 로드 밸런서, CloudFront, JSON 줄), OpenAPI 문서, HAR 기록, 시나리오 파일을 읽을 수 있어요", file, first))
	case src.kind == kindScenario:
		var data []byte
		if data, err = io.ReadAll(in); err == nil {
			src.sc, err = scenariofile.Parse(data)
		}
	default:
		src.sc, src.log, err = importStream(in, src.kind, file, how, math.MaxInt64)
	}
	if err != nil {
		return source{}, l.about(file, err)
	}
	src.notes = siteNote(src, l)
	return src, nil
}

func noSites(file string, l lang) error {
	return l.fail(
		fmt.Sprintf("--site chooses among the sites in an access log or a HAR recording, and %s is neither", file),
		fmt.Sprintf("--site는 액세스 로그나 HAR 기록에 섞인 사이트 중 하나를 고를 때 써요. %s 파일은 둘 다 아니에요", file))
}

// siteNote says whose journey this is if the file has requests to several sites. What makes
// up less than a hundredth of a log is not worth a word: some robots make up names.
func siteNote(src source, l lang) []string {
	const shown = 3
	sites := src.sc.Sites
	all := 0
	for _, s := range sites {
		all += s.Requests
	}
	if len(sites) < 2 || src.kind == kindLog && 100*(all-sites[0].Requests) < all {
		return nil
	}
	share := func(s scenariofile.Site) string {
		if src.kind == kindLog {
			return percent(float64(s.Requests) / float64(all))
		}
		return l.say(plural(s.Requests, "request"), "요청 "+comma(s.Requests)+"건")
	}
	var others []string
	for _, s := range sites[1:min(len(sites), 1+shown)] {
		others = append(others, l.say(s.Name+" ("+share(s)+")", s.Name+" "+share(s)))
	}
	if n := len(sites) - 1 - shown; n > 0 {
		others = append(others, l.say(fmt.Sprintf("and %d more", n), fmt.Sprintf("외 %d곳", n)))
	}
	what, of, whatKo, ofKo := "log", " of the requests", "로그", "요청의 "
	if src.kind == kindHAR {
		what, of, whatKo, ofKo = "recording", "", "기록", ""
	}
	return []string{l.say(
		fmt.Sprintf("This %s has requests to %d sites, and this is the journey on %s (%s%s). Choose another one with --site: %s.",
			what, len(sites), sites[0].Name, share(sites[0]), of, strings.Join(others, ", ")),
		fmt.Sprintf("이 %s에는 사이트 %d곳의 요청이 섞여 있어서 %s의 여정만 담았어요(%s%s). 다른 곳은 --site로 고르세요: %s.",
			whatKo, len(sites), sites[0].Name, ofKo, share(sites[0]), strings.Join(others, ", ")))}
}

// madeUp names the steps that ask for somebody who does not exist, and says how that
// somebody is called. An address in a log can name a customer, and no test must ask for a
// real one.
func madeUp(src source, l lang) (steps, who string) {
	if src.kind != kindLog {
		return "", ""
	}
	var names, found []string
	for _, n := range src.sc.Graph.Nodes {
		t := src.sc.Templates[n.APITemplateID]
		asks := false
		for _, one := range []string{importer.Somebody, importer.SomebodysPhone} {
			has := strings.Contains(t.Path, one)
			for path := range t.Seen {
				has = has || strings.Contains(path, one)
			}
			if asks = asks || has; has && !slices.Contains(found, one) {
				found = append(found, one)
			}
		}
		if asks {
			names = append(names, n.Label)
		}
	}
	slices.Sort(found)
	slices.Reverse(found) // the e-mail address first
	return some(names, l), strings.Join(found, ", ")
}

// madeUpNote says so before a run.
func madeUpNote(src source, l lang) string {
	steps, who := madeUp(src, l)
	if steps == "" {
		return ""
	}
	return l.say(
		"The log names real people, and a test must not ask for them. These steps ask for somebody made up ("+who+"): "+steps+".",
		"로그에 실제 사람의 이메일이나 전화번호가 있어서, 시험에는 지어낸 값("+who+")을 써요: "+steps+".")
}

// scenarioKeyRE finds the keys of a scenario file that is broken, or longer than
// what kindOf gets to see.
var scenarioKeyRE = regexp.MustCompile(`(?m)^[\s{]*["']?(flow|graph)["']?[ \t]*:`)

// kindOf tells what a file is from its name and its beginning, "" when it is nothing
// we know.
func kindOf(name string, head []byte) string {
	if kind := sniffFormat(name, head); kind != "" {
		return kind
	}
	var top map[string]json.RawMessage
	if yaml.Unmarshal(head, &top) != nil {
		// The parser it was meant for explains better what is wrong with it.
		if scenarioKeyRE.Match(head) {
			return kindScenario
		}
		return ""
	}
	for _, key := range []string{"flow", "graph", "target"} {
		if _, ok := top[key]; ok {
			return kindScenario
		}
	}
	return ""
}
