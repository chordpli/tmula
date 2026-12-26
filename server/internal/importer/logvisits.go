package importer

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

// hit is one request, kept as small as possible: there are up to two million.
type hit struct {
	at     int64  // unix time in microseconds
	device uint64 // address and user agent
	who    uint64 // the visitor; until that is settled, the id the log names, or 0
	addr   uint32
	path   uint32 // in collector.paths
	order  uint32 // position in the log, for requests of the same moment
	status uint16 // 0 when the log does not say
	site   uint16 // in collector.sites
}

func (h hit) worked() bool { return h.status < 400 }

// broke reports a 5xx: something is there, and it is broken. A 4xx says that it is not
// there, or not for whoever asked.
func (h hit) broke() bool { return h.status >= 500 }

// request names what is asked for. The path is one that was seen, or a pattern.
type request struct{ method, path string }

// page is a path in which everything that is certainly a value was replaced.
type page struct {
	method  string
	segs    []string
	worked  int    // how often it was answered without an error, by whoever asked
	example string // a path that was
	step    uint32
}

// seenPath is a path that visitors may ask for, query included.
type seenPath struct {
	text  string // "" once it is forgotten
	page  uint32
	found uint32 // how often it was there: it worked, or it broke
}

// knownPath spares looking at the same path a million times.
type knownPath struct {
	kind pathKind
	at   uint32 // in collector.paths; 0 for what no visitor asks for
}

// seenAgent spares looking at the same user agent a million times.
type seenAgent struct {
	kind    agentKind
	browser bool
	hash    uint64
}

// maxHeld bounds the memory for paths. Beyond it the rare ones are forgotten: an
// app that puts something new into every query would otherwise fill the memory with
// paths that nobody asks for twice.
const maxHeld = 64 << 20 // bytes

// collector keeps what the learner needs to know about each request.
type collector struct {
	stats  *AccessLogStats
	hits   [agentKinds][]hit
	pages  []page
	pageAt map[request]uint32 // by pattern
	paths  []seenPath         // the first one stands for everything that is no page
	known  map[request]knownPath
	held   int               // bytes in known
	room   int               // for known; maxHeld, but in tests
	sites  []string          // the first one stands for requests that do not say where they went
	siteAt map[string]uint16 // by the names that the log has for them
	agents map[string]seenAgent
	probes map[uint64]int // requests that only scanners make, by device and by address
	zone   *time.Location
	// sameVia is set when the forwarded address says nothing about the visitor.
	sameVia bool
}

func newCollector(stats *AccessLogStats) *collector {
	return &collector{
		stats:  stats,
		pageAt: map[request]uint32{},
		paths:  []seenPath{{}},
		known:  map[request]knownPath{},
		agents: map[string]seenAgent{},
		probes: map[uint64]int{},
		room:   maxHeld,
		sites:  []string{""},
		siteAt: map[string]uint16{"": 0},
	}
}

// checkVia looks at the beginning of a log for a forwarded address that is the same
// for everybody. It is then not the visitor's but, say, the host name of a server
// that is reached by its address, and would make one visitor of all.
func (c *collector) checkVia(head []byte, parser lineParser) {
	const enough = 5
	addrs, vias := map[string]bool{}, map[string]bool{}
	for line := range bytes.Lines(head) {
		rec, err := parser.parse(strings.TrimSpace(string(line)))
		if err == nil && rec.via != "" {
			addrs[rec.addr], vias[rec.via] = true, true
		}
		if len(vias) > 1 {
			return
		}
	}
	c.sameVia = len(vias) == 1 && len(addrs) >= enough
}

// usable is how many requests may be learned from.
func (c *collector) usable() int {
	n := 0
	for _, hits := range c.hits {
		n += len(hits)
	}
	return n
}

// stepOf is the step a request belongs to, once steps has settled them.
func (c *collector) stepOf(h hit) uint32 { return c.pages[c.paths[h.path].page].step }

