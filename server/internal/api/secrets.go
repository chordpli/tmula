package api

import (
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/mask"
)

// This file decides what may leave the engine: to the disk, to a browser, and to
// people who were handed a result.

// publicKillReason replaces a run's internal KillReason on the shared (PII-masked)
// report path. A failed run's KillReason is the raw error text, which can carry
// control-plane internals (e.g. a worker address like dial worker "10.0.0.5:7000").
// A share-token viewer is untrusted, so they see only this generic string; the
// operator report keeps the full detail.
const publicKillReason = "the run did not complete"

// public returns the report for people who only got a link or a file. Everything in
// it that came from requests is clean already: addresses since verdictInput, the
// server's words since load.StepResult.Answer. What is left are facts about this
// installation.
func public(rep Report) Report {
	if rep.Run.KillReason != "" {
		rep.Run.KillReason = publicKillReason
		rep.Run.KillText = domain.Text{domain.English: publicKillReason, domain.Korean: "실행이 끝까지 가지 못했어요"}
	}
	rep.ServerMetrics, rep.MetricsError = nil, ""
	return rep
}

// withoutSecrets returns what may be kept on disk or shown in a browser. It leaves
// out rather than guesses: a login setup goes as a whole, and a body it cannot
// read goes too.
func withoutSecrets(spec RunSpec) StoredSpec {
	var withheld []string
	hide := func(name string) {
		if !slices.Contains(withheld, name) {
			withheld = append(withheld, name)
		}
	}
	loggedIn := func(u load.VirtualUser) bool { return u.Cred.Secret != "" }
	if spec.CredentialPool != nil || spec.LoginFlow != nil || slices.ContainsFunc(spec.Users, loggedIn) {
		hide("login")
	}
	if spec.UserCount == 0 {
		spec.UserCount = len(spec.Users)
	}
	spec.CredentialPool, spec.LoginFlow, spec.Users = nil, nil, nil
	spec.AuthAdvisories = nil
	if clean := domain.WithoutLogin(spec.TargetEnv.BaseURL); clean != spec.TargetEnv.BaseURL {
		hide("login")
		spec.TargetEnv.BaseURL = clean
	}

	clean := make(map[domain.ID]domain.APITemplate, len(spec.Templates))
	for id, t := range spec.Templates {
		if len(t.Headers) > 0 {
			headers := make(map[string]string, len(t.Headers))
			for name, value := range t.Headers {
				if mask.Secret(name, value) && !mask.Reference(value) {
					hide(name)
					continue
				}
				headers[name] = value
			}
			t.Headers = headers
		}
		t.Path = maskAddress(t.Path, hide)
		if len(t.Seen) > 0 {
			seen := make(map[string]int, len(t.Seen))
			for path, n := range t.Seen {
				seen[maskAddress(path, hide)] += n
			}
			t.Seen = seen
		}
		t.PayloadTemplate = maskBody(t.PayloadTemplate, hide)
		clean[id] = t
	}
	spec.Templates = clean
	slices.Sort(withheld)
	return StoredSpec{Spec: spec, Withheld: withheld}
}

// Secrets names what of a run must not be shared: "Cookie", "password".
func Secrets(spec RunSpec) []string { return withoutSecrets(spec).Withheld }

// maskAddress replaces what is secret in an address, leaving everything else byte for byte
// as it was. A secret without a name is told by the address it is missing from.
func maskAddress(address string, hide func(string)) string {
	path, query, asked := strings.Cut(address, "?")
	nameless := false
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if i > 0 && mask.Opens(segs[i-1], seg) {
			segs[i], nameless = mask.Hidden, true
		}
	}
	path = strings.Join(segs, "/")
	if asked {
		found := mask.InQuery(query)
		for _, f := range found {
			if f.Name != "" {
				hide(f.Name)
			}
			nameless = nameless || f.Name == ""
		}
		path += "?" + mask.Without(query, found)
	}
	if nameless {
		hide(path)
	}
	return path
}

// maskBody does the same for a request body: JSON or a form. Of anything else we
// cannot tell what is in it, so it is not kept.
func maskBody(body string, hide func(string)) string {
	if strings.TrimSpace(body) == "" {
		return body
	}
	found, ok := mask.InBody(body)
	if !ok {
		hide("body")
		return ""
	}
	for _, f := range found {
		hide(f.Name)
	}
	return mask.Without(body, found)
}
