package importer

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// step is one endpoint of the journey: a method with a pattern of paths.
type step struct {
	request
	worked   int // how often it was answered without an error, by whoever asked
	requests int // by visitors
	visits   int // visits that came here
	deletes  bool
}

// steps settles which paths are one and the same step.
func (c *collector) steps() []step {
	tree := &branch{}
	for i := range c.pages {
		if p := &c.pages[i]; p.worked > 0 {
			tree.add(p.segs, p.worked, p.method == "GET")
		}
	}
	tree.foldAll("")
	var steps []step
	at := map[request]uint32{}
	for i := range c.pages {
		p := &c.pages[i]
		name := request{p.method, tree.resolve(p.segs)}
		n, known := at[name]
		if !known {
			n = uint32(len(steps))
			steps = append(steps, step{request: name, deletes: load.Deletes(name.method, name.path, "")})
			at[name] = n
		}
		steps[n].worked += p.worked
		p.step = n
	}
	return steps
}

// count fills in how much the visits use each step.
func (c *collector) count(visits [][]hit, steps []step) {
	lastVisit := make([]int, len(steps))
	for v, visit := range visits {
		for _, h := range visit {
			at := c.stepOf(h)
			steps[at].requests++
			if lastVisit[at] != v+1 {
				lastVisit[at] = v + 1
				steps[at].visits++
			}
		}
	}
}

// seldom is the share of visits below which a write gets no place of its own: one
// visit in a thousand.
const seldom = 1000

// chooseSteps returns the steps that go into the graph, by index. The order is by
// how many visits use a step, not by requests: a banner that is reloaded all the
// time is not more important for that.
//
// Up to half of the places go to writes first. Few visitors come to the order, but
// it is what the site is for and what breaks first, and by numbers alone it always
// loses: an app easily has thirty calls that every visit makes. Half, because in some
// APIs everything is a POST, and the pages around it have to stay as well.
func chooseSteps(steps []step, visits, maxNodes int) []uint32 {
	var used []uint32
	for i, s := range steps {
		if s.visits > 0 {
			used = append(used, uint32(i))
		}
	}
	slices.SortFunc(used, func(i, j uint32) int {
		a, b := steps[i], steps[j]
		return cmp.Or(cmp.Compare(b.visits, a.visits), cmp.Compare(b.requests, a.requests),
			cmp.Compare(a.method, b.method), cmp.Compare(a.path, b.path))
	})
	if maxNodes <= 0 || len(used) <= maxNodes {
		return used
	}
	chosen := make([]uint32, 0, maxNodes)
	for _, i := range used {
		// What never worked is no step by now, so this is a write that did.
		if s := steps[i]; s.method != "GET" && s.visits*seldom >= visits && len(chosen) < maxNodes/2 {
			chosen = append(chosen, i)
		}
	}
	for _, i := range used {
		if len(chosen) < maxNodes && !slices.Contains(chosen, i) {
			chosen = append(chosen, i)
		}
	}
	return chosen
}

// The nodes that send nothing: where visits come in, and where they end.
const (
	visitNode = domain.ID("visit")
	exitNode  = domain.ID("exit")
)

// oneWayIn is the share of visits that have to begin at the same step for the graph
// to begin there, instead of at a node of its own that leads to every way in.
const oneWayIn = 0.98

