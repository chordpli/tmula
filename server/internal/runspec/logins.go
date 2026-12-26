package runspec

import (
	"cmp"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
)

// The logins under auth go before whatever is written in the steps. A file that was made from
// a log and a request out of the browser has the login of whoever copied it in every step, and
// next to a list of accounts everybody would come in as that one person all the same.

const authorization = "Authorization"

// useLogins has the visitors come with the logins they have.
func (r *RunSpec) useLogins() {
	pool := r.CredentialPool
	if pool == nil || pool.Strategy == domain.CredPool && pool.Source == nil &&
		!slices.ContainsFunc(pool.Entries, func(c domain.Credential) bool { return c.Secret != "" }) {
		return
	}
	asOne := make(map[domain.ID]bool)
	for id, t := range r.Templates {
		asOne[id] = r.signsInAsOne(t)
	}
	r.placeToken()
	if r.eachTheirOwn() {
		r.keepLogins(asOne)
	}
}

// signsInAsOne reports whether a step turns everybody into the same person. If its address doesn't
// say that people sign in there, the other steps may: they take their login from its answer.
func (r *RunSpec) signsInAsOne(t domain.APITemplate) bool {
	if t.SomebodyElse || load.SignsInAsOne(t, r.logins()...) {
		return true
	}
	if len(t.Extract) == 0 || !load.MaySignInAsOne(t) {
		return false
	}
	brings := make(map[string]bool)
	for name := range t.Extract {
		brings[strings.TrimSpace(name)] = true
	}
	for _, other := range r.Templates {
		for name, value := range other.Headers {
			for need := range Needs(domain.APITemplate{Path: value}) {
				if brings[need] && (load.SaysWho(name) || strings.EqualFold(name, "Cookie")) {
					return true
				}
			}
		}
	}
	return false
}

// eachTheirOwn reports whether the visitors come with logins of their own, and not all with
// the same one.
func (r *RunSpec) eachTheirOwn() bool {
	pool := r.CredentialPool
	switch {
	case pool == nil:
		return false
	case pool.Strategy == domain.CredPool:
		return pool.Source != nil || len(pool.Entries) > 1
	}
	return pool.Strategy != domain.CredLogin || pool.EffectiveLoginScope() == domain.LoginPerUser
}

// LogsIn reports whether the visitors log in or sign up, and don't come with a token.
func (r RunSpec) LogsIn() bool { return len(r.ownFlow()) > 0 }

// ownFlow are the requests that get a visitor a login or an account.
func (r *RunSpec) ownFlow() []domain.APITemplate {
	var out []domain.APITemplate
	if r.LoginFlow != nil {
		for _, n := range r.LoginFlow.Graph.Nodes {
			if t, sends := r.LoginFlow.Templates[n.APITemplateID]; sends {
				out = append(out, t)
			}
		}
	}
	if r.CredentialPool != nil && r.CredentialPool.SignupFlow != nil {
		for _, s := range r.CredentialPool.SignupFlow.Steps {
			out = append(out, requestOf(s))
		}
	}
	return out
}

// logins are those with which the visitors sign in themselves, or up. They may do more on their
// way, such as adding an address, and the same request in the journey is a step like any other.
func (r *RunSpec) logins() []domain.APITemplate {
	flow := slices.DeleteFunc(r.ownFlow(), func(t domain.APITemplate) bool { return t.Method == http.MethodGet })
	if sure := slices.DeleteFunc(slices.Clone(flow), func(t domain.APITemplate) bool { return !load.SignsIn(t) && !load.SignsUp(t) }); len(sure) > 0 {
		return sure
	}
	return flow[:min(1, len(flow))]
}

// placeToken puts the visitor's token into the Authorization header of every step, and into the
// other headers and the cookies that hold the token of somebody by their name. It does nothing
// if some step says itself where the token belongs. What a visit fills in with something it got
// on its way stays, as long as that isn't the same login for all.
func (r *RunSpec) placeToken() {
	if Needs(slices.Collect(maps.Values(r.Templates))...)["token"] {
		return
	}
	forAll := r.forAll()
	templates := make(map[domain.ID]domain.APITemplate, len(r.Templates))
	for id, t := range r.Templates {
		t.OwnLogin = make(map[string]string)
		for name, value := range t.Headers {
			if own := r.inPlaceOf(name, value, forAll); own != "" {
				t.OwnLogin[name] = own
			}
		}
		if header(t, authorization) == "" {
			t.OwnLogin[authorization] = "Bearer {{.token}}"
		}
		t.Headers = maps.Clone(t.Headers) // the caller holds the original
		maps.DeleteFunc(t.Headers, func(name, value string) bool {
			return t.OwnLogin[name] != "" && strings.Contains(value, "{{") // nobody needs what is filled in there
		})
		templates[id] = t
	}
	r.Templates = templates
}