// add takes in one request. What is left out by design is counted; an error means
// that the record makes no sense.
func (c *collector) add(rec logRecord) error {
	agent := c.agent(rec.agent)
	// What is kept must not be a piece of a line, which would stay in memory with it.
	method := ""
	for _, m := range [...]string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		if m == rec.method {
			method = m
		}
	}
	if method == "" { // a browser's OPTIONS, a monitor's HEAD
		c.stats.Skipped++
		if agent.kind != person {
			c.stats.Bots++
		}
		return nil
	}
	target, queryAt, ok := cleanTarget(withoutPeople(rec.target))
	if !ok {
		path := excerpt(rec.target, 40)
		return domain.Tell(fmt.Sprintf("the path %q does not begin with a slash", path), fmt.Sprintf("경로 %q 부분이 /로 시작하지 않아요", path))
	}

	leaveOut := func(kind *int) error {
		*kind++
		c.stats.Skipped++
		return nil
	}
	known := c.path(method, target, queryAt)
	from := rec.addr
	if rec.via != "" && !c.sameVia {
		from = rec.via
	}
	device, addr := hashOf(agent.hash, from), uint32(hashOf(hashSeed, from))
	switch kind := known.kind; {
	case kind == assetPath:
		return leaveOut(&c.stats.Assets)
	case kind == checkPath, kind == mixedPath && !agent.browser:
		return leaveOut(&c.stats.Checks)
	case kind == probePath:
		c.probes[device]++
		c.probes[uint64(addr)]++
		return leaveOut(&c.stats.Bots)
	case kind == oncePath:
		c.stats.Skipped++
		return nil
	}

	h := hit{at: rec.at.UnixMicro(), device: device, addr: addr, path: known.at, order: uint32(c.usable()), status: uint16(rec.status),
		site: c.siteOf(cmp.Or(hostIn(rec.target), rec.host))}
	if named(rec.user) {
		h.who = hashOf(hashSeed+1, rec.user)
	}
	if h.worked() || h.broke() {
		c.paths[known.at].found++
	}
	c.tally(h)
	if c.zone == nil {
		c.zone = rec.at.Location()
	}
	c.hits[agent.kind] = append(c.hits[agent.kind], h)
	return nil
}

// tally remembers what worked.
func (c *collector) tally(h hit) {
	if !h.worked() {
		return
	}
	path := &c.paths[h.path]
	p := &c.pages[path.page]
	if p.worked++; p.example == "" {
		p.example = path.text
	}
}

func (c *collector) agent(name string) seenAgent {
	a, ok := c.agents[name]
	if !ok {
		a = seenAgent{kind: kindOfAgent(name), hash: hashOf(hashSeed, name)}
		a.browser = a.kind == person && strings.HasPrefix(name, "Mozilla/")
		if len(c.agents) >= 20000 { // only a cache, and most logs have a few hundred
			clear(c.agents)
		}
		c.agents[strings.Clone(name)] = a
	}
	return a
}

// path looks up what is known about a path, or finds it out.
func (c *collector) path(method, target string, queryAt int) knownPath {
	if known, ok := c.known[request{method, target}]; ok {
		return known
	}
	target = strings.Clone(target) // or the whole line stays in memory
	known := knownPath{kind: kindOfPath(target[:queryAt])}
	if known.kind == pagePath || known.kind == mixedPath {
		segs, once := shapeOf(target[:queryAt])
		if once {
			known.kind = oncePath
		} else {
			key := request{method, "/" + strings.Join(segs, "/")}
			at, ok := c.pageAt[key]
			if !ok {
				at = uint32(len(c.pages))
				c.pages = append(c.pages, page{method: method, segs: segs})
				c.pageAt[key] = at
			}
			known.at = uint32(len(c.paths))
			c.paths = append(c.paths, seenPath{text: target, page: at})
		}
	}
	if c.held += sizeOf(target); c.held > c.room {
		c.forget()
	}
	c.known[request{method, target}] = known
	return known
}

// sizeOf is about what a path takes with everything around it.
func sizeOf(target string) int { return len(target) + 130 }

// forget drops the paths that were found least often, until half of the room is
// free. The popular ones survive this, and only they are wanted in the end.
func (c *collector) forget() {
	for rare := uint32(1); c.held > c.room/2; rare *= 2 {
		for key, known := range c.known {
			if path := &c.paths[known.at]; path.found <= rare {
				path.text = ""
				delete(c.known, key)
				c.held -= sizeOf(key.path)
			}
		}
	}
}

// named reports whether the user field of a log names somebody.
func named(user string) bool {
	switch strings.ToLower(strings.Trim(user, `"`)) {
	case "", "-", "0", "null", "nil", "none", "undefined", "unknown", "anonymous", "guest", "false":
		return false
	}
	return true
}

