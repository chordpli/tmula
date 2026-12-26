package importer

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/mask"
)

const (
	// fewFailures is where failures begin to mean something. A page that fails gets
	// reloaded, so a second one in a row is no news.
	fewFailures = 3
	// maxFailing is how many addresses are listed.
	maxFailing = 10
)

// answers counts what an address answered, or all addresses of a step.
type answers struct {
	total, failed int
	streak        int            // failures at the end, with nothing else in between
	errors        map[uint16]int // the failures by status
}

func (a *answers) count(h hit) {
	a.total++
	if !h.broke() {
		a.streak = 0
		return
	}
	a.streak++
	a.fail(h.status, 1)
}

func (a *answers) fail(status uint16, times int) {
	if a.errors == nil {
		a.errors = map[uint16]int{}
	}
	a.failed += times
	a.errors[status] += times
}

func (a *answers) add(b answers) {
	a.total += b.total
	a.streak += b.streak
	for status, n := range b.errors {
		a.fail(status, n)
	}
}

// broken reports whether an address has failed ever since it last worked, and too often
// for that to be the bad luck that every address of its step has now and then.
func (a answers) broken(step answers) bool {
	others := step.total - step.streak
	if a.streak < fewFailures || others == 0 { // where nothing works, it is the step
		return false
	}
	luck := float64(step.failed-step.streak+1) / float64(others+2)
	return math.Pow(luck, float64(a.streak)) <= 0.001
}

func (a answers) report(method, path string) Failing {
	out := Failing{Method: method, Path: path, Failed: a.failed, Total: a.total}
	most := 0
	for status, n := range a.errors {
		if n > most || n == most && int(status) < out.Status {
			out.Status, most = int(status), n
		}
	}
	return out
}

// failing finds what was broken before any test began. A run comes across it again,
// and whoever knows about it does not blame the load. The requests have to be in the
// order of the log.
func (c *collector) failing(hits []hit, steps []step) []Failing {
	broke := make([]int, len(steps))
	for _, h := range hits {
		if h.broke() {
			broke[c.stepOf(h)]++
		}
	}
	found := map[uint32]map[string]*answers{} // by step, then by address without its query
	for _, h := range hits {
		at := c.stepOf(h)
		if broke[at] < fewFailures {
			continue
		}
		if found[at] == nil {
			found[at] = map[string]*answers{}
		}
		address, _, _ := strings.Cut(c.paths[h.path].text, "?")
		a := found[at][address]
		if a == nil {
			a = &answers{}
			found[at][address] = a
		}
		a.count(h)
	}

	var out []Failing
	for at, addresses := range found {
		var all, others answers
		for _, a := range addresses {
			all.add(*a)
		}
		for address, a := range addresses {
			if address != "" && a.broken(all) { // "" are those that were forgotten
				out = append(out, a.report(steps[at].method, mask.Address(address)))
			} else {
				others.add(*a)
			}
		}
		// One request in twenty is where a result calls a step broken (internal/verdict).
		if others.failed >= fewFailures && 20*others.failed >= others.total {
			out = append(out, all.report(steps[at].method, steps[at].path))
		}
	}
	slices.SortFunc(out, func(a, b Failing) int {
		return cmp.Or(cmp.Compare(b.Failed, a.Failed), cmp.Compare(a.Path, b.Path), cmp.Compare(a.Method, b.Method))
	})
	return out[:min(len(out), maxFailing)]
}
