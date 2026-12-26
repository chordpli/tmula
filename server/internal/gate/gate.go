package gate

import (
	"fmt"
	"slices"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/chordpli/tmula/server/internal/domain"
)

// KnownIssue lets one problem pass until a date. Every field is required: without a
// reason nobody can tell later whether it may go, and without a date it would never be
// looked at again.
type KnownIssue struct {
	Category domain.FindingCategory `json:"category"`
	Where    string                 `json:"where"`
	Reason   string                 `json:"reason"`
	// Expires is the last day (UTC) on which it passes, as YYYY-MM-DD.
	Expires string `json:"expires"`
	until   time.Time
}

// ParseKnownIssues reads a YAML list of known issues.
func ParseKnownIssues(data []byte) ([]KnownIssue, error) {
	var issues []KnownIssue
	if err := yaml.UnmarshalStrict(data, &issues); err != nil {
		return nil, fmt.Errorf("known issues: %w", err)
	}
	for i := range issues {
		ki := &issues[i]
		missing := ""
		switch {
		case ki.Category == "":
			missing = "category"
		case ki.Where == "":
			missing = "where"
		case ki.Reason == "":
			missing = "reason"
		case ki.Expires == "":
			missing = "expires"
		}
		if missing != "" {
			return nil, fmt.Errorf("known issue %d: %s is missing", i+1, missing)
		}
		if !ki.Category.Valid() {
			return nil, fmt.Errorf("known issue %d: category is breaks, fails or limit, not %q", i+1, ki.Category)
		}
		day, err := time.ParseInLocation(time.DateOnly, ki.Expires, time.UTC)
		if err != nil {
			return nil, fmt.Errorf("known issue %d: expires is a day like 2027-01-31, not %q", i+1, ki.Expires)
		}
		ki.until = day.AddDate(0, 0, 1)
	}
	return issues, nil
}

func (k KnownIssue) expired(now time.Time) bool { return !now.Before(k.until) }

// covers reports whether an entry lets a problem pass. Whoever knows that a step breaks
// knows that it stumbles at times. The other way around it would let a step break of which
// somebody only knew that it fails now and then.
func (k KnownIssue) covers(f domain.Finding) bool {
	return k.Where == f.Where && (k.Category == f.Category ||
		k.Category == domain.FindingBreaks && f.Category == domain.FindingFails && couldBe(f, k.Category))
}

// Accepted is a finding that passes, and why.
type Accepted struct {
	Finding domain.Finding
	Issue   KnownIssue
}

// Result is what there is to decide on.
type Result struct {
	// Open are the findings nobody has accepted.
	Open     []domain.Finding
	Accepted []Accepted
	// Expired are the known issues whose day has passed. They cover nothing any more and
	// need a new decision.
	Expired []KnownIssue
	// Compared tells the open findings that an earlier run had from those it didn't. It
	// is nil without an earlier run.
	Compared *Comparison
}

// Check takes the known issues out of the findings of a run and compares the rest with
// an earlier one, if there is one.
func Check(now Run, before *Run, known []KnownIssue, at time.Time) Result {
	var r Result
	for _, k := range known {
		if k.expired(at) {
			r.Expired = append(r.Expired, k)
		}
	}
	for _, f := range now.Findings {
		i := slices.IndexFunc(known, func(k KnownIssue) bool { return !k.expired(at) && k.covers(f) })
		if i < 0 {
			r.Open = append(r.Open, f)
			continue
		}
		r.Accepted = append(r.Accepted, Accepted{f, known[i]})
	}
	if before != nil {
		c := compare(*before, Run{Findings: r.Open, Verdict: now.Verdict})
		// What has been accepted is still there, it only doesn't count.
		stillThere := func(b domain.Finding) bool {
			return slices.ContainsFunc(r.Accepted, func(a Accepted) bool { return sameTrouble(a.Finding, b) })
		}
		c.Gone = slices.DeleteFunc(c.Gone, stillThere)
		c.Untested = slices.DeleteFunc(c.Untested, func(u Unknown) bool { return stillThere(u.Finding) })
		r.Compared = &c
	}
	return r
}
