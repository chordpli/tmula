package importer

import (
	"fmt"
	"math/rand"
	"regexp"
	"sort"
	"strings"
	"time"
)

// A made-up shop whose journey is known, together with the access log its server
// would leave behind: the visitors, and everything else a real log is full of.
// What the learner makes of such a log can be checked against the truth.

// shopSteps are the pages and calls of the shop. A learned step that asks for
// anything else is junk.
var shopSteps = []struct {
	step   string
	method string
	path   *regexp.Regexp
}{
	{"home", "GET", regexp.MustCompile(`^/$`)},
	{"search", "GET", regexp.MustCompile(`^/search(\?|$)`)},
	{"category", "GET", regexp.MustCompile(`^/category/[^/?]+(\?|$)`)},
	{"product", "GET", regexp.MustCompile(`^/products/[^/?]+$`)},
	{"reviews", "GET", regexp.MustCompile(`^/products/[^/?]+/reviews$`)},
	{"add", "POST", regexp.MustCompile(`^/api/cart/items$`)},
	{"cart", "GET", regexp.MustCompile(`^/cart$`)},
	{"checkout", "GET", regexp.MustCompile(`^/checkout$`)},
	{"order", "POST", regexp.MustCompile(`^/api/orders$`)},
}

// shopStep names the step a request belongs to, or "" when the shop has no such
// page.
func shopStep(method, path string) string {
	for _, s := range shopSteps {
		if s.method == method && s.path.MatchString(path) {
			return s.step
		}
	}
	return ""
}

// shopMoves is how visitors move on from a step; "" is the way in and the way
// out. The checkout is reached by about 4% of the visits.
var shopMoves = map[string]map[string]int{
	"":         {"home": 52, "search": 14, "category": 12, "product": 22},
	"home":     {"search": 27, "category": 35, "product": 18, "": 20},
	"search":   {"product": 56, "search": 15, "category": 5, "": 24},
	"category": {"product": 58, "category": 13, "search": 6, "": 23},
	"product":  {"reviews": 14, "product": 21, "add": 12, "category": 12, "search": 7, "": 34},
	"reviews":  {"product": 40, "add": 10, "": 50},
	"add":      {"cart": 64, "product": 20, "": 16},
	"cart":     {"checkout": 36, "product": 16, "": 48},
	"checkout": {"order": 62, "cart": 10, "": 28},
	"order":    {"": 1},
}

type logEntry struct {
	at      time.Duration // since shopOpens
	addr    string
	agent   string
	method  string
	path    string
	status  int
	referer string
}

var shopOpens = time.Date(2026, time.March, 3, 8, 0, 0, 0, time.UTC)

// shopLog is one made-up log. The fields before entries can be changed to make
// the log harder.
type shopLog struct {
	seed   int64
	visits int
	lasts  time.Duration
	// catchAll makes the server answer unknown paths with its start page and 200,
	// as every single-page app does. Scanners then look successful.
	catchAll bool
	// toHTTPS is the share of visits that begin with a redirect from http to https,
	// logged in the same file.
	toHTTPS float64
	// quiet leaves out everything that is not a visitor.
	quiet bool

	rng     *rand.Rand
	slugs   []string
	popular []int // cumulative popularity of slugs
	entries []logEntry
	truth   shopTruth
}

// shopTruth is what the visitors in a log really did.
type shopTruth struct {
	visits   int
	requests int
	moves    map[[2]string]int // from step to step; "" is the way in and out
	reached  map[string]int    // visits that came to a step
	products map[string]bool
	busiest  float64 // requests per second of the busiest 60 seconds
	seconds  float64 // from the first to the last request, on average
}

func newShopLog() *shopLog {
	return &shopLog{seed: 7, visits: 2000, lasts: 6 * time.Hour}
}