// forAll returns a test for a text that is the same whoever comes: nothing is filled in, or
// only what a step has brought that signs everybody in as the same person.
func (r *RunSpec) forAll() func(text string) bool {
	fromOne, fromOthers := make(map[string]bool), make(map[string]bool)
	for _, t := range r.Templates {
		brings := fromOthers
		if r.signsInAsOne(t) {
			brings = fromOne
		}
		for name := range t.Extract {
			brings[strings.TrimSpace(name)] = true
		}
	}
	return func(text string) bool {
		for need := range Needs(domain.APITemplate{Path: text}) {
			if need == "token" || need == "subject" || !fromOne[need] || fromOthers[need] {
				return false // the first two are the visitor's own
			}
		}
		return true
	}
}

// header finds a header of a request, however its name is written.
func header(t domain.APITemplate, want string) string {
	for name, value := range t.Headers {
		if strings.EqualFold(name, want) {
			return value
		}
	}
	return ""
}

// inPlaceOf is a header with the visitor's own token instead of the one that is written in it,
// which shows in what form the server wants it. It is "" if the header is there for something
// else, such as the password of a whole test site.
func (r *RunSpec) inPlaceOf(name, value string, forAll func(string) bool) string {
	if strings.EqualFold(name, "Cookie") {
		return ownCookies(value, forAll)
	}
	scheme, _, more := strings.Cut(strings.TrimSpace(value), " ")
	named := func(c domain.Credential) bool { return c.Subject != "" && c.Secret != "" }
	switch {
	case scheme == "", !forAll(value), !strings.EqualFold(name, authorization) && !load.HoldsToken(name):
		return ""
	case !more, strings.HasPrefix(scheme, "{{"):
		return "{{.token}}"
	case strings.EqualFold(scheme, "Bearer"), strings.EqualFold(scheme, "Token"), strings.EqualFold(scheme, "JWT"):
		return scheme + " {{.token}}"
	case strings.EqualFold(scheme, "Basic") && r.CredentialPool.Strategy == domain.CredPool && slices.ContainsFunc(r.CredentialPool.Entries, named):
		return scheme + " {{basicAuth .subject .token}}"
	}
	return ""
}

// ownCookies does the same for a line of cookies. Where the script of a page keeps the token in
// a cookie, no answer of the server sets it.
func ownCookies(line string, forAll func(string) bool) string {
	all, found := strings.Split(line, ";"), false
	for i, cookie := range all {
		if name, value, _ := strings.Cut(cookie, "="); value != "" && forAll(value) && load.HoldsToken(name) {
			before := beforeToken.FindString(value)
			all[i], found = name+"="+before+"{{.token}}", true
			if strings.HasPrefix(before, `"`) {
				all[i] += `"`
			}
		}
	}
	if !found {
		return ""
	}
	return strings.Join(all, ";")
}

// beforeToken is what stands in front of a token in a cookie: "Bearer t-1", Bearer%20t-1.
var beforeToken = regexp.MustCompile(`^"?((?i:bearer|token|jwt)( |%20))?`)

// keepLogins sees to it that nobody becomes somebody else on the way. Where every visit begins
// with a login, another one in the journey that is the same for all is left out. Anywhere else,
// and where later steps go on with its answer, it is sent for the load it makes. asOne are the
// requests of such steps.
func (r *RunSpec) keepLogins(asOne map[domain.ID]bool) {
	for _, n := range r.Graph.Nodes {
		t, sends := r.Templates[n.APITemplateID]
		if !sends || !asOne[n.APITemplateID] {
			continue
		}
		if t.PayloadTemplate == "" && !strings.Contains(t.Path, "?") && len(r.gives(n)) > 0 {
			continue // there is nothing in it, so its answer is about whoever asks
		}
		if rest := *r; len(r.SignIn()) > 0 && !r.missed(n) {
			if rest.Skip = []domain.ID{n.ID}; rest.applySkip() == nil {
				*r = rest
				continue
			}
		}
		t.SomebodyElse, t.OwnLogin = true, nil
		t.Headers = maps.Clone(t.Headers)
		maps.DeleteFunc(t.Headers, func(_, value string) bool {
			needs := Needs(domain.APITemplate{Path: value})
			return needs["token"] || needs["subject"] // the visitor's
		})
		r.Templates = maps.Clone(r.Templates)
		r.Templates[n.APITemplateID] = t
	}
}

