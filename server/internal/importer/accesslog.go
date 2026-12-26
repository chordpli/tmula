package importer

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// FromAccessLog learns a behavior graph from real traffic: an access log in any of
// the supported formats (see the Format* constants). Whatever no visitor sent is
// left out, paths collapse into steps (/product/123 -> /product/{id}), requests
// group into visits, and how often one step followed another becomes the weighted
// edges of a graph-first scenario: the traffic of the log in small, to be played
// against another server.
//
// Unlike FromOpenAPI/FromHAR this emits the graph-first form (Graph + Templates +
// Start), because learned journeys branch and a linear flow would lose exactly the
// structure that was learned. Target stays blank even when the log names a host:
// that is production, and what to test is the caller's decision.
//
// FromAccessLog applies the defaults; FromAccessLogWithOptions exposes the knobs
// (format hint, node cap, session gap), FromAccessLogReader takes logs that are
// too big to hold in memory.
func FromAccessLog(data []byte) (scenariofile.Scenario, AccessLogStats, error) {
	return FromAccessLogWithOptions(data, AccessLogOptions{})
}

// FromAccessLogWithOptions is FromAccessLog with the learner's knobs exposed;
// see AccessLogOptions for what each option does and its default.
func FromAccessLogWithOptions(data []byte, opts AccessLogOptions) (scenariofile.Scenario, AccessLogStats, error) {
	return FromAccessLogReader(bytes.NewReader(data), opts)
}

// Format profile names, accepted as AccessLogOptions.Format and returned by
// DetectAccessLogFormat. Caddy and Traefik logs are JSON lines with
// well-known key spellings; they parse with the same tolerant JSON-lines
// parser but keep their own names so a detection or hint reports honestly
// which producer was recognized.
const (
	FormatCombined   = "combined"   // Apache/nginx common & combined text format
	FormatJSONLines  = "json"       // one JSON object per line, tolerant key names
	FormatALB        = "alb"        // AWS Application Load Balancer access log
	FormatCloudFront = "cloudfront" // CloudFront standard (access) log, tab-separated W3C
	FormatCaddy      = "caddy"      // Caddy structured access log (JSON lines)
	FormatTraefik    = "traefik"    // Traefik access log in JSON format
)

const supportedFormats = FormatCombined + ", " + FormatJSONLines + ", " + FormatALB + ", " + FormatCloudFront + ", " + FormatCaddy + ", " + FormatTraefik

const (
	// Defaults applied when an option is zero.
	defaultMaxNodes          = 30
	defaultSessionGapSeconds = 1800
	defaultMaxInputs         = 1000
	// maxRequests is where reading stops. After so many requests a journey does not
	// change any more, and it bounds the memory.
	maxRequests = 2_000_000
	// maxSkippedSamples bounds the parse-failure diagnostics kept in the stats, so
	// a hopeless file cannot bloat an import response.
	maxSkippedSamples = 10
)

// AccessLogOptions tunes the access-log learner. The zero value of every field
// keeps the documented default, so AccessLogOptions{} behaves exactly like
// FromAccessLog.
type AccessLogOptions struct {
	// Format forces a specific log format profile (one of the Format*
	// constants) instead of auto-detection. Use it when detection cannot see
	// the format — e.g. a CloudFront log whose first lines were trimmed.
	// Empty means detect from the content.
	Format string
	// MaxNodes caps how many endpoints stay in the learned graph; see chooseSteps
	// for which. The others fold out and their transitions bridge across.
	// 0 means the default (30); a negative value disables the cap.
	MaxNodes int
	// SessionGapSeconds is the idle gap that splits one client's timeline
	// into separate sessions, mirroring how analytics define a visit.
	// 0 means the default (1800).
	SessionGapSeconds int
	// Site is the host to learn from when the log has several. Empty means the one that
	// people use most; see pickSite.
	Site string
	// MaxInputs is how many different addresses a step keeps, the popular ones first. A
	// server has the popular ones at hand in its cache, so a test that knows only a few
	// is too kind to it. 0 means the default (1000). Long addresses can make it less, see
	// maxInputBytes.
	MaxInputs int

	maxRequests int // for tests; 0 means the constant of that name
}