func (s *shopLog) build() *shopLog {
	s.rng = rand.New(rand.NewSource(s.seed))
	s.truth = shopTruth{moves: map[[2]string]int{}, reached: map[string]int{}, products: map[string]bool{}}
	s.stock()
	// One visit in ten arrives in the busiest minute, when a newsletter goes out.
	rush := s.visits / 10
	for i := 0; i < s.visits; i++ {
		at := time.Duration(s.rng.Int63n(int64(s.lasts - 20*time.Minute)))
		if i < rush {
			at = s.lasts*2/3 + time.Duration(s.rng.Int63n(int64(time.Minute)))
		}
		s.visit(at, s.visitor(i))
	}
	s.truth.visits = s.visits
	s.truth.seconds /= float64(s.visits)
	s.measureBusiest()
	if !s.quiet {
		s.furniture()
		s.crawlers()
		s.scanners()
	}
	sort.SliceStable(s.entries, func(i, j int) bool { return s.entries[i].at < s.entries[j].at })
	return s
}

// stock makes up 300 products. A few are far more popular than the rest.
func (s *shopLog) stock() {
	colors := strings.Fields("red blue green black white grey navy olive sand rust ivory amber coral plum slate")
	things := strings.Fields("shoes hat shirt jacket socks scarf belt bag boots gloves sweater umbrella wallet sandals raincoat backpack beanie vest shorts trousers")
	for i := 0; i < 300; i++ {
		slug := colors[i%len(colors)] + "-" + things[i/len(colors)%len(things)]
		switch i % 10 {
		case 3:
			slug += "-for-kids"
		case 6:
			slug = "organic-cotton-" + slug
		case 8:
			slug += fmt.Sprintf("-%dl", 10+i%40)
		}
		s.slugs = append(s.slugs, slug)
	}
	s.rng.Shuffle(len(s.slugs), func(i, j int) { s.slugs[i], s.slugs[j] = s.slugs[j], s.slugs[i] })
	total := 0
	for i := range s.slugs {
		total += 6000 / (i + 8)
		s.popular = append(s.popular, total)
	}
}

func (s *shopLog) product() string {
	return s.slugs[sort.SearchInts(s.popular, 1+s.rng.Intn(s.popular[len(s.popular)-1]))]
}

type somebody struct{ addr, agent string }

var browsers = []string{
	"Mozilla/5.0 (iPhone; CPU iPhone OS 18_3 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.3 Mobile/15E148 Safari/604.1",
	"Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Mobile Safari/537.36",
	"Mozilla/5.0 (Linux; Android 14; SM-S921B) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/27.0 Chrome/125.0.0.0 Mobile Safari/537.36",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36 Edg/133.0.0.0",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:135.0) Gecko/20100101 Firefox/135.0",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.3 Safari/605.1.15",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36",
	"Mozilla/5.0 (X11; Linux x86_64; rv:135.0) Gecko/20100101 Firefox/135.0",
}

// visitor makes up who is behind the n-th visit. The addresses belong to nobody:
// the range is reserved for network benchmarks.
func (s *shopLog) visitor(n int) somebody {
	who := somebody{fmt.Sprintf("198.18.%d.%d", n/250, 1+n%250), browsers[s.rng.Intn(len(browsers))]}
	if n%25 == 0 { // an office: several people behind one address
		who.addr = fmt.Sprintf("198.19.0.%d", 1+n%3)
	}
	return who
}

