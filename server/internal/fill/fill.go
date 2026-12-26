package fill

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/mask"
)

// Missing returns the steps that send a body in real life but have none yet, in
// the order of the graph. A log only shows that a POST happened, not what was in
// it, and most servers refuse an empty one.
func Missing(graph domain.ScenarioGraph, templates map[domain.ID]domain.APITemplate) []domain.ID {
	var out []domain.ID
	for _, n := range graph.Nodes {
		t, ok := templates[n.APITemplateID]
		if !ok || t.PayloadTemplate != "" {
			continue
		}
		switch strings.ToUpper(t.Method) {
		case http.MethodPost, http.MethodPut, http.MethodPatch:
			out = append(out, n.ID)
		}
	}
	return out
}

// Result says what became of the pasted requests.
type Result struct {
	// Filled are the steps that now send what was pasted for them.
	Filled []domain.ID `json:"filled"`
	// Completed are the steps that could not be sent because a part of their address was
	// open, and now can. Those that delete something are not among them.
	Completed []domain.ID `json:"completed,omitempty"`
	// Kept are the steps that go on asking for the many addresses of the log, each with the
	// address that was pasted for it.
	Kept map[domain.ID]string `json:"kept,omitempty"`
	// Auth names the headers that carry the login, such as Cookie or
	// Authorization. They go with every step: people log in once, not per request.
	Auth []string `json:"auth,omitempty"`
	// Unused are the pasted requests that no step sends now.
	Unused []Unused `json:"unused,omitempty"`
}

// Unused is a pasted request that did not help.
type Unused struct {
	Request string `json:"request"` // "POST /cart"
	// Why says what is wrong with it. It is empty when there is no step like it.
	Why domain.Text `json:"why,omitempty"`
}

// Apply returns the templates with each request's address, headers and body put into the step
// it belongs to. Where the log knows several addresses, visitors go on asking for all of
// them. The given templates stay as they are.
func Apply(graph domain.ScenarioGraph, templates map[domain.ID]domain.APITemplate, reqs []Request) (map[domain.ID]domain.APITemplate, Result) {
	out := make(map[domain.ID]domain.APITemplate, len(templates))
	for id, t := range templates {
		headers := make(map[string]string, len(t.Headers))
		for k, v := range t.Headers {
			headers[k] = v
		}
		t.Headers = headers
		out[id] = t
	}

	routes := routesOf(graph, templates)
	res := Result{Filled: []domain.ID{}}
	own := make(map[domain.ID]bool) // templates that got their own request
	hosts := make(map[string]bool)  // hosts at least one step was found on
	for _, r := range reqs {
		at := bestRoute(routes, r)
		if at == nil || r.Unusable != nil {
			res.Unused = append(res.Unused, Unused{r.String(), r.Unusable})
			continue
		}
		t := out[at.template]
		open := IsOpen(t.Path)
		t.Path, t.Seen = complete(t.Path, r), completeAll(t.Seen, r)
		if pasted := at.adopt(t.Path, r); pasted != t.Path && len(t.Seen) < 2 {
			t.Path, t.Seen = pasted, nil
		} else if pasted != t.Path && t.Seen[pasted] == 0 {
			if res.Kept == nil {
				res.Kept = make(map[domain.ID]string)
			}
			res.Kept[at.step] = pasted
		}
		if open && !IsOpen(t.Path) && !load.Deletes(t.Method, t.Path, string(at.step)) {
			res.Completed = append(res.Completed, at.step)
		}
		for name, value := range Headers(r.Headers) {
			setHeader(t.Headers, name, value)
		}
		if r.Body != "" {
			t.PayloadTemplate = Literal(r.Body)
		}
		out[at.template] = t
		own[at.template] = true
		hosts[hostOf(r)] = true
		if !slices.Contains(res.Filled, at.step) {
			res.Filled = append(res.Filled, at.step)
		}
	}

	// The login of the site counts even when it came with a request that is not a
	// step. That of another site does not: "copy all" brings the keys of the
	// analytics and payment providers along.
	if len(hosts) == 0 {
		for _, r := range reqs {
			hosts[hostOf(r)] = true
		}
		if len(hosts) > 1 {
			return out, res
		}
	}
	auth := make(map[string]string)
	for _, r := range reqs {
		if !hosts[hostOf(r)] {
			continue
		}
		for name, value := range r.Headers {
			if name, value, ok := keepHeader(name, value); ok && value != uniqueValue && mask.Sensitive(name) {
				setHeader(auth, name, Literal(value)) // the latest wins: sessions get renewed
			}
		}
	}
	for name, value := range auth {
		res.Auth = append(res.Auth, name)
		for id, t := range out {
			if !own[id] {
				setHeader(t.Headers, name, value)
			}
		}
	}
	slices.Sort(res.Auth)
	return out, res
}