const hashSeed = 14695981039346656037

// hashOf is FNV-1a. It gives a visitor the same number every time, so the same log
// always teaches the same journey.
func hashOf(seed uint64, s string) uint64 {
	for i := 0; i < len(s); i++ {
		seed = (seed ^ uint64(s[i])) * 1099511628211
	}
	return seed
}

// visits settles whose requests count, who sent which, and where one visit ends and
// the next begins. The requests of a visit are in the order they were made.
func (c *collector) visits(steps []step, gap time.Duration) [][]hit {
	hits := c.choose(steps)
	c.nameVisitors(hits, gap.Microseconds())
	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.who, b.who), cmp.Compare(a.at, b.at), cmp.Compare(a.order, b.order))
	})
	hits = c.withoutHops(hits)
	c.stats.Requests = len(hits)

	var visits [][]hit
	first := 0
	for i := range hits {
		newcomer := i == 0 || hits[i].who != hits[i-1].who
		if newcomer {
			c.stats.Clients++
		}
		if i > 0 && (newcomer || hits[i].at-hits[i-1].at > gap.Microseconds()) {
			visits = append(visits, hits[first:i])
			first = i
		}
	}
	if len(hits) > 0 {
		visits = append(visits, hits[first:])
	}
	c.stats.Sessions = len(visits)
	return visits
}

// choose leaves out scanners and robots, steps that never worked, and what deletes
// something. Scripts are robots too, unless they are nearly all there is: then this is
// the log of an API, and they are its visitors.
func (c *collector) choose(steps []step) []hit {
	const manyProbes = 3
	all := c.usable()
	total := map[uint64]int{} // requests of everybody who also sent a probe
	for _, hits := range c.hits {
		for _, h := range hits {
			for _, from := range [2]uint64{h.device, uint64(h.addr)} {
				if c.probes[from] > 0 {
					total[from]++
				}
			}
		}
	}
	scans := func(h hit) bool {
		byDevice, byAddr := c.probes[h.device], c.probes[uint64(h.addr)]
		// Colleagues behind the address of a scanner are no scanners, so an address
		// only counts when it does little else.
		return byDevice >= manyProbes || byDevice > 0 && byDevice >= total[h.device] ||
			byAddr >= manyProbes && byAddr >= total[uint64(h.addr)]
	}
	// Deleting is left out because a test must not do it unasked. It could not even: what
	// the log deleted is not there on another server.
	inJourney := func(h hit) bool {
		s := steps[c.stepOf(h)]
		return s.worked > 0 && !s.deletes
	}
	var useful [agentKinds]int
	for kind := range c.hits {
		c.hits[kind] = slices.DeleteFunc(c.hits[kind], scans)
		for _, h := range c.hits[kind] {
			if inJourney(h) {
				useful[kind]++
			}
		}
	}

	people, scripts := useful[person], useful[script]
	keepScripts := people < scripts && people < 10+scripts/20
	keepCrawlers := people+scripts == 0
	c.stats.BotsKept = keepScripts || keepCrawlers
	hits := c.hits[person]
	if keepScripts {
		hits = append(hits, c.hits[script]...)
	}
	if keepCrawlers {
		hits = append(hits, c.hits[crawler]...)
	}
	if c.stats.BotsKept { // back into the order of the log
		slices.SortFunc(hits, func(a, b hit) int { return cmp.Compare(a.order, b.order) })
	}
	c.hits = [agentKinds][]hit{}
	c.stats.Bots += all - len(hits)

	c.stats.Failing = c.failing(hits, steps)
	deleting := map[string]int{}
	hits = slices.DeleteFunc(hits, func(h hit) bool {
		if inJourney(h) {
			return false
		}
		if s := steps[c.stepOf(h)]; s.worked == 0 {
			c.stats.NeverWorked++
		} else {
			c.stats.Deletes++
			deleting[s.method+" "+s.path]++
		}
		return true
	})
	c.stats.Deleting = slices.SortedFunc(maps.Keys(deleting), func(a, b string) int {
		return cmp.Or(cmp.Compare(deleting[b], deleting[a]), cmp.Compare(a, b))
	})
	c.stats.Skipped += all - len(hits)
	return hits
}