// visit lets one person walk through the shop.
func (s *shopLog) visit(at time.Duration, who somebody) {
	from, first, last := "", time.Duration(-1), at
	slug, referer := s.product(), "-"
	seen := map[string]bool{}
	if s.rng.Float64() < s.toHTTPS {
		s.add(at, who, "GET", "/", 301, "-")
		s.truth.moves[[2]string{"", "home"}]++
		from, referer = "home", "-"
		s.add(at, who, "GET", "/", 200, "-")
		s.arrive("home", "/", seen)
		first, last = at, at
		at += s.pause()
	}
	for {
		to := s.next(from)
		s.truth.moves[[2]string{from, to}]++
		if to == "" {
			break
		}
		method, path := "GET", "/"
		switch to {
		case "search":
			path = "/search?q=" + shopSearches[s.rng.Intn(len(shopSearches))]
		case "category":
			path = "/category/" + shopCategories[s.rng.Intn(len(shopCategories))]
		case "product":
			if from != "reviews" {
				slug = s.product()
			}
			path = "/products/" + slug
		case "reviews":
			path = "/products/" + slug + "/reviews"
		case "add":
			method, path = "POST", "/api/cart/items"
		case "cart", "checkout":
			path = "/" + to
		case "order":
			method, path = "POST", "/api/orders"
		}
		if !s.quiet && s.rng.Intn(60) == 0 { // a link that leads nowhere any more
			s.add(at, who, "GET", []string{"/summer-sale", "/about/jobs.html", "/lookbook/spring"}[s.rng.Intn(3)], s.unknown(), referer)
			at += s.pause()
		}
		status := 200
		if s.rng.Intn(100) == 0 {
			status = 500
		}
		s.add(at, who, method, path, status, referer)
		s.arrive(to, path, seen)
		if first < 0 {
			first = at
		}
		last = at
		if method == "GET" && !s.quiet {
			referer = "https://shop.example" + path
			s.assets(at, who, slug, referer)
		}
		at += s.pause()
		from = to
	}
	s.truth.seconds += (last - first).Truncate(time.Second).Seconds()
}

func (s *shopLog) arrive(step, path string, seen map[string]bool) {
	s.truth.requests++
	if step == "product" {
		s.truth.products[path] = true
	}
	if !seen[step] {
		seen[step] = true
		s.truth.reached[step]++
	}
}

// pause is how long somebody looks at a page: a few seconds, now and then a
// minute.
func (s *shopLog) pause() time.Duration {
	return time.Duration(min(2+12*s.rng.ExpFloat64(), 90) * float64(time.Second))
}

func (s *shopLog) next(from string) string {
	moves := shopMoves[from]
	order, total := make([]string, 0, len(moves)), 0
	for to, weight := range moves {
		order = append(order, to)
		total += weight
	}
	sort.Strings(order)
	x := s.rng.Intn(total)
	for _, to := range order {
		if x -= moves[to]; x < 0 {
			return to
		}
	}
	panic("unreachable")
}

var (
	shopSearches   = strings.Fields("shoes rain+jacket wool+socks backpack+30l white+shirt running+shoes gift+card scarf black+boots kids+raincoat leather+belt winter+hat trail+shoes+42 tote+bag umbrella sandals")
	shopCategories = strings.Fields("shoes bags jackets shirts accessories kids winter-sale new-arrivals outdoor travel rainwear basics")
)

func (s *shopLog) assets(at time.Duration, who somebody, slug, referer string) {
	for i, asset := range []string{"/static/app.3f9c1a7b.js", "/static/app.css", "/images/" + slug + ".jpg", "/fonts/inter.woff2"} {
		if s.rng.Intn(3) > 0 {
			s.add(at+time.Duration(i*150)*time.Millisecond, who, "GET", asset, []int{200, 304}[s.rng.Intn(2)], referer)
		}
	}
}

// furniture is what machines ask for: a health check every 5 seconds and a
// monitor that opens the start page.
func (s *shopLog) furniture() {
	health := somebody{"10.0.4.17", "ELB-HealthChecker/2.0"}
	for at := time.Duration(0); at < s.lasts; at += 5 * time.Second {
		s.add(at, health, "GET", "/health", 200, "-")
	}
	monitor := somebody{"198.19.7.7", "Mozilla/5.0+(compatible; UptimeRobot/2.0; http://www.uptimerobot.com/)"}
	for at := 40 * time.Second; at < s.lasts; at += 5 * time.Minute {
		s.add(at, monitor, "GET", "/", 200, "-")
	}
}

