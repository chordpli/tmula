package importer

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/fill"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/mask"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// harDoc is what the importer reads of a HAR file, the recording a browser makes of its
// requests.
type harDoc struct {
	Log struct {
		Entries []harEntry `json:"entries"`
	} `json:"log"`
}

type harEntry struct {
	Request struct {
		Method   string  `json:"method"`
		URL      string  `json:"url"`
		Headers  []harNV `json:"headers"`
		PostData struct {
			MimeType string `json:"mimeType"`
			Text     string `json:"text"`
		} `json:"postData"`
	} `json:"request"`
	Response struct {
		Status      int     `json:"status"`
		RedirectURL string  `json:"redirectURL"`
		Headers     []harNV `json:"headers"`
		Content     struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"response"`
}

type harNV struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// FromHAR builds a scenario from a recording: every request to the site becomes a step, in
// the order they were made. The site is the first one that answered with more than a
// redirect, or the one that is named. What a page brings along (images, scripts) and what
// goes to other sites is not part of the journey, and what deletes something is left out
// until the user puts it back.
//
// The visitors of a test repeat the recorded login if there is one: a cookie or a token
// that the server handed out during the recording, each of them gets for themselves. What
// the browser had from the start goes out as it was recorded.
func FromHAR(data []byte, site string) (scenariofile.Scenario, error) {
	var sc scenariofile.Scenario
	var h harDoc
	if err := json.Unmarshal(data, &h); err != nil {
		return sc, domain.Tell(
			fmt.Sprintf("this HAR recording cannot be read: %v", err),
			fmt.Sprintf("이 HAR 기록을 읽을 수 없어요: %v", err))
	}

	calls := h.calls()
	if len(calls) == 0 {
		return sc, errNothingRecorded
	}
	var err error
	if sc.Target, sc.Sites, err = siteOfCalls(calls, site); err != nil {
		return sc, err
	}
	picked := ""
	if len(sc.Sites) > 0 {
		picked = sc.Sites[0].Name
	}

	ids := newIDSet()
	handedOut := map[string]bool{} // names of the cookies that came during the recording
	var answers []harAnswer
	follows := "" // where the request before was redirected to
	for _, e := range calls {
		if picked != "" && e.site != picked {
			continue
		}
		u, method, path := e.url, e.method, e.path
		// A visitor follows a redirect at once, so its second half is no step of its own.
		redirected := follows != "" && follows == e.Request.URL
		if follows = ""; isRedirect(e.Response.Status) {
			if to, err := u.Parse(e.Response.RedirectURL); err == nil && e.Response.RedirectURL != "" {
				follows = to.String()
			} else if rest, ok := strings.CutPrefix(e.Request.URL, "http://"); ok {
				follows = "https://" + rest // not every tool says where to, but mostly it is this
			}
		}
		if !redirected {
			step := scenariofile.Step{ID: ids.unique(stepID("", method, mask.Address(path))), Request: method + " " + path}
			step.Headers, step.Body = e.sends(handedOut)
			for name, value := range step.Headers {
				if name == "Authorization" {
					step.Headers[name] = fromAnswer(value, answers, sc.Flow)
				}
			}
			sc.Flow = append(sc.Flow, step)
			if load.Deletes(method, path, "") {
				sc.Skip = append(sc.Skip, domain.ID(step.ID))
			}
		}
		for _, h := range e.Response.Headers {
			if name, _, ok := strings.Cut(h.Value, "="); ok && strings.EqualFold(h.Name, "Set-Cookie") {
				handedOut[strings.TrimSpace(name)] = true
			}
		}
		if e.Response.Content.Text != "" {
			answers = append(answers, harAnswer{len(sc.Flow) - 1, e.Response.Content.Text})
		}
	}
	return sc, nil
}

// harCall is a recorded request that could be a step.
type harCall struct {
	harEntry
	url          *url.URL
	method, path string
	site         string
}

func (h harDoc) calls() []harCall {
	var out []harCall
	for _, e := range h.Log.Entries {
		u, err := url.Parse(e.Request.URL)
		if err != nil || u.Host == "" {
			continue
		}
		method := strings.ToUpper(e.Request.Method)
		path, queryAt, ok := cleanTarget(e.Request.URL)
		if ok && httpMethods[strings.ToLower(method)] && kindOfPath(path[:queryAt]) != assetPath {
			out = append(out, harCall{e, u, method, path, siteAt(u.Host)})
		}
	}
	return out
}

// siteAt is a host as people know the site. Unlike in a log of a server, a port says which
// one it is: the pages and the API of an app under development are both at localhost.
func siteAt(host string) string {
	host = strings.TrimPrefix(strings.ToLower(host), "www.")
	return strings.TrimSuffix(strings.TrimSuffix(host, ":80"), ":443")
}

// siteOfCalls finds the site of a recording and its address, and lists all the sites if
// there are several.
func siteOfCalls(calls []harCall, want string) (origin string, sites []scenariofile.Site, err error) {
	want = siteAt(cmp.Or(hostIn(want), want))
	named := func(c harCall) bool { return want == "" || c.site == want }
	// A browser is often sent on at first: from http to https, or from an old name.
	first := slices.IndexFunc(calls, func(c harCall) bool { return named(c) && !isRedirect(c.Response.Status) })
	if first < 0 {
		first = slices.IndexFunc(calls, named)
	}

	requests := map[string]int{}
	for _, c := range calls {
		if requests[c.site]++; requests[c.site] == 1 {
			sites = append(sites, scenariofile.Site{Name: c.site})
		}
	}
	for i := range sites {
		sites[i].Requests = requests[sites[i].Name]
	}
	if first < 0 {
		var names []string
		for _, s := range sites[:min(len(sites), 5)] {
			names = append(names, s.Name)
		}
		return "", nil, domain.Tell(
			fmt.Sprintf("nothing in this recording went to %q. The sites in it: %s", want, strings.Join(names, ", ")),
			fmt.Sprintf("이 기록에는 %q 사이트로 간 요청이 없어요. 기록에 있는 사이트: %s", want, strings.Join(names, ", ")))
	}
	picked := calls[first]
	origin = picked.url.Scheme + "://" + picked.url.Host
	if len(sites) == 1 {
		return origin, nil, nil
	}
	at := slices.IndexFunc(sites, func(s scenariofile.Site) bool { return s.Name == picked.site })
	sites[0], sites[at] = sites[at], sites[0]
	slices.SortStableFunc(sites[1:], func(a, b scenariofile.Site) int { return cmp.Compare(b.Requests, a.Requests) })
	return origin, sites, nil
}

// sends is what a visitor sends of a recorded request. Cookies that were handed out during
// the recording are not in it: the visitor collects their own.
func (e harEntry) sends(handedOut map[string]bool) (map[string]string, scenariofile.Payload) {
	recorded := map[string]string{}
	if e.Request.PostData.Text != "" && e.Request.PostData.MimeType != "" {
		recorded["Content-Type"] = e.Request.PostData.MimeType
	}
	for _, h := range e.Request.Headers {
		value := h.Value
		if strings.EqualFold(h.Name, "Cookie") {
			pairs := slices.DeleteFunc(strings.Split(value, ";"), func(pair string) bool {
				name, _, _ := strings.Cut(pair, "=")
				return handedOut[strings.TrimSpace(name)]
			})
			value = strings.TrimSpace(strings.Join(pairs, ";"))
		}
		if value != "" {
			recorded[h.Name] = value
		}
	}
	headers := fill.Headers(recorded)
	if len(headers) == 0 {
		headers = nil
	}
	return headers, scenariofile.Payload(fill.Literal(e.Request.PostData.Text))
}

// harAnswer is what the server answered to a step.
type harAnswer struct {
	step int
	body string
}

// fromAnswer replaces a recorded token by the one that the visitor gets themselves, if the
// answer to an earlier step held it. That step then keeps it for them.
func fromAnswer(header string, answers []harAnswer, flow []scenariofile.Step) string {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok {
		scheme, token = "", header
	}
	for _, a := range slices.Backward(answers) {
		if token == "" || !strings.Contains(a.body, token) {
			continue
		}
		var v any
		if json.Unmarshal([]byte(a.body), &v) != nil {
			continue
		}
		if path, ok := pathTo(v, token); ok {
			from := &flow[a.step]
			if from.Extract == nil {
				from.Extract = map[string]string{}
			}
			// There can be two of them, such as one for the shop and one for its chat, in one
			// answer or in two. Under the same name, the later one would replace the first.
			name := "token"
			taken := func(s scenariofile.Step) bool {
				at := s.Extract[name]
				return at != "" && (s.ID != from.ID || at != path)
			}
			for n := 2; slices.ContainsFunc(flow, taken); n++ {
				name = fmt.Sprintf("token%d", n)
			}
			from.Extract[name] = path
			return strings.TrimSpace(scheme + " {{." + name + "}}")
		}
	}
	return header
}

// pathTo finds a text in a decoded answer. The path is in the notation of a step's extract.
func pathTo(v any, want string) (string, bool) {
	at := func(key string, child any) (string, bool) {
		if child == want {
			return key, true
		}
		if rest, ok := pathTo(child, want); ok {
			return key + "." + rest, true
		}
		return "", false
	}
	switch v := v.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			if key == "" || strings.ContainsAny(key, ". ") {
				continue // a path cannot name it
			}
			if path, ok := at(key, v[key]); ok {
				return path, true
			}
		}
	case []any:
		for i, child := range v {
			if path, ok := at(strconv.Itoa(i), child); ok {
				return path, true
			}
		}
	}
	return "", false
}
