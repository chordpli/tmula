package importer

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// The shop log has a known journey, so what was learned from it can be marked. The
// limits are far from what the learner reaches (0.005) and from what it replaced
// (0.35), so they fail when something breaks and not when a seed is unlucky.
func TestLearnsTheJourneyOfARealisticLog(t *testing.T) {
	for name, change := range map[string]func(*shopLog){
		"everything a log is full of": func(*shopLog) {},
		"redirects to https":          func(s *shopLog) { s.toHTTPS = 0.3 },
		"visitors only":               func(s *shopLog) { s.quiet = true },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			shop := newShopLog()
			change(shop)
			shop.build()
			got, stats := learnFrom(t, string(shop.combined()))
			m, err := judge(got.Scenario, shop.truth)
			if err != nil {
				t.Fatal(err)
			}
			if m.steps != len(shopSteps) || m.junk != 0 || m.split != 0 {
				t.Errorf("%d steps, %d of them junk and %d doubled; want the %d of the shop:\n%s", m.steps, m.junk, m.split, len(shopSteps), labels(got.Scenario))
			}
			if m.moves > 0.03 || m.mix > 0.02 {
				t.Errorf("moves are off by %.3f and the mix by %.3f, want almost nothing", m.moves, m.mix)
			}
			real := float64(shop.truth.requests) / float64(shop.truth.visits)
			if math.Abs(m.perVisit/real-1) > 0.05 {
				t.Errorf("%.2f requests per visit, want %.2f", m.perVisit, real)
			}
			for _, step := range []string{"add", "checkout", "order"} {
				want := float64(shop.truth.reached[step]) / float64(shop.truth.visits)
				if math.Abs(m.reach[step]/want-1) > 0.2 {
					t.Errorf("%.2f%% of the visits reach %s, want %.2f%%", 100*m.reach[step], step, 100*want)
				}
			}
			if want := len(shop.truth.products); m.products != want {
				t.Errorf("%d different products, want all %d", m.products, want)
			}
			if stats.Requests != shop.truth.requests {
				t.Errorf("learned from %d requests, the visitors made %d", stats.Requests, shop.truth.requests)
			}
			if math.Abs(stats.BusiestRPS/shop.truth.busiest-1) > 0.01 {
				t.Errorf("busiest minute %.2f requests per second, want %.2f", stats.BusiestRPS, shop.truth.busiest)
			}
			if got.Probe == nil || got.Probe.PeakRPS != math.Round(10*stats.BusiestRPS) {
				t.Errorf("probe = %+v, want ten times %.2f", got.Probe, stats.BusiestRPS)
			}
			got.Target = "http://svc.test"
			if _, err := scenariofile.Expand(got.Scenario); err != nil {
				t.Error(err)
			}
		})
	}
}

// A server keeps popular products at hand, so visitors who only know those would find it
// faster than it is. Only a file that people read has few of them.
func TestAStepKeepsManyAddresses(t *testing.T) {
	var log strings.Builder
	products := 1200
	for i := range products + 60 { // the first 60 are asked for twice
		at, n := time.Duration(i/4)*time.Minute, i%products
		log.WriteString(journeyOf(somebody{fmt.Sprintf("198.18.%d.%d", i/4/200, i/4%200), safari}, at+time.Duration(i%4)*time.Second,
			fmt.Sprintf("GET /product/%d", 1000+n)))
	}
	for most, want := range map[int]int{0: 1000, 50: 50, 5000: products} {
		sc, _, err := FromAccessLogWithOptions([]byte(log.String()), AccessLogOptions{MaxInputs: most})
		if err != nil {
			t.Fatal(err)
		}
		seen := sc.Templates[learnedNode(t, sc, "get_product_id").APITemplateID].Seen
		if len(seen) != want || seen["/product/1000"] != 2 || seen["/product/1049"] != 2 {
			t.Errorf("at most %d: %d addresses, want %d with the popular ones", most, len(seen), want)
		}
	}
}

