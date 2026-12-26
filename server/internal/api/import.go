package api

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/chordpli/tmula/server/internal/domain"
)

// ImportFunc converts an upload (an access log, an OpenAPI document or a HAR
// recording) in the given format ("auto", "accesslog", "openapi" or "har") into a
// runnable RunSpec, and tells what it kept and left out. The stats are nil for
// everything but logs, and recordings of several sites, which only have the sites. It
// takes a reader because logs are bigger than what anybody wants to hold in memory.
type ImportFunc func(r io.Reader, format string) (RunSpec, *ImportStats, error)

// WithImporter wires the scenario importer used by POST /import. Without it the
// import endpoint reports 501 Not Implemented.
func WithImporter(fn ImportFunc) Option {
	return func(s *Server) { s.importFn = fn }
}

// ImportStats mirrors importer.AccessLogStats onto the wire: what the learner
// kept and dropped, so a capped or noisy import is reported instead of silently
// passing as full coverage. The api package cannot name the importer's type
// directly (injection keeps the packages decoupled), so the injected ImportFunc maps
// the fields across.
type ImportStats struct {
	// Format is the resolved access-log format profile (importer.Format*
	// constant): the explicit hint when one was given, else what detection
	// recognized. Omitted when the importer reports none.
	Format string `json:"format,omitempty"`
	// Requests is the number of requests the journey was learned from.
	Requests int `json:"requests"`
	// Skipped counts everything that was left out. The kinds below say why; what they
	// do not cover are methods that belong to no journey, redirects, and links that
	// work a single time.
	Skipped int `json:"skipped"`
	// Unreadable counts lines that did not parse.
	Unreadable int `json:"unreadable"`
	// Assets counts images, scripts and the like, Bots what crawlers, monitors and
	// scanners sent, Checks health checks and what else only machines ask for, such
	// as robots.txt, NeverWorked requests for endpoints that failed every time.
	Assets      int `json:"assets"`
	Bots        int `json:"bots"`
	Checks      int `json:"checks"`
	NeverWorked int `json:"neverWorked"`
	// Deletes counts requests to delete something: a test must not do that unasked.
	Deletes int `json:"deletes"`
	// Deleting are the steps that did, the busiest first.
	Deleting []string `json:"deleting,omitempty"`
	// OtherSites counts requests to other sites than the one whose journey it is.
	OtherSites int `json:"otherSites,omitempty"`
	// Sites are the sites there are requests to, if it is more than one: first the one whose
	// journey it is, then the others.
	Sites []ImportSite `json:"-"` // the answer has them next to the stats
	// Failing lists what answered with server errors while the log was written, the
	// worst first. A run finds it broken as well, and the load is not to blame.
	Failing []ImportFailing `json:"failing,omitempty"`
	// BotsKept is set when nearly everything in the log came from scripts, so that
	// the journey is theirs.
	BotsKept bool `json:"botsKept,omitempty"`
	// OneClient is set when the visitors could not be told apart: the mix of requests
	// is right then, their order is a guess.
	OneClient bool `json:"oneClient,omitempty"`
	// Truncated is set when the log was too long to be read to its end.
	Truncated bool `json:"truncated,omitempty"`
	// Sessions is the number of per-client visits after gap splitting.
	Sessions int `json:"sessions"`
	// Clients is the number of different visitors.
	Clients int `json:"clients"`
	// DroppedEndpoints counts endpoints beyond the node cap that were folded
	// out of the graph (their transitions bridge across them).
	DroppedEndpoints int `json:"droppedEndpoints"`
	// AverageRPS and BusiestRPS are the visitors' requests per second over the whole
	// log and in its busiest 60 seconds.
	AverageRPS float64 `json:"averageRps"`
	BusiestRPS float64 `json:"busiestRps"`
	// VisitSeconds is how long a visit lasted on average. Omitted when unknown.
	VisitSeconds float64 `json:"visitSeconds,omitempty"`
	// From and To are the times of the first and the last request, in RFC 3339.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// SkippedSamples optionally carries a few example dropped lines so the UI
	// can show why coverage is partial. Every field is best-effort: an importer
	// that tracks no diagnostics simply leaves it empty.
	SkippedSamples []ImportSkippedSample `json:"skippedSamples,omitempty"`
}

// ImportSite is a host, and how many requests went there.
type ImportSite struct {
	Name     string `json:"name"`
	Requests int    `json:"requests"`
}