// journey turns visits into the graph that virtual visitors walk. Requests for
// steps that did not make it into the graph are bridged: the step before them leads
// to the step after them.
func (c *collector) journey(visits [][]hit, steps []step, maxNodes, maxInputs int) scenariofile.Scenario {
	chosen := chooseSteps(steps, len(visits), maxNodes)
	c.stats.DroppedEndpoints = -len(chosen)
	for _, s := range steps {
		if s.visits > 0 {
			c.stats.DroppedEndpoints++
		}
	}

	// The ids go by the name of the step, so that they do not change with traffic.
	slices.SortFunc(chosen, func(i, j uint32) int {
		return cmp.Or(cmp.Compare(steps[i].path, steps[j].path), cmp.Compare(steps[i].method, steps[j].method))
	})
	ids := newIDSet()
	idOf := make([]domain.ID, len(steps)) // "" for what is not in the graph
	nodes := map[domain.ID]domain.Node{visitNode: {ID: visitNode}, exitNode: {ID: exitNode}}
	templates := make(map[domain.ID]domain.APITemplate, len(chosen))
	inputs := c.inputs(visits, steps, chosen, maxInputs)
	for _, i := range chosen {
		s := steps[i]
		id := domain.ID(ids.unique(sanitize(strings.ToLower(s.method) + "_" + s.path)))
		template := domain.ID("t_") + id
		idOf[i] = id
		nodes[id] = domain.Node{ID: id, APITemplateID: template, Label: s.method + " " + s.path}
		templates[template] = domain.APITemplate{
			ID: template, Protocol: domain.ProtocolREST, Method: s.method, Path: inputs[i].path, Seen: inputs[i].seen,
		}
	}

	type move struct{ from, to domain.ID }
	moves := map[move]int{}
	entries := map[domain.ID]int{}
	var lengths []int
	for _, visit := range visits {
		from, length := visitNode, 0
		for _, h := range visit {
			to := idOf[c.stepOf(h)]
			if to == "" {
				continue
			}
			if from == visitNode || c.stats.OneClient {
				// Where visits begin cannot be seen when they are mixed up. Any step is as
				// likely as it is popular.
				entries[to]++
			}
			if from != visitNode {
				moves[move{from, to}]++
			}
			from = to
			length++
		}
		if length > 0 {
			moves[move{from, exitNode}]++
			lengths = append(lengths, length)
		}
	}
	start, extra := visitNode, 1
	total := 0
	for _, n := range entries {
		total += n
	}
	for id, n := range entries {
		if float64(n) >= oneWayIn*float64(total) {
			start, extra = id, 0
			delete(nodes, visitNode)
		}
	}
	if start == visitNode {
		for id, n := range entries {
			moves[move{visitNode, id}] = n
		}
	}

	out := map[domain.ID]int{}
	for m, n := range moves {
		out[m.from] += n
	}
	graph := domain.ScenarioGraph{ID: "learned"}
	for m, n := range moves {
		// Four digits keep the file readable. A rare move must not become impossible.
		share := max(math.Round(float64(n)/float64(out[m.from])*1e4)/1e4, 1e-4)
		graph.Edges = append(graph.Edges, domain.Edge{From: m.from, To: m.to, Weight: share})
	}
	slices.SortFunc(graph.Edges, func(a, b domain.Edge) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	shaveOvershoot(graph.Edges)
	// Nodes in the order a visitor meets them, the exit last.
	for _, n := range nodes {
		graph.Nodes = append(graph.Nodes, n)
	}
	slices.SortFunc(graph.Nodes, func(a, b domain.Node) int { return cmp.Compare(a.ID, b.ID) })
	order := graph.Order(start)
	graph.Nodes = graph.Nodes[:0]
	for _, id := range order {
		if id != exitNode {
			graph.Nodes = append(graph.Nodes, nodes[id])
		}
	}
	graph.Nodes = append(graph.Nodes, nodes[exitNode])

	// The graph does not remember what a visitor has done, so some of its visits get
	// longer than any real one. Twice the length of the longest real ones, but for one
	// in a hundred, cuts off next to nothing; their own length would cut off a tenth
	// of the traffic of an app that sends several requests per screen.
	maxSteps := clamp(2*percentileInt(lengths, 0.99), 4, 100)
	if c.stats.OneClient {
		maxSteps = mixedVisitSteps
	}
	return scenariofile.Scenario{Graph: &graph, Templates: templates, Start: string(start), MaxSteps: maxSteps + extra}
}

// mixedVisitSteps bounds a visit when the log does not tell how long visits are.
const mixedVisitSteps = 20

// stepInput is what a step asks for.
type stepInput struct {
	path string
	seen map[string]int
}

const (
	// maxInputLength keeps single paths that fill a page out of the file.
	maxInputLength = 2048
	// maxInputBytes is how much room the paths of all steps have together. The whole
	// journey has to fit into the request that starts a run, and is kept with its result.
	maxInputBytes = 1 << 20
	// fewInputs is what every step may keep, however long its paths are.
	fewInputs = 50
)

// inputs picks the paths that virtual visitors ask for: those that were there, as
// often as they were. That includes what answered with a 5xx: one broken product among
// a thousand is what a test is for. Path has to be one that worked, though.
func (c *collector) inputs(visits [][]hit, steps []step, chosen []uint32, most int) []stepInput {
	type counted struct {
		path  string
		n     int
		works bool
	}
	found := make([]counted, len(c.paths))
	for _, visit := range visits {
		for _, h := range visit {
			if p := &found[h.path]; h.worked() || h.broke() {
				p.n++
				p.works = p.works || h.worked()
			}
		}
	}
	all := make([][]counted, len(steps))
	for i, p := range c.paths {
		if f := found[i]; f.n > 0 && p.text != "" && len(p.text) <= maxInputLength {
			f.path = p.text
			at := c.pages[p.page].step
			all[at] = append(all[at], f)
		}
	}
	out := make([]stepInput, len(steps))
	for i := range c.pages {
		if p := &c.pages[i]; out[p.step].path == "" {
			out[p.step].path = p.example
		}
	}
	for _, i := range chosen {
		slices.SortFunc(all[i], func(a, b counted) int {
			return cmp.Or(cmp.Compare(b.n, a.n), cmp.Compare(a.path, b.path))
		})
	}
	for most > fewInputs {
		size := 0
		for _, i := range chosen {
			for _, p := range all[i][:min(len(all[i]), most)] {
				size += len(p.path)
			}
		}
		if size <= maxInputBytes {
			break
		}
		most = max(fewInputs, most*maxInputBytes/size) // less each time, as size is larger
	}
	for _, i := range chosen {
		paths := all[i]
		if n := slices.IndexFunc(paths, func(p counted) bool { return p.works }); n >= 0 {
			out[i].path = paths[n].path
		}
		// A single path is said by Path already, and only there it can be edited.
		if len(paths) == 0 || len(paths) == 1 && paths[0].works {
			continue
		}
		out[i].seen = map[string]int{}
		for _, p := range paths[:min(len(paths), most)] {
			out[i].seen[p.path] = p.n
		}
	}
	return out
}

// measure finds the traffic of the log itself: how much it was, how much in its
// busiest minute, and how long people stayed.
func (c *collector) measure(visits [][]hit) {
	const second = 1_000_000
	var times, pauses []int64
	stay := int64(0)
	for _, visit := range visits {
		stay += visit[len(visit)-1].at - visit[0].at
		for i, h := range visit {
			times = append(times, h.at)
			if i > 0 {
				pauses = append(pauses, h.at-visit[i-1].at)
			}
		}
	}
	slices.Sort(times)
	first, last := times[0], times[len(times)-1]
	c.stats.From, c.stats.To = time.UnixMicro(first).In(c.zone), time.UnixMicro(last).In(c.zone)

	// A log of a few seconds says little about a whole minute, so its own length
	// counts, but not less than ten seconds: a single request is no load.
	length := max(last-first, 10*second)
	window := min(length, 60*second)
	most, from := 0, 0
	for to, at := range times {
		for at-times[from] >= window {
			from++
		}
		most = max(most, to-from+1)
	}
	c.stats.AverageRPS = digits(float64(len(times))*second/float64(length), 3)
	c.stats.BusiestRPS = digits(float64(most)*second/float64(window), 3)
	if c.stats.OneClient {
		return // the visits are mixed up, so nobody knows how long one lasted
	}
	// The last page of a visit is looked at as well. For how long is not in the log;
	// a typical pause is the best guess.
	pause := int64(10 * second)
	if len(pauses) > 0 {
		slices.Sort(pauses)
		pause = pauses[len(pauses)/2]
	}
	c.stats.VisitSeconds = digits((float64(stay)/float64(len(visits))+float64(pause))/second, 3)
}

// digits rounds to that many significant digits.
func digits(v float64, n int) float64 {
	if v == 0 {
		return 0
	}
	unit := math.Pow(10, float64(n-1)-math.Floor(math.Log10(math.Abs(v))))
	return math.Round(v*unit) / unit
}

// mixedUp reports whether the visits of different people cannot be told apart. That
// is so behind a proxy that does not pass on the visitor's address: most requests
// come from an address that has every browser there is, or that never leaves.
func mixedUp(visits [][]hit) bool {
	const (
		second = 1_000_000
		// So many different user agents at one address are a crowd in any case.
		manyAgents = 20
		// A few are an office, unless none of them ever takes a break.
		someAgents = 5
		// With fewer there may be one visitor who stays for long, which takes more to
		// rule out: somebody who tries out a site of their own is no crowd.
		manyRequests = 100
		noBreak      = 1800 * second
		manyMore     = 300
		perSecond    = 2
		// People who keep a dashboard open all day never leave either, but they have
		// addresses of their own. Proxies are few.
		fewAddrs = 10
	)
	type sender struct {
		agents           map[uint64]bool
		visits, requests int64
		stay             int64 // of all its visits together
	}
	senders := map[uint32]*sender{}
	total := int64(0)
	first, last := visits[0][0].at, int64(0)
	for _, visit := range visits {
		h, n := visit[0], int64(len(visit))
		end := visit[n-1].at
		total += n
		first, last = min(first, h.at), max(last, end)
		if h.who != h.device { // whoever has a name can be told apart
			continue
		}
		s := senders[h.addr]
		if s == nil {
			s = &sender{agents: map[uint64]bool{}}
			senders[h.addr] = s
		}
		s.agents[h.device] = true
		s.visits++
		s.requests += n
		s.stay += end - h.at
	}
	mixed := int64(0)
	for _, s := range senders {
		stay, requests := s.stay/s.visits, s.requests/s.visits
		neverLeaves := len(s.agents) >= someAgents && stay >= min(noBreak, (last-first)*7/10) ||
			requests > manyRequests && stay >= noBreak ||
			requests > manyMore && requests*second > perSecond*stay
		if len(s.agents) >= manyAgents || neverLeaves && len(senders) <= fewAddrs {
			mixed += s.requests
		}
	}
	return 2*mixed >= total
}

// suggestProbe says how far to push: ten times the busiest minute, which is more
// than a site should have to take and still a number its owner can relate to.
func suggestProbe(stats *AccessLogStats) *domain.Probe {
	return &domain.Probe{
		PeakRPS:      min(max(math.Round(10*stats.BusiestRPS), 50), 1000),
		BusiestRPS:   stats.BusiestRPS,
		VisitSeconds: stats.VisitSeconds,
	}
}

// shaveOvershoot subtracts any rounded per-node weight overshoot beyond 1.0
// from that node's largest edge.
func shaveOvershoot(edges []domain.Edge) {
	sums := make(map[domain.ID]float64)
	largest := make(map[domain.ID]int)
	for i, e := range edges {
		sums[e.From] += e.Weight
		if e.Weight > edges[largest[e.From]].Weight || edges[largest[e.From]].From != e.From {
			largest[e.From] = i
		}
	}
	for from, s := range sums {
		if s > 1 {
			edges[largest[from]].Weight = math.Round((edges[largest[from]].Weight-(s-1))*1e4) / 1e4
		}
	}
}

func percentileInt(values []int, p float64) int {
	if len(values) == 0 {
		return 0
	}
	slices.Sort(values)
	return values[clamp(int(math.Ceil(p*float64(len(values))))-1, 0, len(values)-1)]
}

func clamp(v, lo, hi int) int { return max(lo, min(v, hi)) }