// A run starts with a request that holds the whole journey, and an engine takes 4 MiB at
// most. So sites with long addresses, such as titles in Korean, keep fewer of them.
func TestLongAddressesFitIntoARequest(t *testing.T) {
	var log strings.Builder
	title := strings.Repeat("%EA%B0%80", 200) // 1,800 bytes
	const pages, areas = 700, 6
	for i := range pages + 40 { // the first 40 are asked for twice
		visitor := somebody{fmt.Sprintf("198.18.%d.%d", i/200, i%200), safari}
		var asks []string
		for area := range areas {
			asks = append(asks, fmt.Sprintf("GET /area%c/%04d-%s", 'a'+area, i%pages, title))
		}
		log.WriteString(journeyOf(visitor, time.Duration(i)*time.Minute, asks...))
	}
	for most, want := range map[int][2]int{0: {80, 110}, 60: {60, 60}} {
		sc, _, err := FromAccessLogWithOptions([]byte(log.String()), AccessLogOptions{MaxInputs: most})
		if err != nil {
			t.Fatal(err)
		}
		steps := 0
		for _, tmpl := range sc.Templates {
			steps++
			if n := len(tmpl.Seen); n < want[0] || n > want[1] {
				t.Errorf("at most %d: %.12s… keeps %d addresses, want %d to %d", most, tmpl.Path, n, want[0], want[1])
			}
			for i := range 40 {
				if popular := fmt.Sprintf("%s/%04d-%s", tmpl.Path[:6], i, title); tmpl.Seen[popular] != 2 {
					t.Errorf("at most %d: %.12s… is missing, a popular one", most, popular)
				}
			}
		}
		if raw, err := json.Marshal(sc); err != nil || steps != areas || len(raw) > 5<<18 {
			t.Errorf("at most %d: %d steps in %d bytes, %v", most, steps, len(raw), err)
		}
	}
}

// The same log always teaches the same journey, to the last digit: people compare
// scenario files and results.
func TestLearningIsRepeatable(t *testing.T) {
	shop := newShopLog()
	shop.visits = 300
	log := string(shop.build().combined())
	want, wantStats := learnFrom(t, log)
	for range 3 {
		if got, stats := learnFrom(t, log); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(stats, wantStats) {
			t.Fatalf("two different results:\n%v\n%v", got.Graph, want.Graph)
		}
	}
}

func TestStepsHaveReadableNames(t *testing.T) {
	got, _ := learnFrom(t, journeyOf(somebody{"198.18.0.1", safari}, 0, "GET /product/7?color=red", "GET /product/8", "POST /api/v1/cart/items"))
	for id, want := range map[string]string{"get_product_id": "GET /product/{id}", "post_api_v1_cart_items": "POST /api/v1/cart/items", "exit": ""} {
		if n := learnedNode(t, got.Scenario, id); n.Label != want {
			t.Errorf("label of %s = %q, want %q", id, n.Label, want)
		}
	}
	got, _ = learnFrom(t, journeyOf(somebody{"198.18.0.1", safari}, 0, "GET /"))
	if n := got.Graph.Nodes[0]; n.Label != "GET /" {
		t.Errorf("label of the start page = %q", n.Label)
	}
}