// AccessLogStats reports what the learner kept and left out, so a capped or
// noisy import is visible instead of silently passing as full coverage.
type AccessLogStats struct {
	// Format is the resolved format profile (a Format* constant): the explicit
	// hint when one was given, else what detection recognized.
	Format string
	// Requests is the number of requests the journey was learned from.
	Requests int
	// Skipped counts everything that was left out. The kinds below are part of it;
	// the rest are methods that belong to no journey (OPTIONS, HEAD), redirects the
	// browser followed at once, and links that work a single time.
	Skipped int
	// Unreadable counts lines that did not parse.
	Unreadable int
	// Assets counts images, scripts, fonts, the site's icon: what a browser fetches
	// for a page.
	Assets int
	// Bots counts what crawlers, monitors, scripts and scanners sent.
	Bots int
	// Checks counts health checks and files only machines ask for (robots.txt).
	Checks int
	// NeverWorked counts requests for endpoints that never once answered with a
	// status below 400: dead links, mostly.
	NeverWorked int
	// Deletes counts what deletes something. It is not part of the journey; see choose.
	// Deleting are these steps, "DELETE /cart/items/{id}", the busiest first. The name of one
	// may mislead: POST /leave/apply asks for a day off.
	Deletes  int
	Deleting []string
	// OtherSites counts requests to other sites than the one that was learned.
	OtherSites int
	// Failing lists what answered with server errors while the log was written, the
	// worst first.
	Failing []Failing
	// BotsKept is set when scripts or crawlers sent nearly everything there is. The
	// journey is then theirs: some logs only have API clients.
	BotsKept bool
	// OneClient is set when the visits of different people cannot be told apart,
	// because a proxy does not pass on their addresses. The mix of requests is
	// right then, the order of steps is not.
	OneClient bool
	// Truncated is set when the log was so long that its end was not read.
	Truncated bool
	// SkippedSamples holds up to ten of the skipped lines that failed to
	// parse — line number, a 120-char text prefix, and the reason — so a
	// half-broken real-world log reports why coverage is partial instead of a
	// bare count. Lines left out by design are counted in Skipped but never
	// sampled here.
	SkippedSamples []SkippedLine
	// Sessions is the number of visits.
	Sessions int
	// Clients is the number of different visitors.
	Clients int
	// DroppedEndpoints counts endpoints beyond the node cap that were folded
	// out of the graph (their transitions bridge across them).
	DroppedEndpoints int
	// AverageRPS and BusiestRPS are the requests per second of the visitors: over
	// the whole log, and in its busiest 60 seconds.
	AverageRPS, BusiestRPS float64
	// VisitSeconds is how long a visit lasted on average. 0 when visits cannot be
	// told apart.
	VisitSeconds float64
	// From and To are the times of the first and the last request.
	From, To time.Time
}

// Failing is something that was broken already when the log was written.
type Failing struct {
	Method string
	// Path is a single address, "/items/113", or stands for all of a step,
	// "/items/{id}", when the trouble is not with single ones. It never has a query:
	// this is printed and shared.
	Path string
	// Status is the server error it answered with most often, 500 or above.
	Status int
	// Failed of its Total requests ended with a server error.
	Failed, Total int
}

// SkippedLine is one sampled parse failure, small enough to render in a
// diagnostic table. It mirrors the wire shape the import endpoint reports
// (api.ImportSkippedSample) so the mapping stays field-for-field.
type SkippedLine struct {
	// Line is the 1-based line number in the input.
	Line int
	// Text is the line's first 120 characters.
	Text string
	// Reason says why the line could not be parsed.
	Reason domain.Text
}

func (s *AccessLogStats) unreadable(n int, line string, reason error) {
	s.Skipped++
	s.Unreadable++
	if len(s.SkippedSamples) < maxSkippedSamples {
		s.SkippedSamples = append(s.SkippedSamples, SkippedLine{Line: n, Text: excerpt(line, 120), Reason: domain.InWords(reason)})
	}
}

// errLongLine is why a line without an end is left out.
var errLongLine = domain.Tell("the line is longer than 1 MiB", "한 줄이 1MiB보다 길어요")

// FromAccessLogReader is FromAccessLogWithOptions for a log that is read line by
// line, compressed with gzip or not. It never holds the text itself.
func FromAccessLogReader(r io.Reader, opts AccessLogOptions) (scenariofile.Scenario, AccessLogStats, error) {
	if opts.MaxNodes == 0 {
		opts.MaxNodes = defaultMaxNodes
	}
	if opts.SessionGapSeconds == 0 {
		opts.SessionGapSeconds = defaultSessionGapSeconds
	}
	if opts.MaxInputs == 0 {
		opts.MaxInputs = defaultMaxInputs
	}
	if opts.maxRequests == 0 {
		opts.maxRequests = maxRequests
	}
	var stats AccessLogStats
	sc, err := learn(r, opts, &stats)
	return sc, stats, err
}