// crawlers send 5% on top of what the visitors ask for. They open products evenly
// and never buy.
func (s *shopLog) crawlers() {
	bots := []somebody{
		{"198.19.8.1", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"},
		{"198.19.8.2", "Mozilla/5.0 (compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm)"},
		{"198.19.8.3", "Mozilla/5.0 (compatible; AhrefsBot/7.0; +http://ahrefs.com/robot/)"},
		{"198.19.8.4", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; GPTBot/1.2; +https://openai.com/gptbot)"},
	}
	for _, b := range bots {
		s.add(time.Duration(s.rng.Int63n(int64(s.lasts))), b, "GET", "/robots.txt", 200, "-")
	}
	s.add(90*time.Minute, bots[0], "GET", "/sitemap.xml", 200, "-")
	for i := 0; i < s.truth.requests/20; i++ {
		path := "/products/" + s.slugs[s.rng.Intn(len(s.slugs))]
		switch s.rng.Intn(5) {
		case 0:
			path = "/category/" + shopCategories[s.rng.Intn(len(shopCategories))]
		case 1:
			path += "/reviews"
		}
		s.add(time.Duration(s.rng.Int63n(int64(s.lasts))), bots[i%len(bots)], "GET", path, 200, "-")
	}
}

var probes = strings.Fields(`/wp-login.php /.env /.git/config /xmlrpc.php /phpmyadmin/index.php /admin /admin/login
	/wp-admin/setup-config.php /.env.production /config.json /backup.zip /server-status /actuator/env /vendor/phpunit/phpunit/src/Util/PHP/eval-stdin.php
	/cgi-bin/luci /.aws/credentials /api/.env /old/wp-admin/ /shell.php /owa/auth/logon.aspx /solr/admin/info/system /HNAP1/ /boaform/admin/formLogin
	/console/ /_ignition/health-check /telescope/requests /manager/html /.vscode/sftp.json /debug/default/view /login.action`)

// scanners look for something to break into. Most of them pretend to be a browser.
func (s *shopLog) scanners() {
	for i := 0; i < 14; i++ {
		who := somebody{fmt.Sprintf("198.19.9.%d", 1+i), browsers[i%len(browsers)]}
		if i%4 == 0 {
			who.agent = "Mozilla/5.0 zgrab/0.x"
		}
		at := time.Duration(s.rng.Int63n(int64(s.lasts)))
		for _, n := range s.rng.Perm(len(probes))[:12+s.rng.Intn(18)] {
			s.add(at, who, "GET", probes[n], s.unknown(), "-")
			at += time.Duration(200+s.rng.Intn(900)) * time.Millisecond
		}
		s.add(at, who, "", `\x16\x03\x01\x00\xEE\x01\x00\x00\xEA\x03\x03`, 400, "-")
	}
}

func (s *shopLog) unknown() int {
	if s.catchAll {
		return 200
	}
	return 404
}

func (s *shopLog) add(at time.Duration, who somebody, method, path string, status int, referer string) {
	s.entries = append(s.entries, logEntry{at.Truncate(time.Second), who.addr, who.agent, method, path, status, referer})
}

// measureBusiest counts the visitors' own requests in every window of 60 seconds.
func (s *shopLog) measureBusiest() {
	var times []time.Duration
	for _, e := range s.entries {
		if e.status != 301 && shopStep(e.method, e.path) != "" {
			times = append(times, e.at)
		}
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	first := 0
	for i := range times {
		for times[i]-times[first] >= time.Minute {
			first++
		}
		s.truth.busiest = max(s.truth.busiest, float64(i-first+1)/60)
	}
}

// combined writes the log the way nginx and Apache do.
func (s *shopLog) combined() []byte {
	var b strings.Builder
	for _, e := range s.entries {
		b.WriteString(combinedLine(e))
	}
	return []byte(b.String())
}

func combinedLine(e logEntry) string {
	request := e.path
	if e.method != "" {
		request = e.method + " " + e.path + " HTTP/1.1"
	}
	return fmt.Sprintf("%s - - [%s] \"%s\" %d %d \"%s\" \"%s\"\n",
		e.addr, shopOpens.Add(e.at).Format("02/Jan/2006:15:04:05 -0700"), request, e.status, 512, e.referer, e.agent)
}