func TestEveryWayIn(t *testing.T) {
	visits := func(starts ...string) string {
		var log strings.Builder
		for i, first := range starts {
			log.WriteString(journeyOf(somebody{fmt.Sprintf("198.18.%d.%d", i/200, i%200), safari}, time.Duration(i)*time.Minute, "GET "+first, "GET /cart"))
		}
		return log.String()
	}
	mostly := func(n int, usual, rare string) []string {
		out := many(100, func(int) string { return usual })
		for i := range n {
			out[3*i] = rare
		}
		return out
	}

	got, _ := learnFrom(t, visits(mostly(30, "/", "/sale")...))
	if got.Start != "visit" || got.weight("visit", "get") != 0.7 || got.weight("visit", "get_sale") != 0.3 {
		t.Errorf("start = %s, ways in: / %v, /sale %v; want 0.7 and 0.3", got.Start, got.weight("visit", "get"), got.weight("visit", "get_sale"))
	}
	if n := got.Graph.Nodes[0]; n.ID != "visit" || n.APITemplateID != "" {
		t.Errorf("first node = %+v, want one that sends nothing", n)
	}
	// Passing the way in is a step of the walk, so it must not cost a request.
	single, _ := learnFrom(t, visits(mostly(1, "/", "/sale")...))
	if single.Start != "get" || got.MaxSteps != single.MaxSteps+1 {
		t.Errorf("99 of 100 visits begin at /: start = %s, maxSteps = %d against %d; want /, and one less", single.Start, single.MaxSteps, got.MaxSteps)
	}
	for _, n := range single.Graph.Nodes {
		if n.ID == "visit" {
			t.Error("a way in of its own although there is only one")
		}
	}
	if other, _ := learnFrom(t, visits(mostly(3, "/", "/sale")...)); other.Start != "visit" {
		t.Errorf("97 of 100 visits begin at /: start = %s, want all ways in", other.Start)
	}
}

// Thirty pages that everybody passes must not push out the order that one visitor
// in fifty makes.
func TestTheOrderSurvivesTheCap(t *testing.T) {
	var log strings.Builder
	for i := range 100 {
		requests := []string{"GET /banner", "GET /banner", "GET /banner"}
		for page := range 34 {
			if page < 29 || i%4 == 0 {
				requests = append(requests, fmt.Sprintf("GET /section-%c%c", 'a'+page/26, 'a'+page%26))
			}
		}
		if i%50 == 0 {
			requests = append(requests, "GET /checkout", "POST /orders")
		}
		if i%20 == 0 {
			requests = append(requests, "POST /login 401")
		}
		log.WriteString(journeyOf(somebody{fmt.Sprintf("198.18.0.%d", i), safari}, time.Duration(i)*time.Minute, requests...))
	}
	got, stats := learnFrom(t, log.String())
	if len(got.Templates) != defaultMaxNodes || stats.DroppedEndpoints != 7 {
		t.Errorf("%d steps and %d left out, want 30 and 7", len(got.Templates), stats.DroppedEndpoints)
	}
	if _, ok := got.Templates["t_post_orders"]; !ok {
		t.Errorf("the order is gone:\n%s", labels(got.Scenario))
	}
	if _, ok := got.Templates["t_get_checkout"]; ok {
		t.Error("a page that two visitors saw is still there; only writes have a head start")
	}
	// The way to it leads around the checkout, which was left out.
	if w := got.weight("get_section_bb", "post_orders"); w != 0.02 {
		t.Errorf("weight of the order = %v, want 0.02: %v", w, got.Graph.Edges)
	}
}

func TestWhichStepsAreChosen(t *testing.T) {
	var steps []step
	add := func(n int, method string, visits int) {
		for range n {
			steps = append(steps, step{request: request{method, fmt.Sprintf("/%s/%03d", method, len(steps))}, visits: visits, requests: visits})
		}
	}
	add(20, "GET", 900)
	add(20, "GET", 40)
	add(10, "POST", 50)
	add(10, "PUT", 30)
	add(10, "DELETE", 0)
	count := func(visits, maxNodes int) map[string]int {
		n := map[string]int{}
		for _, i := range chooseSteps(steps, visits, maxNodes) {
			n[fmt.Sprintf("%s used by %d", steps[i].method, steps[i].visits)]++
		}
		return n
	}
	for _, c := range []struct {
		visits, maxNodes int
		want             map[string]int
	}{
		// Half of the places for writes, the most used ones, then the most used of all.
		{1000, 30, map[string]int{"POST used by 50": 10, "PUT used by 30": 5, "GET used by 900": 15}},
		{1000, 50, map[string]int{"POST used by 50": 10, "PUT used by 30": 10, "GET used by 900": 20, "GET used by 40": 10}},
		// One visit in two thousand makes them, so they have to be more popular than a page.
		{100_000, 30, map[string]int{"GET used by 900": 20, "POST used by 50": 10}},
		{1000, -1, map[string]int{"GET used by 900": 20, "GET used by 40": 20, "POST used by 50": 10, "PUT used by 30": 10}},
	} {
		if got := count(c.visits, c.maxNodes); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%d places, %d visits: %v\nwant %v", c.maxNodes, c.visits, got, c.want)
		}
	}
}