// uniqueValue makes every request carry an id of its own.
const uniqueValue = "{{uuid}}"

// keepHeader decides which of a browser's headers a visitor should send, and
// returns the header in its usual spelling.
func keepHeader(name, value string) (string, string, bool) {
	n := strings.ToLower(name)
	switch n {
	// The connection's own business, or what curl and Go negotiate themselves.
	case "host", "content-length", "connection", "keep-alive", "accept-encoding", "te", "upgrade", "transfer-encoding",
		"expect", "authority", "method", "path", "scheme", "priority", "upgrade-insecure-requests", "dnt",
		// They would turn the answer into "304 Not Modified" or go around a cache
		// that real visitors hit; developer tools add them on their own.
		"if-none-match", "if-modified-since", "if-match", "if-unmodified-since", "if-range", "range", "cache-control", "pragma",
		// They name the site the request was copied from, not the target.
		"origin", "referer",
		// The traffic should not claim to be a browser.
		"user-agent",
		// One trace or request id for ten thousand requests makes a mess of the
		// target's own monitoring.
		"traceparent", "tracestate", "baggage", "sentry-trace", "newrelic", "b3", "x-request-id", "x-correlation-id",
		"request-id", "x-amzn-trace-id", "x-cloud-trace-context":
		return "", "", false
	// With one key for everybody, the server would answer all but the first
	// request from its memory.
	case "idempotency-key", "x-idempotency-key":
		return http.CanonicalHeaderKey(name), uniqueValue, true
	}
	for _, prefix := range []string{":", "sec-", "x-b3-", "x-datadog-", "x-tmula-"} {
		if strings.HasPrefix(n, prefix) {
			return "", "", false
		}
	}
	return http.CanonicalHeaderKey(name), value, true
}

func setHeader(headers map[string]string, name, value string) {
	for have := range headers {
		if strings.EqualFold(have, name) {
			delete(headers, have)
		}
	}
	headers[name] = value
}

// Headers returns what a visitor should send of the headers that a browser sent.
func Headers(recorded map[string]string) map[string]string {
	out := make(map[string]string, len(recorded))
	for name, value := range recorded {
		if name, value, ok := keepHeader(name, value); ok {
			setHeader(out, name, Literal(value))
		}
	}
	return out
}

// ours are the values that no browser sends. Whoever pastes one has written it there, as the
// answer to a run told them to.
var ours = regexp.MustCompile(`\{\{\s*(\.visitor|uuid)\s*\}\}`)

// Literal keeps "{{" in a recorded value from being read as a template. With backquotes
// around it, JSON stays JSON.
func Literal(s string) string {
	var out strings.Builder
	plain := func(s string, before bool) {
		s = strings.ReplaceAll(s, "{{", "{{`{{`}}")
		if rest, ok := strings.CutSuffix(s, "{"); ok && before {
			s = rest + "{{`{`}}" // three in a row are no template
		}
		out.WriteString(s)
	}
	from := 0
	for _, at := range ours.FindAllStringIndex(s, -1) {
		plain(s[from:at[0]], true)
		out.WriteString(s[at[0]:at[1]])
		from = at[1]
	}
	plain(s[from:], false)
	return out.String()
}

// fromStep matches a value that another step gives, or the run itself: "{{.id}}".
var fromStep = regexp.MustCompile(`\{\{[^{}]*\}\}`)

// IsOpen reports whether an address has a part that an API description leaves open: {itemId}.
func IsOpen(address string) bool {
	return strings.Contains(fromStep.ReplaceAllString(address, ""), "{")
}

// isHole reports whether somebody has to fill in a part of an address: an open one, or a
// secret that was not stored.
func isHole(part string) bool { return strings.Contains(part, mask.Hidden) || IsOpen(part) }

