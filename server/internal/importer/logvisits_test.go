package importer

import (
	"fmt"
	"math/rand"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWhoIsWho(t *testing.T) {
	at := func(second int) string {
		return shopOpens.Add(time.Duration(second) * time.Second).Format(time.RFC3339)
	}
	apache := func(second int, addr, user, agent, more string) string {
		return fmt.Sprintf(`%s - %s [%s] "GET /p%d HTTP/1.1" 200 5 "-" "%s"%s`+"\n", addr, user,
			shopOpens.Add(time.Duration(second)*time.Second).Format("02/Jan/2006:15:04:05 -0700"), second, agent, more)
	}
	for name, c := range map[string]struct {
		log  string
		want int
	}{
		"an address and a browser": {apache(0, "198.18.0.1", "-", "Firefox", "") + apache(1, "198.18.0.1", "-", "Safari", "") + apache(2, "198.18.0.2", "-", "Safari", "") +
			apache(3, "198.18.0.2", "-", "Safari", ""), 3},
		"a user who changes the network": {apache(0, "198.18.0.1", "ann", "Safari", "") + apache(1, "198.18.0.2", "ann", "Safari", "") + apache(2, "198.18.0.2", "bob", "Safari", ""), 2},
		"a user who signs in halfway":    {apache(0, "198.18.0.1", "-", "Safari", "") + apache(1, "198.18.0.1", "ann", "Safari", "") + apache(2, "198.18.0.1", "-", "Safari", ""), 1},
		"X-Forwarded-For at the end of an nginx line": {apache(0, "10.0.0.1", "-", "Safari", ` "198.18.0.1"`) + apache(1, "10.0.0.1", "-", "Safari", ` "198.18.0.2, 10.0.0.9"`) +
			apache(2, "10.0.0.2", "-", "Safari", ` "198.18.0.1"`), 2},
		"X-Forwarded-For behind other fields": {apache(0, "10.0.0.1", "-", "Safari", ` 0.012 0.011 "198.18.0.1"`) + apache(1, "10.0.0.1", "-", "Safari", ` 0.012 0.011 "198.18.0.2"`), 2},
		"nothing in X-Forwarded-For":          {apache(0, "198.18.0.1", "-", "Safari", ` "-"`) + apache(1, "198.18.0.2", "-", "Safari", ` "-"`), 2},
		"the server's own address in every line": {apache(0, "198.18.0.1", "-", "Safari", ` "203.0.113.9"`) + apache(1, "198.18.0.2", "-", "Safari", ` "203.0.113.9"`) +
			apache(2, "198.18.0.3", "-", "Safari", ` "203.0.113.9"`) + apache(3, "198.18.0.4", "-", "Safari", ` "203.0.113.9"`) + apache(4, "198.18.0.5", "-", "Safari", ` "203.0.113.9"`), 5},
		"JSON with a session": {
			`{"time":"` + at(0) + `","method":"GET","path":"/a","ip":"198.18.0.1","session_id":"s1"}` + "\n" +
				`{"time":"` + at(1) + `","method":"GET","path":"/b","ip":"198.18.0.2","session_id":"s1"}` + "\n" +
				`{"time":"` + at(2) + `","method":"GET","path":"/b","ip":"198.18.0.2","session_id":"s2"}`, 2},
		"JSON with a forwarded address": {
			`{"time":"` + at(0) + `","method":"GET","path":"/a","remote_addr":"10.0.0.1","x_forwarded_for":"198.18.0.1, 10.0.0.7"}` + "\n" +
				`{"time":"` + at(1) + `","method":"GET","path":"/b","remote_addr":"10.0.0.1","x_forwarded_for":"198.18.0.2"}`, 2},
		"JSON with a port behind the address": {
			`{"time":"` + at(0) + `","method":"GET","path":"/a","remoteAddr":"198.18.0.1:51234"}` + "\n" +
				`{"time":"` + at(1) + `","method":"GET","path":"/b","remoteAddr":"198.18.0.1:51235"}`, 1},
	} {
		if _, stats := learnFrom(t, c.log); stats.Clients != c.want {
			t.Errorf("%s: %d visitors, want %d", name, stats.Clients, c.want)
		}
	}
}

// An id that is new with every request, or one account for the whole office, does
// not tell who is who.
func TestIDsThatNameNobody(t *testing.T) {
	var perRequest, shared strings.Builder
	for i := range 60 {
		row := `{"time":"%s","method":"GET","path":"/a","ip":"198.18.0.%d","ua":"%s","user_id":"%s"}` + "\n"
		at := shopOpens.Add(time.Duration(i) * time.Second).Format(time.RFC3339)
		fmt.Fprintf(&perRequest, row, at, i%6, safari, fmt.Sprintf("req-%d", i))
		fmt.Fprintf(&shared, row, at, i%12, safari, "admin")
	}
	if _, stats := learnFrom(t, perRequest.String()); stats.Clients != 6 {
		t.Errorf("an id for every request: %d visitors, want the 6 addresses", stats.Clients)
	}
	if _, stats := learnFrom(t, shared.String()); stats.Clients != 12 {
		t.Errorf("one account for everybody: %d visitors, want the 12 addresses", stats.Clients)
	}
}

// crowd is a log of many people who walk through a shop at the same time.
func crowd(people int, who func(i int) somebody) string {
	rng := rand.New(rand.NewSource(1))
	shop := &shopLog{}
	for i := range people {
		at := time.Duration(rng.Int63n(int64(time.Hour)))
		for _, path := range []string{"/", "/products/red-hat", "/cart", "/checkout"} {
			shop.entries = append(shop.entries, logEntry{at: at, addr: who(i).addr, agent: who(i).agent, method: "GET", path: path, status: 200, referer: "-"})
			at += time.Duration(5+rng.Intn(60)) * time.Second
		}
	}
	return string(shop.combined())
}

func TestVisitorsBehindOneAddressCannotBeToldApart(t *testing.T) {
	_, stats := learnFrom(t, crowd(600, func(i int) somebody {
		return somebody{fmt.Sprintf("198.18.%d.%d", i/200, i%200), browsers[i%len(browsers)]}
	}))
	if stats.OneClient || stats.VisitSeconds == 0 {
		t.Errorf("addresses of their own: %+v", stats)
	}
	// A proxy that keeps the addresses to itself.
	got, stats := learnFrom(t, crowd(600, func(i int) somebody { return somebody{"10.0.0.1", browsers[i%len(browsers)]} }))
	if !stats.OneClient || stats.VisitSeconds != 0 {
		t.Errorf("one address: oneClient = %v, visitSeconds = %v; want it reported and no length made up", stats.OneClient, stats.VisitSeconds)
	}
	// The same with so few people that each browser there looks like one patient visitor.
	if _, stats := learnFrom(t, crowd(100, func(i int) somebody { return somebody{"10.0.0.1", browsers[i%len(browsers)]} })); !stats.OneClient {
		t.Errorf("a hundred people in an hour behind one address: %+v", stats)
	}
	// Every page is asked for as often as every other. That much is still known.
	for _, to := range []string{"get", "get_products_red_hat", "get_cart", "get_checkout"} {
		if w := got.weight("visit", to); w < 0.24 || w > 0.26 {
			t.Errorf("weight of %s = %v, want a quarter", to, w)
		}
	}
	// One developer who tries things out is one visitor, and that is no problem.
	if _, stats = learnFrom(t, journeyOf(somebody{"127.0.0.1", safari}, 0, "GET /", "GET /cart", "GET /", "GET /checkout")); stats.OneClient {
		t.Error("a single short visit was taken for a crowd")
	}
}

// Requests that a page sends at once arrive in any order. Learned as they come, each
// would lead to all the others.
func TestRequestsSentAtOnceGetOneOrder(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	shop := &shopLog{}
	for i := range 200 {
		who := somebody{fmt.Sprintf("198.18.1.%d", i), safari}
		at := time.Duration(i) * time.Minute
		for _, page := range [][]string{{"/api/me", "/api/items", "/api/banners"}, {"/api/me", "/api/cart", "/api/coupons"}} {
			rng.Shuffle(len(page), func(a, b int) { page[a], page[b] = page[b], page[a] })
			for _, path := range page {
				shop.entries = append(shop.entries, logEntry{at: at, addr: who.addr, agent: who.agent, method: "GET", path: path, status: 200})
			}
			at += 20 * time.Second
		}
		shop.entries = append(shop.entries, logEntry{at: at, addr: who.addr, agent: who.agent, method: "POST", path: "/api/orders", status: 201})
	}
	got, _ := learnFrom(t, string(shop.combined()))
	// /api/me is part of both pages, so it comes first; what a page has for itself is
	// next to what people do there.
	if got.Start != "get_api_me" || got.weight("get_api_coupons", "post_api_orders") != 1 {
		t.Errorf("start = %s, coupons to orders = %v\n%v", got.Start, got.weight("get_api_coupons", "post_api_orders"), got.Graph.Edges)
	}
	if n := len(got.Graph.Edges); n > 8 {
		t.Errorf("%d edges for six requests that always come together:\n%v", n, got.Graph.Edges)
	}
}

func TestRedirectsThatBrowsersFollowAreNoStep(t *testing.T) {
	log := func(status int, method string, wait time.Duration) string {
		who := somebody{"198.18.0.1", safari}
		return combinedLine(logEntry{at: 0, addr: who.addr, agent: who.agent, method: method, path: "/old", status: status}) +
			combinedLine(logEntry{at: wait, addr: who.addr, agent: who.agent, method: "GET", path: "/home", status: 200})
	}
	for _, status := range []int{301, 302, 303, 307, 308} {
		if got, stats := learnFrom(t, log(status, "GET", time.Second)); stats.Requests != 1 || stats.Skipped != 1 || got.Start != "get_home" {
			t.Errorf("%d: %d requests, start = %s; want only the page it leads to", status, stats.Requests, got.Start)
		}
	}
	for name, kept := range map[string]string{
		"nobody followed it at once": log(302, "GET", time.Minute),
		"a form was sent":            log(302, "POST", time.Second),
		"the page has not changed":   log(304, "GET", time.Second),
	} {
		if _, stats := learnFrom(t, kept); stats.Requests != 2 {
			t.Errorf("%s: %d requests, want both", name, stats.Requests)
		}
	}
}

// A piece of a line keeps the whole line in memory. Where nearly every path is new, as
// in a wiki, that would be the whole log.
func TestKeepsNoTextOfTheLog(t *testing.T) {
	const lines, width = 2000, 20_000
	inUse := func() int {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int(m.HeapAlloc)
	}
	referer := strings.Repeat("x", width)
	for name, c := range map[string]struct {
		parser lineParser
		line   string
	}{
		"text": {textParser{}, `198.18.0.1 - ann [03/Mar/2026:08:00:01 +0000] "GET /wiki/%s HTTP/1.1" 200 5 "%s" "%s"`},
		"json": {newJSONParser(), `{"time":"2026-03-03T08:00:01Z","ip":"198.18.0.1","user":"ann","method":"GET","path":"/wiki/%s","status":200,"referer":"%s","agent":"%s"}`},
	} {
		words := namer{rand.New(rand.NewSource(9))}
		collected := newCollector(&AccessLogStats{})
		before := inUse()
		for range lines {
			rec, err := c.parser.parse(fmt.Sprintf(c.line, words.slug(3), referer, safari))
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if err := collected.add(rec); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if grown := inUse() - before; grown > lines*width/10 {
			t.Errorf("%s: %d MB in use after reading %d MB", name, grown>>20, lines*width>>20)
		}
		if n := len(collected.pages); n < lines*9/10 {
			t.Errorf("%s: %d pages, want nearly every line to bring a new one", name, n)
		}
	}
}
