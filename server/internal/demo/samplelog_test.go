package demo

import (
	"bytes"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// The sample log is made up, not recorded: nobody's traffic belongs in a public
// repository. This file is the generator. After a change here, write both copies
// again with
//
//	go test ./internal/demo -run TestAccessLogIsGenerated -update
var update = flag.Bool("update", false, "write the sample access log again")

// logCopies are the example people read and the copy that is built into tmula.
var logCopies = []string{"../../../examples/imports/shop-access.log", "shop-access.log"}

func TestAccessLogIsGenerated(t *testing.T) {
	want := sampleLog()
	if *update {
		for _, path := range logCopies {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	if !bytes.Equal(AccessLog, want) {
		t.Error("shop-access.log is not what the generator writes; edit the generator, then run this test with -update")
	}
}

const (
	logSeed = 11
	// quietVisits are spread over the whole morning, rushVisits arrive within
	// rushLasts when the newsletter goes out. The rush is the busiest minute that
	// everything tmula says about load is compared with.
	quietVisits = 250
	rushVisits  = 160
	logLasts    = 3 * time.Hour
	rushStarts  = 94 * time.Minute
	rushLasts   = 80 * time.Second
	// brokeAfter is when somebody edited BrokenProduct. Until then its page worked,
	// so the log knows it as a page people really open.
	brokeAfter = 110 * time.Minute
)

var logStart = time.Date(2026, time.June, 10, 9, 0, 0, 0, time.UTC)

// shopJourney is how people move: from a page to the next one, "" to leave. The
// first entry is where visits start.
var shopJourney = map[string][]choice{
	"":         {{"browse", 62}, {"search", 16}, {"product", 14}, {"category", 8}},
	"browse":   {{"category", 44}, {"search", 36}, {"product", 12}, {"", 8}},
	"search":   {{"product", 78}, {"search", 9}, {"", 13}},
	"category": {{"product", 82}, {"search", 7}, {"", 11}},
	"product":  {{"cart", 46}, {"product", 20}, {"category", 10}, {"", 24}},
	"cart":     {{"checkout", 80}, {"category", 6}, {"", 14}},
	"checkout": {{"", 1}},
}

type choice struct {
	to     string
	weight int
}

func pick(rng *rand.Rand, from []choice) string {
	total := 0
	for _, c := range from {
		total += c.weight
	}
	x := rng.Intn(total)
	for _, c := range from {
		if x -= c.weight; x < 0 {
			return c.to
		}
	}
	panic("unreachable")
}

var (
	shopSearches = []string{
		"rain+jacket", "sneakers", "wool+socks", "backpack+30l", "white+shirt", "running+shoes", "gift+card",
		"scarf", "black+boots", "swim+shorts", "kids+raincoat", "leather+belt", "winter+hat", "yoga+mat",
		"trail+shoes+42", "linen+trousers", "tote+bag", "sunglasses", "denim+jacket", "merino+sweater",
		"umbrella", "hiking+socks", "sandals", "laptop+sleeve", "green+hoodie", "card+holder", "flip+flops",
	}
	shopCategories = []string{"shoes", "bags", "jackets", "shirts", "accessories", "sale"}
	shopAgents     = []string{
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1",
		"Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/137.0.0.0 Mobile Safari/537.36",
		"Mozilla/5.0 (Linux; Android 14; SM-S921B) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/27.0 Chrome/125.0.0.0 Mobile Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/137.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/137.0.0.0 Safari/537.36 Edg/137.0.0.0",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:139.0) Gecko/20100101 Firefox/139.0",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Safari/605.1.15",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/137.0.0.0 Safari/537.36",
	}
)

// sampleLog writes the morning in the combined format of nginx and Apache.
func sampleLog() []byte {
	g := &logWriter{rng: rand.New(rand.NewSource(logSeed))}
	g.stockShelves()
	for i := 0; i < quietVisits; i++ {
		g.visit(time.Duration(g.rng.Int63n(int64(logLasts))), g.visitor(i))
	}
	for i := 0; i < rushVisits; i++ {
		g.visit(rushStarts+time.Duration(g.rng.Int63n(int64(rushLasts))), g.visitor(quietVisits+i))
	}
	g.robots()
	return g.bytes()
}

type logWriter struct {
	rng      *rand.Rand
	products []choice
	carts    int
	lines    []logLine
}

type logLine struct {
	at   time.Duration
	text string
}

// stockShelves makes up the products, a few of them far more popular than the
// rest.
func (g *logWriter) stockShelves() {
	seen := map[string]bool{BrokenProduct: true}
	for rank := 1; len(g.products) < 70; rank++ {
		id := BrokenProduct
		if rank != 9 {
			for id = ""; id == "" || seen[id]; {
				id = fmt.Sprint(1001 + g.rng.Intn(900))
			}
			seen[id] = true
		}
		g.products = append(g.products, choice{id, 1000 / (rank + 6)})
	}
}

type visitor struct{ addr, agent string }

// visitor makes up who is behind the n-th visit. The addresses come from the
// ranges reserved for documentation, so they belong to nobody.
func (g *logWriter) visitor(n int) visitor {
	agent := shopAgents[g.rng.Intn(len(shopAgents))]
	switch {
	case n%23 == 0:
		return visitor{"203.0.113.10", agent} // an office: several people behind one address
	case n%7 == 0:
		return visitor{fmt.Sprintf("2001:db8:%x:%x::%x", g.rng.Intn(1<<16), g.rng.Intn(1<<16), 1+g.rng.Intn(1<<12)), agent}
	}
	return visitor{fmt.Sprintf("%s.%d", []string{"192.0.2", "198.51.100"}[n%2], 1+(n/2)%250), agent}
}

// visit lets one person walk through the shop.
func (g *logWriter) visit(at time.Duration, who visitor) {
	referer := []string{"-", "https://www.google.com/", "https://news.shop.example/june"}[g.rng.Intn(3)]
	for page := pick(g.rng, shopJourney[""]); page != ""; page = pick(g.rng, shopJourney[page]) {
		if at >= logLasts {
			return
		}
		method, path, status, size := g.page(page, at)
		g.add(at, who, method, path, status, size, referer)
		if page == "browse" && g.rng.Intn(5) == 0 {
			// Most assets come from the browser cache or a CDN and never show up here.
			for _, asset := range []string{"/static/app.css", "/static/app.js"} {
				g.add(at+time.Second, who, "GET", asset, []int{200, 304}[g.rng.Intn(2)], 18200, "https://shop.example"+path)
			}
		}
		referer = "https://shop.example" + path
		// Pauses are short most of the time and long now and then.
		pause := 1.5 + 5*g.rng.ExpFloat64()
		at += time.Duration(min(pause, 45) * float64(time.Second))
	}
}

func (g *logWriter) page(page string, at time.Duration) (method, path string, status, size int) {
	switch page {
	case "browse":
		return "GET", "/browse", 200, 18432
	case "search":
		return "GET", "/search?q=" + shopSearches[g.rng.Intn(len(shopSearches))], 200, 6000 + g.rng.Intn(4000)
	case "category":
		return "GET", "/category?name=" + shopCategories[g.rng.Intn(len(shopCategories))], 200, 9000 + g.rng.Intn(3000)
	case "product":
		if g.rng.Intn(60) == 0 {
			return "GET", "/product/997", 404, 312 // discontinued, but still linked somewhere
		}
		id := pick(g.rng, g.products)
		if id == BrokenProduct && at > brokeAfter {
			return "GET", "/product/" + id, 500, 187
		}
		return "GET", "/product/" + id, 200, 7000 + g.rng.Intn(2500)
	case "cart":
		if g.carts++; g.carts%CartServers == 0 {
			return "POST", "/cart", 500, 143
		}
		return "POST", "/cart", 200, 96
	default:
		return "POST", "/checkout", 200, 214
	}
}

// robots adds everything that is in every real log and is no visitor: a crawler,
// a health checker and somebody looking for a WordPress to break into.
func (g *logWriter) robots() {
	crawler := visitor{"192.0.2.254", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"}
	for at := 2 * time.Minute; at < logLasts; at += time.Duration(100+g.rng.Intn(140)) * time.Second {
		_, path, status, size := g.page([]string{"product", "product", "category"}[g.rng.Intn(3)], at)
		g.add(at, crawler, "GET", path, status, size, "-")
	}
	g.add(time.Minute, crawler, "GET", "/robots.txt", 200, 68, "-")
	health := visitor{"198.51.100.254", "ELB-HealthChecker/2.0"}
	for at := 20 * time.Second; at < logLasts; at += time.Minute {
		g.add(at, health, "GET", "/healthz", 200, 15, "-")
	}
	scanner := visitor{"203.0.113.77", "Mozilla/5.0 zgrab/0.x"}
	for i, path := range []string{"/wp-login.php", "/.env", "/phpmyadmin/index.php", "/.git/config", "/admin/login", "/wp-admin/setup-config.php"} {
		g.add(37*time.Minute+time.Duration(i)*700*time.Millisecond, scanner, "GET", path, 404, 153, "-")
	}
}

func (g *logWriter) add(at time.Duration, who visitor, method, path string, status, size int, referer string) {
	g.lines = append(g.lines, logLine{at, fmt.Sprintf("%s - - [%s] \"%s %s HTTP/1.1\" %d %d \"%s\" \"%s\"\n",
		who.addr, logStart.Add(at).Format("02/Jan/2006:15:04:05 -0700"), method, path, status, size, referer, who.agent)})
}

func (g *logWriter) bytes() []byte {
	sort.SliceStable(g.lines, func(i, j int) bool { return g.lines[i].at < g.lines[j].at })
	var b strings.Builder
	for _, l := range g.lines {
		b.WriteString(l.text)
	}
	return []byte(b.String())
}
