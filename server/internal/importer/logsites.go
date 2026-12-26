package importer

import (
	"cmp"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

const (
	// maxSites bounds how many hosts are told apart: some scanners make up a new one for
	// every request.
	maxSites = 10_000
	// maxCompared is with how many of the biggest sites the others are compared.
	maxCompared = 50
)

var hostRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9_.-]*[a-z0-9])?$`)

// siteName is a host as people know the site: shop.example for www.shop.example:443. It is
// "" when there is none, and for a number: whoever calls a server by that gets one of its
// sites, but the log does not say which.
func siteName(host string) string {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.TrimPrefix(strings.ToLower(strings.TrimSuffix(host, ".")), "www.")
	if !hostRE.MatchString(host) || !strings.ContainsAny(host, "abcdefghijklmnopqrstuvwxyz") {
		return ""
	}
	return host
}

// domainRE matches the name of a site where a log could have anything else as well. The
// last part gives it away: it is a word in shop.example and none in 1.2.3 or TLSv1.3.
var domainRE = regexp.MustCompile(`(?i)^([a-z0-9]([a-z0-9_-]*[a-z0-9])?\.)+([a-z]{2,}|xn--[a-z0-9-]+)(:\d+)?$`)

func isDomain(s string) bool { return strings.IndexByte(s, '.') > 0 && domainRE.MatchString(s) }

// hostIn is the host of a target that is a whole address, as load balancers write it.
func hostIn(target string) string {
	scheme, rest, ok := strings.Cut(target, "://")
	if !ok || strings.ContainsAny(scheme, "/?#") {
		return ""
	}
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		rest = rest[:end]
	}
	return rest
}

// siteOf numbers the sites. 0 are the requests that do not say where they went.
func (c *collector) siteOf(host string) uint16 {
	if host == "" {
		return 0
	}
	at, ok := c.siteAt[host]
	if ok {
		return at
	}
	name := siteName(host)
	if at, ok = c.siteAt[name]; !ok && len(c.sites) < maxSites {
		at = uint16(len(c.sites))
		c.sites = append(c.sites, strings.Clone(name))
		c.siteAt[c.sites[at]] = at
	}
	if len(c.siteAt) < 2*maxSites {
		c.siteAt[strings.Clone(host)] = at
	}
	return at
}

// site is one site of a log, under all the names it goes by.
type site struct {
	names    []uint16       // in collector.sites, the busiest first
	requests int            // by everybody but crawlers
	steps    map[uint32]int // the requests by step
	visitors int
	did      int // the different things that its visitors did, added up
}

// serves reports whether nearly all that another host is asked for is asked for here, too.
// Then it is the same site: the servers behind a balancer, or the customers of a service
// who have a name each. The start page says nothing, every site has one.
func (s *site) serves(other *site, steps []step) bool {
	all, known := 0, 0
	for at, n := range other.steps {
		if steps[at].path == "/" {
			continue
		}
		all += n
		if s.steps[at] > 0 {
			known += n
		}
	}
	return all > 0 && 5*known >= 4*all
}

// visited goes through the requests of everybody but crawlers.
func (c *collector) visited(yield func(hit)) {
	for kind, hits := range c.hits {
		if agentKind(kind) != crawler {
			for _, h := range hits {
				yield(h)
			}
		}
	}
}

// sitesOf finds the different sites of the log, in the order in which they come up.
func (c *collector) sitesOf(steps []step) []*site {
	byName := make([]site, len(c.sites))
	c.visited(func(h hit) {
		s := &byName[h.site]
		if s.steps == nil {
			s.names, s.steps = []uint16{h.site}, map[uint32]int{}
		}
		s.requests++
		s.steps[c.stepOf(h)]++
	})
	byName[0] = site{}
	var busiest []*site
	for i := range byName {
		if byName[i].requests > 0 {
			busiest = append(busiest, &byName[i])
		}
	}
	slices.SortStableFunc(busiest, func(a, b *site) int { return cmp.Compare(b.requests, a.requests) })
	var sites []*site
	at := make([]*site, len(c.sites))
	for _, s := range busiest {
		same := slices.IndexFunc(sites[:min(len(sites), maxCompared)], func(big *site) bool { return big.serves(s, steps) })
		if same < 0 {
			sites = append(sites, s)
			at[s.names[0]] = s
			continue
		}
		big := sites[same]
		big.names = append(big.names, s.names[0])
		big.requests += s.requests
		for step, n := range s.steps {
			big.steps[step] += n
		}
		at[s.names[0]] = big
	}

	type done struct {
		by   *site
		who  uint64
		step uint32
	}
	const came = ^uint32(0)
	seen := map[done]bool{}
	c.visited(func(h hit) {
		s := at[h.site]
		if s == nil || seen[done{s, h.device, c.stepOf(h)}] {
			return
		}
		seen[done{s, h.device, c.stepOf(h)}] = true
		s.did++
		if first := (done{s, h.device, came}); !seen[first] {
			seen[first] = true
			s.visitors++
		}
	})
	slices.SortFunc(sites, func(a, b *site) int { return cmp.Compare(slices.Min(a.names), slices.Min(b.names)) })
	return sites
}

// pickSite leaves the requests to one site in the log. A proxy or a load balancer writes
// into it whatever it passes on, but nobody walks from a shop to the monitoring of its
// servers, and neither would the server that is tested know both.
//
// Without a wish it is the site that people use most: one that has about as many visitors
// as any, and among those the one where they do the most. The requests alone would favor a
// dashboard that asks for news every second, and the visitors alone the start page of an app
// over the API behind it.
//
// What is returned are the sites of the log if there are several, first the one that was
// picked.
func (c *collector) pickSite(want string) ([]scenariofile.Site, error) {
	if len(c.sites) == 1 {
		if want != "" {
			return nil, errNoSites
		}
		return nil, nil
	}
	sites := c.sitesOf(c.steps())
	var picked *site
	if want != "" {
		at, known := c.siteAt[siteName(cmp.Or(hostIn(want), want))]
		i := slices.IndexFunc(sites, func(s *site) bool { return known && slices.Contains(s.names, at) })
		if i < 0 {
			return nil, c.noSuchSite(want, sites)
		}
		picked = sites[i]
	} else {
		most := 0
		for _, s := range sites {
			most = max(most, s.visitors)
		}
		for _, s := range sites {
			if 2*s.visitors >= most && (picked == nil || s.did > picked.did) {
				picked = s
			}
		}
	}
	if picked == nil || len(sites) == 1 {
		return nil, nil
	}

	stays := make([]bool, len(c.sites))
	stays[0] = true
	for _, at := range picked.names {
		stays[at] = true
	}
	for i := range c.pages { // what worked elsewhere need not be there on this site
		c.pages[i].worked, c.pages[i].example = 0, ""
	}
	before := c.usable()
	for kind := range c.hits {
		c.hits[kind] = slices.DeleteFunc(c.hits[kind], func(h hit) bool { return !stays[h.site] })
		for _, h := range c.hits[kind] {
			c.tally(h)
		}
	}
	c.stats.OtherSites = before - c.usable()
	c.stats.Skipped += c.stats.OtherSites

	others := slices.DeleteFunc(sites, func(s *site) bool { return s == picked })
	slices.SortStableFunc(others, func(a, b *site) int { return cmp.Compare(b.requests, a.requests) })
	var out []scenariofile.Site
	for _, s := range append([]*site{picked}, others...) {
		out = append(out, scenariofile.Site{Name: c.sites[s.names[0]], Requests: s.requests})
	}
	return out, nil
}

var errNoSites = domain.Tell(
	"this log does not say which site a request went to",
	"이 로그에는 요청이 어느 사이트로 갔는지 적혀 있지 않아요")

func (c *collector) noSuchSite(want string, sites []*site) error {
	var names []string
	for _, s := range sites[:min(len(sites), 5)] {
		names = append(names, c.sites[s.names[0]])
	}
	return domain.Tell(
		fmt.Sprintf("nobody in this log went to %q. The sites in it: %s", want, strings.Join(names, ", ")),
		fmt.Sprintf("이 로그에는 %q 사이트에 간 사람이 없어요. 로그에 있는 사이트: %s", want, strings.Join(names, ", ")))
}
