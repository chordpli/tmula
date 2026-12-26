package verdict

import (
	"slices"
	"sort"
	"strings"
	"unicode"
)

// maxFailures is how many ways of going wrong are kept per step. More than a few are
// variations of the same thing.
const maxFailures = 5

// failures sorts what went wrong into kinds: same status, same class, same answer.
// Each keeps its first request as the example — the first is where a problem starts
// — but of slow ones the slowest, because "how slow" is what one wants to see.
func (w *stepWork) failures() []Failure {
	type kind struct {
		status int
		class  string
		slow   bool
		answer string
	}
	found := make(map[kind]*Failure)
	var order []*Failure
	for _, r := range slices.Concat(w.before, w.crowd, w.after) {
		if !w.bad(r) {
			continue
		}
		k := kind{status: r.Status, class: r.Class, slow: w.slow(r), answer: withoutNumbers(r.Answer)}
		f := found[k]
		if f == nil {
			f = &Failure{Status: r.Status, Class: r.Class, Slow: k.slow, Answer: r.Answer}
			found[k] = f
			order = append(order, f)
		}
		f.Count++
		if f.Count == 1 || (f.Slow && r.LatencyMs > f.LatencyMs) {
			f.At, f.LatencyMs, f.URL, f.Session = r.start(), r.LatencyMs, r.URL, r.Session
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].Count > order[j].Count })
	out := make([]Failure, 0, min(len(order), maxFailures))
	for _, f := range order[:min(len(order), maxFailures)] {
		out = append(out, *f)
	}
	return out
}

// withoutNumbers makes "item 57 is gone" and "item 9 is gone" the same message.
func withoutNumbers(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsDigit(r) {
			return -1
		}
		return r
	}, s)
}
