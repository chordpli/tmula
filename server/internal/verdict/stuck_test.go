package verdict

import (
	"fmt"
	"maps"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// inTurn is like parted, but what an address met in a part comes in this order, and evenly spread
// over it. A digit stands for a status: 1 for 401, 3 for 503, 4 for 409 and 5 for 500. An o is a
// request that was given up.
func inTurn(parts ...map[string]string) *stepWork {
	start, round := newWorld(1, healthy).t0, 0
	var reqs []Request
	for i, part := range parts {
		var some []Request
		for _, url := range slices.Sorted(maps.Keys(part)) {
			for n, met := range part[url] {
				at := start.Add(time.Duration(i)*20*time.Second + time.Duration(20*float64(n)/float64(len(part[url]))*float64(time.Second)))
				r := Request{Step: "s", Phase: []Phase{Alone, Crowd, Crowd, Replay}[i], URL: url, Status: 200, LatencyMs: 5, End: at.Add(5 * time.Millisecond)}
				if url == "/*" {
					r.URL = fmt.Sprint("/", round%40)
					round++
				}
				if met != '.' {
					r.Failed, r.Status = true, map[rune]int{'1': 401, '3': 503, '4': 409, '5': 500}[met]
				}
				if met == 'o' {
					r.Class = obs.TimeoutClass
				}
				some = append(some, r)
			}
		}
		slices.SortStableFunc(some, func(a, b Request) int { return a.End.Compare(b.End) })
		reqs = append(reqs, some...)
	}
	for i := range reqs {
		reqs[i].Visitor, reqs[i].Session = int64(i+1), fmt.Sprint("v", i+1)
	}
	in := Input{Steps: []StepInfo{{ID: "s", Label: "GET /things"}}, Requests: reqs, CrowdSent: true, CrowdSeconds: 40}
	return newStepWork(in.Steps[0], reqs, newLoadCurve(in), in.Rules.withDefaults())
}

// run is a run in which nothing else was asked for.
func (w *stepWork) run() Input {
	return Input{Steps: []StepInfo{w.info}, Requests: slices.Concat(w.before, w.crowd, w.after), CrowdSent: true, CrowdSeconds: 40}
}

// nth is when an address was asked for the nth time, counted from 0.
func (w *stepWork) nth(url string, n int) time.Time {
	for _, r := range slices.Concat(w.before, w.crowd, w.after) {
		if r.URL == url {
			if n--; n < 0 {
				return r.start()
			}
		}
	}
	return time.Time{}
}

// told writes down which addresses are held, since which request to them, and what they say.
func (h held) told(w *stepWork) string {
	var out []string
	for _, url := range slices.Sorted(maps.Keys(h)) {
		n := 0
		for !w.nth(url, n).IsZero() && w.nth(url, n).Before(h[url].from) {
			n++
		}
		out = append(out, fmt.Sprintf("%s from %d on: %d%s", url, n, h[url].how.status, h[url].how.class))
	}
	return strings.Join(out, ", ")
}

// TestWhatSticks: an address that gives the same wrong answer to everybody from one moment on is in
// that state, if a lone visitor has met it, too. What the others get as well is no such thing.
func TestWhatSticks(t *testing.T) {
	good, some := strings.Repeat(".", 40), strings.Repeat("..3", 130)
	for name, c := range map[string]struct {
		early, late, after map[string]string
		want               string
	}{
		"an order was cut short":       {map[string]string{"/*": good, "/a": "..."}, map[string]string{"/*": some, "/a": "3444"}, map[string]string{"/*": good, "/a": "44"}, "/a from 4 on: 409"},
		"in the same words as ever":    {map[string]string{"/*": good, "/a": "..."}, map[string]string{"/*": some, "/a": "333333333"}, map[string]string{"/*": good, "/a": "33"}, ""}, // most others got better
		"it works again":               {map[string]string{"/*": good}, map[string]string{"/*": some, "/a": "444444"}, map[string]string{"/*": good, "/a": "4."}, ""},
		"it has worked in between":     {map[string]string{"/*": good}, map[string]string{"/*": some, "/a": "444.44"}, map[string]string{"/*": good, "/a": "4"}, "/a from 4 on: 409"},
		"nobody met it alone":          {map[string]string{"/*": good}, map[string]string{"/*": some, "/a": "444444"}, map[string]string{"/*": good}, ""},
		"once, and once alone":         {map[string]string{"/*": good}, map[string]string{"/*": some, "/a": "4"}, map[string]string{"/*": good, "/a": "4"}, ""},
		"it has always said so":        {map[string]string{"/*": good, "/a": "55"}, map[string]string{"/*": some, "/a": "5"}, map[string]string{"/*": good, "/a": "5"}, "/a from 0 on: 500"},
		"first one way, then another":  {map[string]string{"/*": good}, map[string]string{"/*": some, "/a": "55544"}, map[string]string{"/*": good, "/a": "44"}, "/a from 3 on: 409"},
		"one way and another":          {map[string]string{"/*": good}, map[string]string{"/*": some, "/a": "555444"}, map[string]string{"/*": good, "/a": "45"}, "/a from 0 on: 500"},
		"two, each in its own way":     {map[string]string{"/*": good}, map[string]string{"/*": some, "/a": "444", "/b": ".555"}, map[string]string{"/*": good, "/a": "44", "/b": "55"}, "/a from 0 on: 409, /b from 1 on: 500"},
		"one that never answers":       {map[string]string{"/*": good}, map[string]string{"/*": some, "/a": "ooo"}, map[string]string{"/*": good, "/a": "oo"}, "/a from 0 on: 0" + obs.TimeoutClass},
		"the others get that as well":  {map[string]string{"/*": good}, map[string]string{"/*": strings.Repeat("4", 200), "/a": "444"}, map[string]string{"/*": good, "/a": "44"}, ""},
		"the others mostly get that":   {map[string]string{"/*": good}, map[string]string{"/*": strings.Repeat("444444.", 60), "/a": "444"}, map[string]string{"/*": good, "/a": "44"}, ""},
		"the load says it, too":        {map[string]string{"/*": good}, map[string]string{"/*": strings.Repeat(".....5", 65), "/a": "55555555", "/b": "....55"}, map[string]string{"/*": good, "/a": "5"}, "/a from 0 on: 500"},
		"and get it alone, too":        {map[string]string{"/*": good}, map[string]string{"/*": strings.Repeat("4", 200), "/a": "44"}, map[string]string{"/*": strings.Repeat("4", 40), "/a": "4"}, ""},
		"nobody else is there":         {nil, map[string]string{"/a": "444444"}, map[string]string{"/a": "44"}, ""},
		"more than half are like that": {nil, map[string]string{"/a": "444", "/b": "444", "/c": "..."}, map[string]string{"/a": "44", "/b": "44", "/c": ".."}, "/a from 0 on: 409, /b from 0 on: 409"},
		"in the end all of them are":   {map[string]string{"/a": "...", "/b": "..."}, map[string]string{"/a": "..444444", "/b": "....4444"}, map[string]string{"/a": "44", "/b": "44"}, ""},
		"nobody knows the addresses":   {map[string]string{"/*": good, "": "."}, map[string]string{"/*": some, "/a": "4444"}, map[string]string{"/*": good, "/a": "44"}, ""},
	} {
		w := inTurn(map[string]string{"/*": "....."}, c.early, c.late, c.after)
		if c.early == nil {
			w = inTurn(nil, nil, c.late, c.after)
		}
		for range 10 { // it looks at the ways in any order
			if got := w.stuck().told(w); got != c.want {
				t.Fatalf("%s: %q, want %q", name, got, c.want)
			}
		}
	}
}

// TestSinceWhenAnAddressFails: it is in the state in which a lone visitor finds it, whatever the
// load said in front of it.
func TestSinceWhenAnAddressFails(t *testing.T) {
	for name, c := range map[string]struct{ before, early, late, after, want string }{
		"it never worked":              {"", "555", "555", "5", "/a from 0 on: 500"},
		"it worked at first":           {".", "...", ".555", "5", "/a from 5 on: 500"},
		"the load answers for it":      {"", "5", "3333", "5", "/a from 0 on: 500"},
		"it was the load's at first":   {"", "", "3355", "5", "/a from 0 on: 500"},
		"and nobody has asked since":   {"5", "5", "333", "", "/a from 0 on: 500"},
		"not even alone":               {"", "3", "555", "", "/a from 0 on: 503"},
		"it worked for a while":        {"5", "...", "555", "4", "/a from 4 on: 409"},
		"it works again":               {"", "555", "5", ".", "/a from 0 on: 500"},
		"it has never failed in a row": {".", "5.", "5.5", "", "/a from 5 on: 500"},
	} {
		parts := []map[string]string{}
		for _, met := range []string{c.before, c.early, c.late, c.after} {
			parts = append(parts, map[string]string{"/*": ".....", "/a": met})
		}
		w := inTurn(parts...)
		if got := w.failing([]string{"/a"}).told(w); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// TestBrokenFromTheStartOrLeftLikeThis: only the first is a bug that has nothing to do with load.
func TestBrokenFromTheStartOrLeftLikeThis(t *testing.T) {
	for name, c := range map[string]struct {
		before, early, late, after map[string]string
		never, gone                string
	}{
		"before there was much load":   {nil, map[string]string{"/a": "55"}, map[string]string{"/a": "44"}, map[string]string{"/a": "4"}, "/a", ""},
		"later, and always the same":   {nil, nil, map[string]string{"/a": "555"}, map[string]string{"/a": "5"}, "/a", ""},
		"the load said it differently": {nil, nil, map[string]string{"/a": "344"}, map[string]string{"/a": "4"}, "", "/a"},
		"it worked":                    {map[string]string{"/a": "."}, nil, map[string]string{"/a": "444"}, map[string]string{"/a": "4"}, "", "/a"},
		"it worked for a moment":       {map[string]string{"/a": "."}, map[string]string{"/a": ".44"}, map[string]string{"/a": "444"}, map[string]string{"/a": "4"}, "", "/a"},
		"another one did":              {nil, map[string]string{"/b": "..."}, map[string]string{"/a": "444", "/b": "444"}, map[string]string{"/a": "4", "/b": "4"}, "", "/a /b"},
		"another one, in its own way":  {nil, map[string]string{"/b": "..."}, map[string]string{"/a": "555", "/b": "444"}, map[string]string{"/a": "5", "/b": "4"}, "/a", "/b"},
		"the load said it for one":     {nil, nil, map[string]string{"/a": "555", "/b": "355"}, map[string]string{"/a": "5", "/b": "5"}, "/a /b", ""},
	} {
		parts, urls := []map[string]string{}, make(map[string]bool)
		for _, part := range []map[string]string{c.before, c.early, c.late, c.after} {
			some := map[string]string{"/*": "....."}
			maps.Copy(some, part)
			parts = append(parts, some)
			for url := range part {
				urls[url] = true
			}
		}
		w := inTurn(parts...)
		never, gone := w.origins(w.failing(slices.Collect(maps.Keys(urls))), w.crowd[0].start().Add(20*time.Second))
		slices.Sort(never)
		slices.Sort(gone)
		if strings.Join(never, " ") != c.never || strings.Join(gone, " ") != c.gone {
			t.Errorf("%s: never worked %v, left like this %v", name, never, gone)
		}
	}
	w := inTurn(nil, map[string]string{"/*": "...."}, nil, nil) // one every five seconds
	if got := w.halfway(2).Sub(w.crowd[0].start()); got != 5*time.Second {
		t.Errorf("half the time until the third one is %s", got)
	}
}

// TestLeftLikeThis: lone visitors only have trouble with products that had worked, so there is no bug.
// One that has never worked is one, and so is trouble with any other.
func TestLeftLikeThis(t *testing.T) {
	some, fine := strings.Repeat("..3", 40), strings.Repeat(".", 40)
	for name, c := range map[string]struct {
		before, early, late, after map[string]string
		want                       bool
	}{
		"they had worked":            {nil, map[string]string{"/a": "...", "/b": "..."}, map[string]string{"/a": "35555", "/b": "3555"}, map[string]string{"/*": fine, "/a": "55", "/b": "5"}, true},
		"the load had cut them off":  {nil, nil, map[string]string{"/a": "35555", "/b": "3555"}, map[string]string{"/*": fine, "/a": "55", "/b": "5"}, true},
		"another one, and only once": {nil, map[string]string{"/a": "..."}, map[string]string{"/a": "35555"}, map[string]string{"/*": fine + "5", "/a": "55"}, true},
		"others as well":             {nil, map[string]string{"/a": "..."}, map[string]string{"/a": "35555"}, map[string]string{"/*": "." + strings.Repeat("...5", 9), "/a": "55"}, false},
		"others before the load":     {map[string]string{"/*": "55555"}, map[string]string{"/a": "..."}, map[string]string{"/a": "35555"}, map[string]string{"/*": fine, "/a": "55"}, false},
		"one had never worked":       {map[string]string{"/b": "5"}, map[string]string{"/a": "...", "/b": "555"}, map[string]string{"/a": "35555", "/b": "5555"}, map[string]string{"/*": fine, "/a": "55", "/b": "555"}, false},
		"none of them had":           {nil, map[string]string{"/a": "555", "/b": "555"}, map[string]string{"/a": "5555", "/b": "5555"}, map[string]string{"/*": fine, "/a": "55", "/b": "5"}, false},
		"it works again":             {nil, map[string]string{"/a": "..."}, map[string]string{"/a": "35555"}, map[string]string{"/*": fine, "/a": ".."}, false},
	} {
		parts := []map[string]string{{"/*": "....."}, {"/*": fine}, {"/*": some}, {}}
		for i, part := range []map[string]string{c.before, c.early, c.late, c.after} {
			maps.Copy(parts[i], part)
		}
		if got := inTurn(parts...).leftLikeThis(0.05); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if inTurn(map[string]string{"/a": "."}, nil, nil, map[string]string{"/a": "5"}).leftLikeThis(0.05) {
		t.Error("nobody came in a crowd, so it can't have left anything")
	}
	// Having to wait is trouble, too.
	w := inTurn(map[string]string{"/*": "....."}, map[string]string{"/*": fine, "/a": "..."}, map[string]string{"/*": some, "/a": "35555"}, map[string]string{"/*": fine, "/a": "55"})
	w.limit = 1000
	for i := range w.after {
		if w.after[i].URL != "/a" && i%2 == 0 {
			w.after[i].LatencyMs = 2000
		}
	}
	if w.leftLikeThis(0.05) {
		t.Error("lone visitors have to wait for everything else, and that is no trouble")
	}
}

// TestNothingIsLeftOutWithoutAName: three products have said 409 twice in a row. They may be stuck,
// but no lone visitor has asked for any of them, so none can be named. What is left out is always
// told, so the step is judged with them.
func TestNothingIsLeftOutWithoutAName(t *testing.T) {
	fine, some := strings.Repeat(".", 40), strings.Repeat("..3", 130)
	for name, early := range map[string]map[string]string{
		"they never worked": {"/*": fine},
		"they did at first": {"/*": fine, "/a": "...", "/c": "...", "/d": "..."},
	} {
		w := inTurn(map[string]string{"/*": "....."}, early, map[string]string{"/*": some, "/a": "44", "/b": "4", "/c": "44", "/d": "44"}, map[string]string{"/*": fine, "/b": "4.."})
		if left := w.stuck(); len(left) != 3 || left["/a"].sure || left["/c"].sure || left["/d"].sure {
			t.Fatalf("%s: %s, and it is sure: %v", name, left.told(w), left)
		}
		a := Analyze(w.run())
		st := a.StepByID("s")
		if st.State != StateBroken || st.Cause != CauseLoad || len(st.amidst()) > 0 || st.Crowd.Calls != len(w.crowd) {
			t.Errorf("%s: %s, %s, and besides %v: %s", name, st.State, st.Cause, st.amidst(), a.Text[LangEnglish].Why)
		}
	}
}

// TestGoingOnAboutTheOthers: two lone visitors have found the same product stuck, and nobody knows
// yet how the others do without a crowd. So the question goes on, and is about those. If it ends
// like that, the answer says what is known.
func TestGoingOnAboutTheOthers(t *testing.T) {
	some := strings.Repeat("..3", 130)
	parts := []map[string]string{{"/*": "...", "/a": "."}, {"/*": some, "/a": "..."}, {"/*": some, "/a": "3444444"}, {"/a": "44"}}
	w := inTurn(append(slices.Clone(parts[:3]), nil)...)
	q := Questions(w.run())[0]
	for i := range 2 {
		at := w.crowd[len(w.crowd)-1].End.Add(time.Duration(i+1) * time.Second)
		q.Add([]Request{{Step: "s", Phase: Replay, End: at, LatencyMs: 5, Status: 409, Failed: true, URL: "/a", Visitor: int64(1000 + i), Session: fmt.Sprint("again", i)}})
	}
	if _, left := q.work.left["/a"]; !left || q.judge(q.soFar()).Cause != CauseUnclear || q.Settled() {
		t.Errorf("/a is left out: %v, and the others: %+v", left, q.known())
	}
	a := Analyze(inTurn(parts...).run())
	if st := a.StepByID("s"); st.Cause != CauseUnclear || !st.AlwaysFails("/a") {
		t.Errorf("%s, besides %v: %s", st.Cause, st.amidst(), a.Text[LangEnglish].Why)
	}
}

// TestItDoesNotStartOver: that one product never works is known by now, and another one has sold out.
// Whoever meets these once more tells nothing new, so nobody has to come twice because of that.
func TestItDoesNotStartOver(t *testing.T) {
	w := inTurn(map[string]string{"/*": "....."}, map[string]string{"/*": strings.Repeat(".", 100), "/a": "555", "/b": "..."},
		map[string]string{"/*": strings.Repeat(strings.Repeat(".", 49)+"3", 6), "/a": "555555", "/b": ".." + strings.Repeat("4", 40)}, nil)
	q, at, been := Questions(w.run())[0], w.crowd[len(w.crowd)-1].End, make(map[string]bool)
	for i, url := range []string{"/a", "/a", "/b", "/b", "/1", "/a", "/a", "/2", "/a", "/3", "/4"} {
		session, who := q.Next()
		if who == SameVisitor && been[session] {
			t.Errorf("visit %d: %s comes twice", i, session)
		}
		been[session] = who == SameVisitor || been[session]
		at = at.Add(time.Second)
		r := Request{Step: "s", Phase: Replay, End: at, LatencyMs: 5, Status: 200, URL: url, Visitor: int64(1000 + i), Session: fmt.Sprint("again", i)}
		if status := map[string]int{"/a": 500, "/b": 409}[url]; status > 0 {
			r.Status, r.Failed = status, true
		}
		q.Add([]Request{r})
		if i == 1 {
			if _, left := q.work.left["/a"]; !left || len(q.work.left) != 1 {
				t.Fatalf("two have met /a, and what it leaves out is %v", q.work.left)
			}
			clear(been) // now it is about the others, and starts over once
		}
	}
	if len(been) < 4 {
		t.Errorf("only %d came again", len(been))
	}
}

// TestHowManyAreStuck: a product that has failed once may be like all the others that did, if there
// are enough of them. It isn't if some of them work again.
func TestHowManyAreStuck(t *testing.T) {
	again, fine := 3.9, -3.9
	for name, c := range map[string]struct {
		odds             []float64
		one, two, always float64 // how likely it is after a single failure, two of them and six
	}{
		"nobody has asked again":   {make([]float64, 50), 0, 0, 0},
		"one has failed twice":     {[]float64{again}, 0, 0, 0},
		"three have":               {slices.Repeat([]float64{again}, 3), 0.8, 0.99, 1},
		"thirty have":              {slices.Repeat([]float64{again}, 30), 0.95, 1, 1},
		"and as many work again":   {slices.Concat(slices.Repeat([]float64{again}, 30), slices.Repeat([]float64{fine}, 30)), 0.5, 0.98, 1},
		"three, and thirty work":   {slices.Concat(slices.Repeat([]float64{5 * again}, 3), slices.Repeat([]float64{fine}, 30)), 0.1, 0.84, 1},
		"all of them work again":   {slices.Repeat([]float64{fine}, 30), 0, 0, 0},
		"it is what most get soon": {slices.Repeat([]float64{0.2, 0.2, -2}, 20), 0, 0, 0},
	} {
		p := stuckShares(c.odds)
		for odds, want := range map[float64]float64{0: c.one, again: c.two, 5 * again: c.always} {
			if got := p.of(odds); math.Abs(got-want) > 0.05 {
				t.Errorf("%s: %.2f for odds of %.1f, want %.2f", name, got, odds, want)
			}
		}
	}
}

// TestOnlySinceItIsStuck: what an address said before tells as much about the load as any other. From
// then on it says nothing, whoever asks and whenever they do.
func TestOnlySinceItIsStuck(t *testing.T) {
	w := inTurn(map[string]string{"/*": ".....", "/a": "."}, map[string]string{"/*": ".....", "/a": "..3", "/b": "."}, map[string]string{"/*": ".....", "/a": "3344", "/b": "55"}, map[string]string{"/*": ".....", "/a": "4"})
	rest := w.without(held{"/a": {from: w.nth("/a", 6), how: way{status: 409}}}, Rules{}.withDefaults())
	for _, one := range []*stepWork{rest, rest.without(held{"/b": {from: w.nth("/b", 1), how: way{status: 500}}}, Rules{}.withDefaults())} {
		met := ""
		for _, r := range slices.Concat(one.before, one.crowd, one.after) {
			if r.URL == "/a" {
				met += fmt.Sprint(r.Status, " ")
			}
		}
		if met != "200 200 200 503 503 503 " {
			t.Errorf("/a said %s", met)
		}
		later := Request{Step: "s", Phase: Replay, URL: "/a", Status: 200, End: w.after[0].End.Add(time.Minute)}
		if counts, _ := one.says(later); counts {
			t.Error("whoever asks for /a later says something about the step")
		}
		rest = one
	}
	if left := rest.sample(rest.crowd); left.Statuses[500] > 0 || left.Statuses[503] != 3 {
		t.Errorf("without both of them: %v", left.Statuses)
	}
}

// TestHowMostFailed: two hundred refusals are more than any other answer, but not than all errors.
func TestHowMostFailed(t *testing.T) {
	for name, c := range map[string]struct {
		s      Sample
		en, ko string
		status int
	}{
		"one kind":                {Sample{Failed: 9, Statuses: map[int]int{200: 50, 503: 9}}, "503", "503", 503},
		"more errors in two ways": {Sample{Failed: 50, Statuses: map[int]int{409: 20, 500: 14, 503: 16}}, "503", "503", 503},
		"or with no answer":       {Sample{Failed: 50, Timeouts: 18, Statuses: map[int]int{409: 20, 503: 12}}, "timeouts", "시간 초과", 0},
		"more refusals":           {Sample{Failed: 50, Timeouts: 20, Statuses: map[int]int{404: 14, 409: 16}}, "409", "409", 409},
		"as many":                 {Sample{Failed: 40, Statuses: map[int]int{409: 20, 500: 20}}, "500", "500", 500},
		"the login page":          {Sample{Failed: 30, Login: 20, Statuses: map[int]int{302: 20, 503: 10}}, "the login page", "로그인 화면으로 넘어감", 0},
		"a status can be found":   {Sample{Failed: 20, Timeouts: 10, Statuses: map[int]int{502: 10}}, "502", "502", 502},
		"the lower of two":        {Sample{Failed: 20, Statuses: map[int]int{504: 10, 502: 10}}, "502", "502", 502},
		"cut off":                 {Sample{Failed: 20, Timeouts: 4, Incomplete: 3}, "dropped connections", "연결 끊김", 0},
		"half an answer":          {Sample{Failed: 20, Timeouts: 4, Incomplete: 13}, "incomplete answers", "값이 빠진 답", 0},
		"a 404 that is fine":      {Sample{Failed: 5, Statuses: map[int]int{404: 40, 503: 5}, fine: 404}, "503", "503", 503},
	} {
		if en, ko := topStatus(LangEnglish, c.s), topStatus(LangKorean, c.s); en != c.en || ko != c.ko || mainFailure(c.s) != c.status {
			t.Errorf("%s: %s, %s, %d", name, en, ko, mainFailure(c.s))
		}
	}
}

// TestWhatTheRunLeavesBehind: the page gives way to the load, and some products whose orders were
// cut short can't be had any more. "It's the load, not a bug" was the answer, or that such a product
// has a bug that has nothing to do with the load.
func TestWhatTheRunLeavesBehind(t *testing.T) {
	t.Parallel()
	const runs, products = 12, 100
	id := func(visitor int64) int64 { return visitor * 7919 % products }
	for name, c := range map[string]struct {
		over   float64 // how many requests the load makes fail
		share  float64 // of the products for which an order was cut short
		status int     // what they say from then on
		atOnce bool    // so does the order that was
		broken bool    // product 3 has never worked
	}{
		"refused from then on":        {0.25, 0.4, 409, false, false},
		"an error from then on":       {0.25, 0.4, 500, false, false},
		"only a few of them":          {0.25, 0.1, 500, false, false},
		"most of them":                {0.25, 0.9, 409, false, false},
		"most of all products":        {0.5, 0.4, 409, false, false},
		"right away":                  {0.25, 0.4, 409, true, false},
		"next to one with a bug":      {0.25, 0.4, 409, false, true},
		"which look much like it":     {0.25, 0.4, 500, false, true},
		"nothing but the load itself": {0.25, 0, 0, false, false},
	} {
		told, bug := 0, 0
		for seed := range int64(runs) {
			luck, stuck := rand.New(rand.NewSource(seed+7)), make(map[int64]bool)
			w := newWorld(seed, func(rng *rand.Rand, step domain.ID, v float64, after bool) (float64, int) {
				ms, status := healthy(rng, step, v, after)
				if step == "product" && v > 15 && rng.Float64() < c.over {
					status = 503
				}
				return ms, status
			})
			w.url = func(step domain.ID, visitor int64) string { return fmt.Sprintf("/%s/%d", step, id(visitor)) }
			w.deal = func(step domain.ID, _ int64, status int) int {
				switch p := id(w.walk); {
				case step != "product":
				case c.broken && p == 3:
					return 500
				case stuck[p]:
					return c.status
				case status == 503 && luck.Float64() < c.share:
					if stuck[p] = true; c.atOnce {
						return c.status
					}
				}
				return status
			}
			a := w.settle(5, 40, 60)
			st, en, ko := a.StepByID("product"), a.Text[LangEnglish].Why, a.Text[LangKorean].Why
			if a.Outcome != OutcomeBroke || a.Step != "product" {
				t.Errorf("%s, seed %d: %s at %s", name, seed, a.Outcome, a.Step)
				continue
			}
			for _, s := range append([]Step{*st}, st.amidst()...) {
				for _, url := range s.OnlyURLs {
					var p int64
					if _, err := fmt.Sscanf(url, "/product/%d", &p); err != nil {
						t.Fatal(err)
					}
					if isBug := c.broken && p == 3; !isBug && !stuck[p] || (s.Cause == CauseBug) != isBug {
						t.Errorf("%s, seed %d: %s is called %s: %s", name, seed, url, s.Cause, en)
					}
				}
			}
			if strings.Contains(en, "it fails for /product/3, even alone") {
				bug++
			}
			switch {
			case st.Cause == CauseLasting:
				told++
			case strings.Contains(en, "GET /product by now fails for ") && strings.Contains(en, "So the run has used something up there, like its stock, or left something half done.") &&
				strings.Contains(ko, "GET /product 단계가 이제 /product/") && strings.Contains(ko, "재고처럼 쓰면 없어지는 것이 바닥났거나, 처리하다 만 것이 남은 거예요."):
				told++
			}
		}
		t.Logf("%s: told in %d of %d, the bug in %d", name, told, runs, bug)
		if c.share == 0 && told > 0 || c.share > 0 && told < runs-1 {
			t.Errorf("%s: %d of %d runs tell that something stays", name, told, runs)
		}
		if c.broken && bug < runs/2 {
			t.Errorf("%s: %d of %d runs tell the bug", name, bug, runs)
		}
	}
}

// TestLeftBehindIsNoBug: the load makes few requests fail, but each of them leaves a product broken as
// often as not. Alone it still fails now and then, as in the crowd, and that looks like a bug.
func TestLeftBehindIsNoBug(t *testing.T) {
	const products = 100
	id := func(visitor int64) int64 { return visitor * 7919 % products }
	looked := 0
	for seed := range int64(20) {
		luck, stuck := rand.New(rand.NewSource(seed+7)), make(map[int64]bool)
		w := newWorld(seed, func(rng *rand.Rand, step domain.ID, v float64, after bool) (float64, int) {
			ms, status := healthy(rng, step, v, after)
			if step == "product" && v > 15 && rng.Float64() < 0.05 {
				status = 503
			}
			return ms, status
		})
		w.url = func(step domain.ID, visitor int64) string { return fmt.Sprintf("/%s/%d", step, id(visitor)) }
		w.deal = func(step domain.ID, _ int64, status int) int {
			switch p := id(w.walk); {
			case step != "product":
			case stuck[p]:
				return 500
			case status == 503 && luck.Float64() < 0.5:
				stuck[p] = true
			}
			return status
		}
		a := w.settle(5, 40, 60)
		st, en, ko := a.StepByID("product"), a.Text[LangEnglish], a.Text[LangKorean]
		if by := st.evidence.Cause(0.05); by == CauseBug || by == CauseBoth {
			looked++
		}
		said := strings.ReplaceAll(en.Headline+en.Why, "too rarely to say whether load or a bug causes it", "")
		if st.Cause == CauseBug || st.Cause == CauseBoth || strings.Contains(said, "bug") && st.Cause != CauseLoad {
			t.Errorf("seed %d: %s for %v: %s %s", seed, st.Cause, st.OnlyURLs, en.Headline, en.Why)
		}
		if st.Cause == CauseLasting && (!strings.Contains(en.Why, "used something up") || !strings.Contains(ko.Why, "쓰면 없어지는 것이 바닥")) {
			t.Errorf("seed %d: %s\n%s", seed, en.Why, ko.Why)
		}
	}
	if looked < 10 {
		t.Errorf("only %d of 20 look like a bug, so this tests little", looked)
	}
}

// TestAskingWhileSomebodyComes: three orders were left broken, and they are behind most of the errors.
// One of the others has failed for a lone visitor, too, so nobody knows yet why those give way. The
// answer is then that the orders are why. As long as there are lone visitors to come, though, they
// find out about the others.
func TestAskingWhileSomebodyComes(t *testing.T) {
	good, some, left := strings.Repeat(".", 40), strings.Repeat("..3", 130), "3"+strings.Repeat("4", 60)
	for _, alone := range []string{"3", ".3", "..3", "33........"} {
		in := inTurn(map[string]string{"/*": "...."}, map[string]string{"/*": good, "/a": "...", "/b": "...", "/c": "..."},
			map[string]string{"/*": some, "/a": left, "/b": left, "/c": left}, map[string]string{"/*": alone, "/a": "44", "/b": "4", "/c": "4"}).run()
		if st := Analyze(in).Steps[0]; !st.spoiled || st.Cause != CauseLasting {
			t.Errorf("%s: %s, spoiled %v", alone, st.Cause, st.spoiled)
		}
		q := Questions(in)
		if len(q) != 1 || q[0].Settled() || !slices.ContainsFunc(q[0].sessions, func(session string) bool {
			return slices.ContainsFunc(in.Requests, func(r Request) bool { return r.Session == session && r.Status == 503 })
		}) {
			t.Errorf("%s: nobody asks about the others: %+v", alone, q)
		}
		in.asking = true
		if st := judgeAll(in).steps[0]; st.spoiled {
			t.Errorf("%s: the orders are the answer already", alone)
		}
	}
}

// TestAskingAboutAnotherKindOfError: most orders fail because of the load, and those that were left
// half done say something else ever since. Two of these come again in any case, so that somebody asks.
func TestAskingAboutAnotherKindOfError(t *testing.T) {
	for _, c := range []struct {
		n, status, want int
		whose           string
	}{{12, 409, 2, "half"}, {4, 409, 2, "half"}, {3, 409, 0, ""}, {0, 409, 0, ""}, {160, 409, 2, "half"}, {12, 500, 2, "half"}, {3, 500, 0, ""}, {160, 500, 2, "load"}} {
		w := &stepWork{trouble: broken, limit: 1000}
		for i := range 300 {
			r := Request{Step: "cart", Session: fmt.Sprint("load", i), Visitor: int64(i + 1), Status: 503, Failed: true}
			if i >= 100 && i < 100+c.n {
				r.Status, r.Session = c.status, fmt.Sprint("half", i)
			}
			w.crowd = append(w.crowd, r)
		}
		q := &Question{Step: "cart", rules: Rules{}.withDefaults()}
		q.ask(w, Counts{CrowdBad: 300, CrowdCalls: 300, GaveWay: true})
		unlike, half := w.unlike(), 0
		for _, session := range unlike {
			if !strings.HasPrefix(session, c.whose) || !slices.Contains(q.sessions[:q.least], session) {
				t.Errorf("%d of 300 got a %d: %s should come, and it has to be somebody of the %q", c.n, c.status, session, c.whose)
			}
		}
		if slices.Contains(unlike, "half100") {
			t.Errorf("%d of 300 got a %d: the first of them come, who may all have met the same: %v", c.n, c.status, unlike)
		}
		for _, session := range q.sessions {
			if strings.HasPrefix(session, "half") {
				half++
			}
		}
		if len(unlike) != c.want || c.status == 409 && half != c.want {
			t.Errorf("%d of 300 got a %d: %v come in any case, and %d of them in all", c.n, c.status, unlike, half)
		}
		if len(slices.Compact(slices.Sorted(slices.Values(q.sessions)))) != len(q.sessions) || len(q.sessions) > maxQuestionSessions {
			t.Errorf("%d of 300 got a %d: somebody is asked twice, or too many are: %v", c.n, c.status, q.sessions)
		}
	}
	// A visit may fail twice, and nobody can come again without a name.
	failed := func(r Request) bool { return r.Failed }
	if got := visits([]Request{{Session: "a", Failed: true}, {Session: "a", Failed: true}, {Failed: true}, {Session: "b"}, {Session: "c", Failed: true}}, failed); !slices.Equal(got, []string{"a", "c"}) {
		t.Errorf("the visits are %q", got)
	}
}