// nameVisitors tells who sent each request: whoever the log names, else the device.
// Somebody who signs in halfway is one visitor all the same, so what a device sent
// before and after goes to the name nearest in time.
func (c *collector) nameVisitors(hits []hit, gap int64) {
	if !namesPeople(hits) {
		for i := range hits {
			hits[i].who = hits[i].device
		}
		return
	}
	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.device, b.device), cmp.Compare(a.at, b.at), cmp.Compare(a.order, b.order))
	})
	for from := 0; from < len(hits); {
		to := from + 1
		for to < len(hits) && hits[to].device == hits[from].device && hits[to].at-hits[to-1].at <= gap {
			to++
		}
		who := hits[from].device
		if i := slices.IndexFunc(hits[from:to], func(h hit) bool { return h.who != 0 }); i >= 0 {
			who = hits[from+i].who
		}
		for i := from; i < to; i++ {
			if hits[i].who != 0 {
				who = hits[i].who
			}
			hits[i].who = who
		}
		from = to
	}
}

// namesPeople reports whether the ids in a log tell people apart, and removes those
// that do not: the one account a whole team signs in with.
func namesPeople(hits []hit) bool {
	count := map[uint64]int{}
	named := 0
	for _, h := range hits {
		if h.who != 0 {
			count[h.who]++
			named++
		}
	}
	if named == 0 {
		return false
	}
	devices := map[uint64]bool{}
	for _, h := range hits {
		if h.who != 0 {
			devices[h.device] = true
		}
	}
	// An id that is new with every request names the request.
	if named >= 20 && 10*len(count) > 8*named && len(count) > 2*len(devices) {
		return false
	}
	for id, n := range count {
		if 2*n < named {
			continue
		}
		clear(devices)
		for _, h := range hits {
			if h.who == id {
				devices[h.device] = true
			}
		}
		if len(devices) < 10 {
			continue
		}
		for i := range hits {
			if hits[i].who == id {
				hits[i].who = 0
			}
		}
	}
	return true
}

// withoutHops leaves out redirects that a browser followed at once, from http to
// https for example. The page behind it is what was visited; asking for both would
// open it twice, because the client that plays the journey follows redirects too.
func (c *collector) withoutHops(hits []hit) []hit {
	const atOnce = 2_000_000 // microseconds
	redirects := func(h hit) bool {
		return isRedirect(int(h.status)) && c.pages[c.paths[h.path].page].method == "GET"
	}
	kept := hits[:0]
	for i, h := range hits {
		if i+1 < len(hits) && hits[i+1].who == h.who && hits[i+1].at-h.at <= atOnce && redirects(h) {
			c.stats.Skipped++
			continue
		}
		kept = append(kept, h)
	}
	return kept
}

// isRedirect reports whether an answer sends the client on. A 304 says that it has the page
// already.
func isRedirect(status int) bool {
	switch status {
	case 301, 302, 303, 307, 308:
		return true
	}
	return false
}

// settleBursts gives the requests that a page sends all at once the same order in
// every visit. Which of them arrives first is chance, and in a graph learned from
// chance each leads to all the others.
//
// The most popular come first. These are the ones every page sends, like "who am
// I", after which a graph cannot tell any more which page it is on. What is sent by
// one page only then stands last, right before what a visitor does on that page: an
// order follows the cart and not just any page.
func (c *collector) settleBursts(visits [][]hit, steps []step) {
	const atOnce = 100_000 // microseconds; in a log that counts seconds, the same second
	var clock []int64
	for _, visit := range visits {
		for from, to := 0, 0; from < len(visit); from = to {
			// What is written in between stays where it is: it matters whether the cart was
			// opened before or after something was put into it.
			for to = from + 1; to < len(visit) && visit[to].at-visit[to-1].at <= atOnce &&
				steps[c.stepOf(visit[to-1])].method == "GET" && steps[c.stepOf(visit[to])].method == "GET"; to++ {
			}
			burst := visit[from:to]
			if len(burst) == 1 {
				continue
			}
			clock = clock[:0]
			for _, h := range burst {
				clock = append(clock, h.at)
			}
			slices.SortStableFunc(burst, func(a, b hit) int {
				i, j := c.stepOf(a), c.stepOf(b)
				return cmp.Or(cmp.Compare(steps[j].requests, steps[i].requests), cmp.Compare(i, j))
			})
			for i := range burst {
				burst[i].at = clock[i]
			}
		}
	}
}