func learn(r io.Reader, opts AccessLogOptions, stats *AccessLogStats) (scenariofile.Scenario, error) {
	none := scenariofile.Scenario{}
	in, err := Open(r)
	if err != nil {
		return none, err
	}
	head, _ := in.Peek(maxLine) // what stops it from being longer comes up again below
	stats.Format = opts.Format
	if stats.Format == "" {
		format, ok := DetectAccessLogFormat(head)
		if !ok {
			return none, notRecognized(head)
		}
		stats.Format = format
	}
	parser, err := parserFor(stats.Format)
	if err != nil {
		return none, err
	}
	c := newCollector(stats)
	c.checkVia(head, parser)
	for n := 1; ; n++ {
		raw, cut, err := nextLine(in)
		line := strings.TrimSpace(string(raw))
		if cut {
			stats.unreadable(n, line, errLongLine)
		} else if line != "" {
			rec, perr := parser.parse(line)
			if perr == nil {
				perr = c.add(rec)
			}
			if perr != nil && !errors.Is(perr, errDirective) {
				stats.unreadable(n, line, perr)
			}
		}
		if c.usable() >= opts.maxRequests {
			_, err := in.Peek(1)
			stats.Truncated = err == nil
			break
		}
		// The end of a compressed log is missing when it was copied while it was
		// written, and some tools put something behind it. What came before is fine.
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, gzip.ErrHeader) {
			break
		}
		if err != nil {
			return none, fmt.Errorf("importer: read access log: %w", err)
		}
	}

	sites, err := c.pickSite(opts.Site)
	if err != nil {
		return none, err
	}
	steps := c.steps()
	visits := c.visits(steps, time.Duration(opts.SessionGapSeconds)*time.Second)
	if len(visits) == 0 {
		return none, stats.nothingLeft()
	}
	c.count(visits, steps)
	c.settleBursts(visits, steps)
	stats.OneClient = mixedUp(visits)
	c.measure(visits)
	sc := c.journey(visits, steps, opts.MaxNodes, opts.MaxInputs)
	sc.Probe, sc.Sites = suggestProbe(stats), sites
	return sc, nil
}

// notRecognized shows the line that nobody could read. Seeing it, people notice that
// they picked the wrong file, or know which format to ask for.
func notRecognized(head []byte) error {
	line, _, _ := strings.Cut(strings.TrimSpace(string(head)), "\n")
	if line == "" {
		return errEmptyLog
	}
	line = excerpt(strings.TrimSpace(line), 80)
	return domain.Tell(
		fmt.Sprintf("this is no access log that tmula knows (%s). It begins with %q", supportedFormats, line),
		fmt.Sprintf("tmula가 아는 액세스 로그가 아니에요(%s). 첫 줄은 이래요: %q", supportedFormats, line))
}

var errEmptyLog = domain.Tell("the log is empty", "로그가 비어 있어요")

// LeftOut says in words what Skipped is made of, one entry per kind, the biggest
// first: "17089 images and scripts", "14234 requests by bots".
func (s AccessLogStats) LeftOut(lang string) []string {
	type kind struct {
		n             int
		one, many, ko string
	}
	kinds := []kind{
		{s.Assets, "image or script", "images and scripts", "이미지와 스크립트 %d건"},
		{s.Checks, "health check or other automatic request", "health checks and other automatic requests", "상태 확인처럼 기계가 보낸 요청 %d건"},
		{s.Bots, "request by a bot", "requests by bots", "봇이 보낸 요청 %d건"},
		{s.NeverWorked, "request that never worked", "requests that never worked", "한 번도 성공하지 못한 요청 %d건"},
		{s.Deletes, "request to delete something", "requests to delete something", "삭제 요청 %d건"},
		{s.OtherSites, "request to another site", "requests to other sites", "다른 사이트로 간 요청 %d건"},
		{s.Unreadable, "unreadable line", "unreadable lines", "읽을 수 없는 줄 %d개"},
		{s.Skipped - s.Assets - s.Checks - s.Bots - s.NeverWorked - s.Deletes - s.OtherSites - s.Unreadable,
			"redirect or technical request", "redirects and technical requests", "리다이렉트나 기술적인 요청 %d건"},
	}
	slices.SortStableFunc(kinds, func(a, b kind) int { return b.n - a.n })
	var out []string
	for _, k := range kinds {
		switch {
		case k.n <= 0:
		case lang == domain.Korean:
			out = append(out, fmt.Sprintf(k.ko, k.n))
		case k.n == 1:
			out = append(out, "1 "+k.one)
		default:
			out = append(out, fmt.Sprintf("%d %s", k.n, k.many))
		}
	}
	return out
}

// nothingLeft explains why there is nothing to learn from: what the log is full of
// instead, or what is wrong with its lines.
func (s AccessLogStats) nothingLeft() error {
	if s.Skipped > s.Unreadable {
		return domain.Tell(
			"there is no visitor in this log, only "+strings.Join(s.LeftOut(domain.English), ", "),
			"이 로그에는 방문자의 요청이 없어요. 있는 것은 이게 전부예요: "+strings.Join(s.LeftOut(domain.Korean), ", "))
	}
	if len(s.SkippedSamples) == 0 {
		return errEmptyLog
	}
	first := s.SkippedSamples[0]
	return domain.Tell(
		fmt.Sprintf("no line of this log can be read. Line %d: %s", first.Line, first.Reason[domain.English]),
		fmt.Sprintf("이 로그에서 읽을 수 있는 줄이 없어요. %d번째 줄: %s", first.Line, first.Reason[domain.Korean]))
}