// ImportFailing is something that was broken before any test began.
type ImportFailing struct {
	Method string `json:"method"`
	// Path is a single address, "/items/113", or stands for all of a step,
	// "/items/{id}". It never has a query.
	Path string `json:"path"`
	// Status is the server error it answered with most often.
	Status int `json:"status"`
	// Failed of its Total requests ended with a server error.
	Failed int `json:"failed"`
	Total  int `json:"total"`
}

// ImportSkippedSample is one example line the importer dropped, small enough to
// render in a diagnostic table.
type ImportSkippedSample struct {
	// Line is the 1-based line number in the uploaded document; 0 when unknown.
	Line int `json:"line,omitempty"`
	// Text is the raw line, possibly truncated by the importer.
	Text string `json:"text,omitempty"`
	// Reason says why the line was dropped, in both languages.
	Reason domain.Text `json:"reason,omitempty"`
}

// importResult is a journey that was read, for the console to show and to run.
type importResult struct {
	Graph     domain.ScenarioGraph             `json:"graph"`
	Templates map[domain.ID]domain.APITemplate `json:"templates"`
	Start     domain.ID                        `json:"start"`
	MaxSteps  int                              `json:"maxSteps"`
	// Skip lists the steps that stay out until the user puts them back: those that delete
	// something, and those with a gap in their address that nobody has filled in yet.
	Skip []domain.ID `json:"skip,omitempty"`
	// Secrets names what the steps hold of somebody's login, "Cookie" or "password". A
	// recording has it, and the console must not keep such a journey.
	Secrets []string `json:"secrets,omitempty"`
	// BaseURL is the server that the input itself names. It is absent for a log: the
	// server that wrote it is in production, and must not be suggested as a target.
	BaseURL string `json:"baseUrl,omitempty"`
	// Probe is how hard to push, suggested from the traffic in the log.
	Probe *domain.Probe `json:"probe,omitempty"`
	// Sites is there when the input has requests to several: only the first one is in the
	// journey.
	Sites []ImportSite `json:"sites,omitempty"`
	Stats *ImportStats `json:"stats,omitempty"`
}

const (
	// uploadMaxBytes bounds an upload to POST /import. A log is learned line by line,
	// so its size costs time and no memory.
	uploadMaxBytes = 512 << 20
	// importMaxBytes bounds what is read whole. It is larger than a normal API request
	// (maxRequestBytes) because real HAR captures carry every response body.
	importMaxBytes = 64 << 20
)

// handleImport converts an uploaded access log, OpenAPI document or HAR recording
// into a journey. The request body is the raw file, compressed with gzip or not, and
// ?format selects the parser (default "auto", detected from content).
func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	if s.importFn == nil {
		writeErr(w, http.StatusNotImplemented, fmt.Errorf("api: import is not configured"))
		return
	}
	body := bufio.NewReader(http.MaxBytesReader(w, r.Body, uploadMaxBytes))
	if _, err := body.Peek(1); errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, domain.Tell("the file is empty", "빈 파일이에요"))
		return
	}
	format := r.URL.Query().Get("format")
	if format == "" {
		format = "auto"
	}
	spec, stats, err := s.importFn(body, format)
	// The importer stops early when it has seen enough or cannot read the file. A
	// browser that is still sending would then see a broken connection, not the answer.
	_, _ = io.Copy(io.Discard, body)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		writeErr(w, http.StatusRequestEntityTooLarge, domain.Tell(
			fmt.Sprintf("the file is larger than %d MB, the most that the console can take. In a terminal there is no limit: tmula <file>", tooBig.Limit>>20),
			fmt.Sprintf("콘솔이 받을 수 있는 %dMB보다 큰 파일이에요. 터미널에서는 제한 없이 읽어요: tmula <파일>", tooBig.Limit>>20)))
		return
	case err != nil:
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	answer := importResult{
		Graph: spec.Graph, Templates: spec.Templates, Start: spec.Start, MaxSteps: spec.MaxSteps,
		Skip: spec.Skip, Secrets: inSteps(spec), BaseURL: spec.TargetEnv.BaseURL, Probe: spec.Probe, Stats: stats,
	}
	if stats != nil {
		answer.Sites = stats.Sites
		if stats.Requests == 0 { // a recording
			answer.Stats = nil
		}
	}
	writeJSON(w, http.StatusOK, answer)
}

// inSteps names the secrets that the steps themselves hold. How visitors log in is another
// matter: a description only knows that they have to.
func inSteps(spec RunSpec) []string {
	spec.CredentialPool, spec.LoginFlow, spec.Users = nil, nil, nil
	return Secrets(spec)
}