// missed reports whether the journey can't do without a step: another one is filled in with
// something from its answer, or there is no other one.
func (r *RunSpec) missed(step domain.Node) bool {
	return len(r.gives(step)) > 0 || !slices.ContainsFunc(r.Graph.Nodes, func(n domain.Node) bool {
		_, sends := r.Templates[n.APITemplateID]
		return sends && n.ID != step.ID
	})
}

// gives lists what other steps are filled in with from the answer to this one. A visitor who
// has a login has a token and a name already.
func (r *RunSpec) gives(step domain.Node) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(r.Templates[step.APITemplateID].Extract)) {
		name = strings.TrimSpace(name)
		if name != "token" && name != "subject" && slices.ContainsFunc(r.Graph.Nodes, func(n domain.Node) bool {
			return n.ID != step.ID && Needs(r.Templates[n.APITemplateID])[name]
		}) {
			out = append(out, name)
		}
	}
	return out
}

// GaveWay says where a login is written that isn't used, because the visitors come with those
// under auth: the headers, and the steps that are left out for it. asked is the spec that
// became this one.
func (r RunSpec) GaveWay(asked RunSpec) []string {
	var headers, steps []string
	for _, n := range asked.Graph.Nodes {
		before, sends := asked.Templates[n.APITemplateID]
		if !sends || slices.Contains(asked.Skip, n.ID) {
			continue
		}
		if !slices.ContainsFunc(r.Graph.Nodes, func(left domain.Node) bool { return left.ID == n.ID }) {
			steps = append(steps, asked.StepLabel(n.ID))
			continue
		}
		for name := range r.Templates[n.APITemplateID].OwnLogin {
			if _, written := before.Headers[name]; written && !slices.Contains(headers, name) {
				headers = append(headers, name)
			}
		}
	}
	slices.Sort(headers)
	return append(headers, steps...)
}

// OfOne names what steps are filled in with that is the same for all visitors, because it comes
// from the answer to a step that signs everybody in as one person, and that step.
func (r RunSpec) OfOne() (values []string, step string) {
	for _, n := range r.Graph.Nodes {
		if values = r.gives(n); len(values) > 0 && r.Templates[n.APITemplateID].SomebodyElse {
			return values, r.StepLabel(n.ID)
		}
	}
	return nil, ""
}

// PerhapsLogins lists the steps that may turn all visitors into one person, although each of them
// has a login: nobody can tell whether people sign in there, see load.MaySignInAsOne.
func (r RunSpec) PerhapsLogins() []string {
	var out []string
	for _, n := range r.Graph.Nodes {
		t := r.Templates[n.APITemplateID]
		if r.eachTheirOwn() && !t.SomebodyElse && load.MaySignInAsOne(t) {
			out = append(out, r.StepLabel(n.ID))
		}
	}
	return out
}

// StillShared names where all visitors send the same login, although they have some of their
// own. Nobody knows whether those belong there. brought are the cookies that came with the login
// of a visitor and take the place of the ones that are written.
func (r RunSpec) StillShared(brought []domain.SetCookies) []string {
	if !r.eachTheirOwn() {
		return nil
	}
	forAll := r.forAll()
	var out []string
	for _, n := range r.Graph.Nodes {
		t := r.Templates[n.APITemplateID]
		if t.SomebodyElse {
			continue
		}
		t.Headers = maps.Clone(t.Headers)
		for name := range t.Headers {
			t.Headers[name] = cmp.Or(t.OwnLogin[name], t.Headers[name])
		}
		out = append(out, sharedIn(t, brought, forAll)...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// sharedIn names where a request has a login that is the same for all: the header, "Cookie (sid)"
// for a cookie, or see load.LoginsIn.
func sharedIn(t domain.APITemplate, brought []domain.SetCookies, forAll func(value string) bool) (out []string) {
	for _, header := range slices.Sorted(maps.Keys(t.Headers)) {
		if !strings.EqualFold(header, "Cookie") {
			if t.Headers[header] != "" && load.SaysWho(header) && forAll(t.Headers[header]) {
				out = append(out, header)
			}
			continue
		}
		for _, cookie := range strings.Split(t.Headers[header], ";") {
			name, value, _ := strings.Cut(strings.TrimSpace(cookie), "=")
			if value != "" && load.SaysWho(name) && forAll(value) && !domain.HasCookie(brought, name) {
				out = append(out, header+" ("+name+")")
			}
		}
	}
	others := load.LoginsIn(t)
	for _, name := range slices.Sorted(maps.Keys(others)) {
		if forAll(others[name]) {
			out = append(out, name)
		}
	}
	return out
}