func TestStepsAskForWhatVisitorsAskedFor(t *testing.T) {
	who := somebody{"198.18.0.1", safari}
	requests := []string{"GET /items/1", "GET /items/2", "GET /items/2", "GET /items/2", "GET /items/3 404", "GET /items/3 404", "GET /items/3 404", "GET /items/3 404", "GET /about"}
	for range 5 {
		requests = append(requests, "GET /items/4 500")
	}
	for i := range 80 {
		requests = append(requests, fmt.Sprintf("GET /tags/%d", i), fmt.Sprintf("GET /tags/%d", i%10))
	}
	crawler := journeyOf(somebody{"198.18.0.2", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"}, 0, "GET /items/9", "GET /items/9", "GET /items/9", "GET /items/9")
	got, _ := learnFrom(t, journeyOf(who, 0, requests...)+crawler)
	items := got.Templates["t_get_items_id"]
	// What answers with a 404 is not there. What answers with a 500 is there and broken,
	// and a test that never asks for it would never find it.
	if items.Path != "/items/2" || !reflect.DeepEqual(items.Seen, map[string]int{"/items/1": 1, "/items/2": 3, "/items/4": 5}) {
		t.Errorf("items = %q %v, want what was there as often as it was asked for, and the most popular one that works in front", items.Path, items.Seen)
	}
	// The step has one address. It is in Path, and only there: what Seen says wins at
	// run time, so an edited Path would have no effect.
	if about := got.Templates["t_get_about"]; about.Path != "/about" || about.Seen != nil {
		t.Errorf("about = %q %v, want only the path", about.Path, about.Seen)
	}
	tags := got.Templates["t_get_tags_id"]
	if len(tags.Seen) != 80 || tags.Seen["/tags/3"] != 9 {
		t.Errorf("%d tags, /tags/3 %d times; want 80, that one 9 times", len(tags.Seen), tags.Seen["/tags/3"])
	}
}

// A step that is broken for everybody would stop every visit, so it is no step. One
// that only the visitors saw broken is: there is an address that works.
func TestStepsThatAreBroken(t *testing.T) {
	visitor := somebody{"198.18.0.1", safari}
	crawler := somebody{"198.18.0.2", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"}
	got, stats := learnFrom(t, journeyOf(visitor, 0, "GET /", "GET /reports/1 500", "GET /reports/2 502", "GET /reports/1 500", "GET /items/4 500", "GET /items/4 500", "GET /bye")+
		journeyOf(crawler, 0, "GET /items/9", "GET /items/9", "GET /items/9", "GET /items/9"))
	if len(got.Templates) != 3 || stats.NeverWorked != 3 {
		t.Errorf("%d requests never worked, steps:\n%s\nwant /, an item and /bye, and the reports counted", stats.NeverWorked, labels(got.Scenario))
	}
	if got.weight("get", "get_items_id") != 1 {
		t.Errorf("moves = %v, want the way around the reports", got.Graph.Edges)
	}
	if items := got.Templates["t_get_items_id"]; items.Path != "/items/9" || !reflect.DeepEqual(items.Seen, map[string]int{"/items/4": 2}) {
		t.Errorf("items = %q %v, want the one that works as an example and the one that visitors opened", items.Path, items.Seen)
	}
}

// A log that puts something new into every query must not fill the memory; what is
// popular survives.
func TestRarePathsAreForgotten(t *testing.T) {
	c := newCollector(&AccessLogStats{})
	c.room = 1 << 20
	at := shopOpens
	for i := range 20_000 {
		target := fmt.Sprintf("/search?q=%d", i)
		if i%10 == 0 {
			target = "/search?q=popular"
		}
		if err := c.add(logRecord{at: at, method: "GET", target: target, status: 200, addr: "198.18.0.1", agent: safari}); err != nil {
			t.Fatal(err)
		}
	}
	if c.held > c.room || len(c.known) > c.room/130 {
		t.Errorf("%d paths take %d bytes, want at most %d", len(c.known), c.held, c.room)
	}
	if popular := c.paths[c.known[request{"GET", "/search?q=popular"}].at]; popular.text != "/search?q=popular" || popular.found != 2000 {
		t.Errorf("the popular path = %+v, want it to have survived", popular)
	}
	texts := 0
	for _, p := range c.paths {
		if p.text != "" {
			texts++
		}
	}
	if texts != len(c.known) {
		t.Errorf("the text of %d paths is still there, want that of the %d not forgotten", texts, len(c.known))
	}
}

func TestTheTrafficOfTheLog(t *testing.T) {
	// One request per second for a minute, over the turn of a clock minute, and few
	// before and after.
	shop := &shopLog{}
	add := func(at time.Duration, visitor int) {
		shop.entries = append(shop.entries, logEntry{at: at, addr: fmt.Sprintf("198.18.0.%d", visitor), agent: safari, method: "GET", path: "/a", status: 200})
	}
	add(0, 1)
	for i := range 60 {
		add(10*time.Minute+30*time.Second+time.Duration(i)*time.Second, 2+i%6)
	}
	add(30*time.Minute, 9)
	add(30*time.Minute+100*time.Second, 9)
	add(time.Hour, 1)
	got, stats := learnFrom(t, string(shop.combined()))
	if stats.BusiestRPS != 1 || stats.AverageRPS != 0.0178 {
		t.Errorf("busiest = %v, average = %v; want 1 and 64 requests in an hour", stats.BusiestRPS, stats.AverageRPS)
	}
	if !stats.From.Equal(shopOpens) || !stats.To.Equal(shopOpens.Add(time.Hour)) {
		t.Errorf("from %v to %v, want the first and the last request", stats.From, stats.To)
	}
	// Six visitors stay for 54 seconds, one for 100, and one comes twice for a single
	// page. Everybody looks at the last page as well, for a typical pause of 6 seconds.
	if want := digits((6*54.0+100)/9+6, 3); stats.VisitSeconds != want {
		t.Errorf("a visit lasts %v seconds, want %v", stats.VisitSeconds, want)
	}
	if want := (domain.Probe{PeakRPS: 50, BusiestRPS: 1, VisitSeconds: stats.VisitSeconds}); *got.Probe != want {
		t.Errorf("probe = %+v, want %+v", *got.Probe, want)
	}

	// A log of three seconds is counted as ten, and nobody knows how long a visit of
	// one page lasts.
	_, stats = learnFrom(t, journeyOf(somebody{"198.18.0.1", safari}, 0, "GET /a")+journeyOf(somebody{"198.18.0.2", safari}, 3*time.Second, "GET /a"))
	if stats.BusiestRPS != 0.2 || stats.VisitSeconds != 10 {
		t.Errorf("busiest = %v, visit = %v s; want 0.2 and 10", stats.BusiestRPS, stats.VisitSeconds)
	}
}

func TestHowFarToPush(t *testing.T) {
	for busiest, want := range map[float64]float64{0.1: 50, 5.4: 54, 12.34: 123, 19.2: 192, 99.4: 994, 250: 1000} {
		if got := suggestProbe(&AccessLogStats{BusiestRPS: busiest}).PeakRPS; got != want {
			t.Errorf("busiest minute %v: push to %v, want %v", busiest, got, want)
		}
	}
}