// complete returns the address of a step with its holes filled from a request. The rest of
// it stays, because the two paths may begin differently, see bestRoute.
func complete(address string, r Request) string {
	u, err := url.Parse(r.URL)
	if err != nil || !isHole(address) {
		return address
	}
	path, query, asked := strings.Cut(address, "?")
	parts := strings.Split(path, "/")
	given := strings.FieldsFunc(u.EscapedPath(), func(r rune) bool { return r == '/' })
	for i, k := len(parts)-1, len(given)-1; i >= 0 && k >= 0; i-- {
		if parts[i] == "" {
			continue
		}
		if isHole(parts[i]) {
			parts[i] = Literal(given[k])
		}
		k--
	}
	path = strings.Join(parts, "/")
	if !asked {
		return path
	}
	params := strings.Split(query, "&")
	for i, param := range params {
		name, _, named := strings.Cut(param, "=") // a token may stand there without a name
		for _, one := range strings.Split(u.RawQuery, "&") {
			if n, _, ok := strings.Cut(one, "="); isHole(param) && one != "" && ok == named && (n == name || !named) {
				params[i] = Literal(one)
				break
			}
		}
	}
	return path + "?" + strings.Join(params, "&")
}

// adopt returns the address of a step with the ids and the parameters of a request, which is
// known to work. The rest stays, like in complete, and so does an address that somebody has
// written with values from other steps.
func (at *route) adopt(address string, r Request) string {
	u, err := url.Parse(r.URL)
	path, query, _ := strings.Cut(address, "?")
	if err != nil || strings.Contains(address, "{{") || len(segmentsOf(path)) != len(at.segments) {
		return address
	}
	parts := strings.Split(path, "/")
	given := strings.FieldsFunc(u.EscapedPath(), func(r rune) bool { return r == '/' })
	for i, s, k := len(parts)-1, len(at.segments)-1, len(given)-1; i >= 0 && k >= 0; i-- {
		if parts[i] == "" {
			continue
		}
		if at.segments[s] == "" {
			parts[i] = Literal(given[k])
		}
		s, k = s-1, k-1
	}
	if path = strings.Join(parts, "/"); u.RawQuery != "" {
		query = Literal(u.RawQuery)
	}
	if query != "" {
		path += "?" + query
	}
	return path
}

func completeAll(seen map[string]int, r Request) map[string]int {
	if len(seen) == 0 {
		return seen
	}
	out := make(map[string]int, len(seen))
	for address, n := range seen {
		out[complete(address, r)] += n
	}
	return out
}

func hostOf(r Request) string {
	u, err := url.Parse(r.URL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

// route is the address pattern of a step.
type route struct {
	step, template domain.ID
	method         string
	segments       []string // "" stands for any segment
	literals       int
}

func routesOf(graph domain.ScenarioGraph, templates map[domain.ID]domain.APITemplate) []route {
	var out []route
	for _, n := range graph.Nodes {
		t, ok := templates[n.APITemplateID]
		if !ok {
			continue
		}
		// The label of a learned step is its pattern, "GET /items/{id}"; the path of
		// its template is only one example.
		method, path := t.Method, t.Path
		if m, p, ok := strings.Cut(n.Label, " "); ok && strings.EqualFold(m, t.Method) && strings.HasPrefix(p, "/") {
			path = p
		}
		r := route{step: n.ID, template: n.APITemplateID, method: strings.ToUpper(method)}
		for _, s := range segmentsOf(path) {
			if strings.Contains(s, "{") || strings.Contains(s, mask.Hidden) {
				s = ""
			} else {
				r.literals++
			}
			r.segments = append(r.segments, s)
		}
		out = append(out, r)
	}
	return out
}

func segmentsOf(path string) []string {
	path, _, _ = strings.Cut(path, "?")
	var out []string
	for _, s := range strings.Split(path, "/") {
		if s == "" {
			continue
		}
		if plain, err := url.PathUnescape(s); err == nil {
			s = plain
		}
		out = append(out, s)
	}
	return out
}

// bestRoute finds the step a request belongs to, or nil. The two paths may differ
// in how they begin: a proxy often adds or removes a prefix like /api between the
// browser and the server that wrote the log. So they are compared from the end.
func bestRoute(routes []route, r Request) *route {
	u, err := url.Parse(r.URL)
	if err != nil {
		return nil
	}
	path := segmentsOf(u.EscapedPath())
	var best *route
	bestScore := -1
	for i := range routes {
		at := &routes[i]
		if at.method != r.Method {
			continue
		}
		n := min(len(path), len(at.segments))
		same := len(path) == len(at.segments)
		literals := 0
		fits := true
		for k := 1; k <= n && fits; k++ {
			want := at.segments[len(at.segments)-k]
			fits = want == "" || want == path[len(path)-k]
			if want != "" {
				literals++
			}
		}
		// "/" and "/{id}" would match the end of anything.
		if !fits || (!same && literals == 0) {
			continue
		}
		score := 4*literals + 2*n
		if same {
			score++
		}
		if score > bestScore {
			best, bestScore = at, score
		}
	}
	return best
}
