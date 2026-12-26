package importer

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/scenariofile"
)

// asked is a request to one of several sites.
type asked struct {
	host string
	logEntry
}

// visitTo lets somebody go through a site, a step every ten seconds.
func visitTo(host string, n int, requests ...string) []asked {
	who := somebody{fmt.Sprintf("198.18.%d.%d", n/250, 1+n%250), browsers[n%len(browsers)]}
	var out []asked
	for i, r := range requests {
		e := logEntry{at: time.Duration(n)*7*time.Second + time.Duration(i)*10*time.Second, addr: who.addr, agent: who.agent, status: 200, referer: "-"}
		_, _ = fmt.Sscan(r, &e.method, &e.path, &e.status)
		out = append(out, asked{host, e})
	}
	return out
}

func inOrder(requests []asked) []asked {
	slices.SortStableFunc(requests, func(a, b asked) int { return int(a.at - b.at) })
	return requests
}

// behindOneProxy is a shop with a blog and the monitoring that four people have open all
// day: most of the requests, and nearly none of the visitors.
func behindOneProxy() []asked {
	var all []asked
	for n := range 200 {
		host := []string{"shop.example", "www.shop.example", "shop.example:443"}[n%3]
		all = append(all, visitTo(host, n, "GET /", fmt.Sprintf("GET /items/%d", n%40), "POST /checkout")[:2+n%2]...)
	}
	for n := range 150 {
		all = append(all, visitTo("blog.example", 1000+n, "GET /", fmt.Sprintf("GET /posts/story-%d", n%30))...)
	}
	for n := range 4 {
		watch := []string{"GET /d/home", "GET /api/search", "GET /api/user", "GET /api/folders", "GET /explore", "GET /alerting/list", "GET /api/org"}
		for range 140 {
			watch = append(watch, "POST /api/ds/query")
		}
		all = append(all, visitTo("grafana.example", 2000+n, watch...)...)
	}
	return inOrder(all)
}

// proxies write the same requests the way they come out of different servers.
var proxies = map[string]func(a asked, at time.Time) string{
	"Traefik": func(a asked, at time.Time) string {
		return inJSON(obj{"ClientHost": a.addr, "RequestHost": a.host, "RequestMethod": a.method, "RequestPath": a.path, "DownstreamStatus": a.status, "StartUTC": at, "request_User-Agent": a.agent})
	},
	"Caddy": func(a asked, at time.Time) string {
		return inJSON(obj{"ts": float64(at.UnixMilli()) / 1000, "logger": "http.log.access", "status": a.status, "request": obj{"client_ip": a.addr, "method": a.method, "host": a.host, "uri": a.path, "headers": obj{"User-Agent": []string{a.agent}}}})
	},
	"nginx in JSON": func(a asked, at time.Time) string {
		return inJSON(obj{"time": at, "remote_addr": a.addr, "host": a.host, "request": a.method + " " + a.path + " HTTP/1.1", "status": fmt.Sprint(a.status), "http_user_agent": a.agent})
	},
	"Envoy in JSON": func(a asked, at time.Time) string {
		return inJSON(obj{"start_time": at, "x_forwarded_for": a.addr, "authority": a.host, "method": a.method, "path": a.path, "response_code": a.status, "user_agent": a.agent})
	},
	"Apache with vhosts": func(a asked, at time.Time) string { return a.host + " " + a.combined(at) + "\n" },
	"nginx with the host at the end": func(a asked, at time.Time) string {
		return a.combined(at) + fmt.Sprintf(` "-" "%s" 0.004`, a.host) + "\n"
	},
	"a load balancer": func(a asked, at time.Time) string {
		stamp := at.Format("2006-01-02T15:04:05.000000Z")
		return fmt.Sprintf(`https %s app/web/50dc6c495c0c9188 %s:2817 10.0.0.1:80 0.000 0.001 0.000 %d %d 34 366 "%s https://%s%s HTTP/2.0" "%s" ECDHE TLSv1.2 arn:aws:x "Root=1-58337262" "-" "-" 0 %s "forward" "-" "-" "10.0.0.1:80" "200" "-" "-"`+"\n",
			stamp, a.addr, a.status, a.status, a.method, a.host, a.path, a.agent, stamp)
	},
	"CloudFront": func(a asked, at time.Time) string {
		return strings.Join([]string{at.Format("2006-01-02"), at.Format("15:04:05"), a.addr, a.method, "d111111abcdef8.cloudfront.net", a.path, fmt.Sprint(a.status), a.agent, "-", a.host}, "\t") + "\n"
	},
}

func (a asked) combined(at time.Time) string {
	return fmt.Sprintf(`%s - - [%s] "%s %s HTTP/1.1" %d 612 "-" "%s"`, a.addr, at.Format("02/Jan/2006:15:04:05 -0700"), a.method, a.path, a.status, a.agent)
}

func inJSON(row obj) string {
	b, _ := json.Marshal(row)
	return string(b) + "\n"
}

func written(requests []asked, server string) string {
	var b strings.Builder
	if server == "CloudFront" {
		b.WriteString("#Version: 1.0\n#Fields: date time c-ip cs-method cs(Host) cs-uri-stem sc-status cs(User-Agent) cs-uri-query x-host-header\n")
	}
	for _, a := range requests {
		b.WriteString(proxies[server](a, shopOpens.Add(a.at)))
	}
	return b.String()
}

func stepsOf(sc scenariofile.Scenario) string {
	var out []string
	for _, n := range sc.Graph.Nodes {
		if n.Label != "" {
			out = append(out, n.Label)
		}
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// Whatever the server, only one site is learned, and it is the one people come for.
func TestOneSiteOfALogIsLearned(t *testing.T) {
	requests := behindOneProxy()
	for server := range proxies {
		t.Run(server, func(t *testing.T) {
			got, stats := learnFrom(t, written(requests, server))
			if steps := stepsOf(got.Scenario); steps != "GET /, GET /items/{id}, POST /checkout" {
				t.Errorf("learned %s", steps)
			}
			want := []scenariofile.Site{{Name: "shop.example", Requests: 500}, {Name: "grafana.example", Requests: 588}, {Name: "blog.example", Requests: 300}}
			if !slices.Equal(got.Sites, want) {
				t.Errorf("sites = %v, want %v", got.Sites, want)
			}
			if stats.Requests != 500 || stats.Sessions != 200 || stats.OtherSites != 888 || stats.Skipped != 888 {
				t.Errorf("%d requests of %d visits, %d for other sites, %d left out", stats.Requests, stats.Sessions, stats.OtherSites, stats.Skipped)
			}
			// Four dashboards ask four times in ten seconds, the shop never more than that.
			if stats.BusiestRPS > 0.5 {
				t.Errorf("busiest minute: %v requests/s, want that of the shop alone", stats.BusiestRPS)
			}
			if left := stats.LeftOut(domain.English); !slices.Contains(left, "888 requests to other sites") {
				t.Errorf("left out: %v", left)
			}
		})
	}
}

func TestAnotherSiteCanBeChosen(t *testing.T) {
	log := []byte(written(behindOneProxy(), "Traefik"))
	for _, name := range []string{"blog.example", "www.Blog.example", "blog.example:443", "https://blog.example/"} {
		sc, _, err := FromAccessLogWithOptions(log, AccessLogOptions{Site: name})
		if err != nil || stepsOf(sc) != "GET /, GET /posts/{name}" || sc.Sites[0].Name != "blog.example" {
			t.Errorf("%s: learned %s, sites %v, error %v", name, stepsOf(sc), sc.Sites, err)
		}
	}
	_, _, err := FromAccessLogWithOptions(log, AccessLogOptions{Site: "blog.exmaple"})
	if words := domain.InWords(err); words[domain.English] != `nobody in this log went to "blog.exmaple". The sites in it: shop.example, blog.example, grafana.example` ||
		words[domain.Korean] != `이 로그에는 "blog.exmaple" 사이트에 간 사람이 없어요. 로그에 있는 사이트: shop.example, blog.example, grafana.example` {
		t.Errorf("error = %v", words)
	}
	_, _, err = FromAccessLogWithOptions([]byte(journeyOf(somebody{"198.18.0.1", safari}, 0, "GET /", "GET /cart")), AccessLogOptions{Site: "shop.example"})
	if err != error(errNoSites) {
		t.Errorf("a log without hosts: error = %v", err)
	}
}

// An app that lives in the browser gets a single page from one host and everything else
// from another. That is where the journey is.
func TestTheAPIBehindAnAppIsLearned(t *testing.T) {
	var all []asked
	for n := range 100 {
		all = append(all, visitTo("shop.example", n, "GET /", "GET /", "GET /")...)
		if n%10 > 0 { // somebody always leaves at once
			all = append(all, visitTo("api.shop.example", n, "GET /v1/me", "GET /v1/items", "POST /v1/orders")...)
		}
	}
	got, _ := learnFrom(t, written(inOrder(all), "Traefik"))
	if steps := stepsOf(got.Scenario); steps != "GET /v1/items, GET /v1/me, POST /v1/orders" || got.Sites[0].Name != "api.shop.example" {
		t.Errorf("learned %s of %v", steps, got.Sites)
	}
}

// One site can have many names. Telling them apart would tear visits to pieces, or learn
// from one customer in a thousand.
func TestNamesOfTheSameSite(t *testing.T) {
	n := namer{rand.New(rand.NewSource(5))}
	var shop []asked
	for i := range 300 {
		shop = append(shop, visitTo("", i, "GET /", fmt.Sprintf("GET /items/%d", i%40), "GET /cart", "POST /checkout")...)
	}
	inOrder(shop)
	for name, host := range map[string]func(i int, a asked) string{
		"machines behind a balancer": func(i int, _ asked) string { return fmt.Sprintf("ip-10-0-0-%d.ec2.internal", i%5) },
		"a name for every customer":  func(i int, a asked) string { return strings.ReplaceAll(a.addr, ".", "-") + ".app.example" },
		"an address among names":     func(i int, _ asked) string { return []string{"shop.example", "203.0.113.7"}[i%2] },
		"an empty default":           func(i int, _ asked) string { return []string{"shop.example", "_", "-"}[i%3] },
	} {
		t.Run(name, func(t *testing.T) {
			named := slices.Clone(shop)
			for i := range named {
				named[i].host = host(i, named[i])
			}
			want, whole := learnFrom(t, written(shop, "nginx in JSON"))
			got, stats := learnFrom(t, written(named, "nginx in JSON"))
			if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(stats, whole) {
				t.Errorf("learned %s of %v from %d requests of %d visits, want it to be like without hosts", stepsOf(got.Scenario), got.Sites, stats.Requests, stats.Sessions)
			}
		})
	}

	// The customers of a shop system have different things to sell.
	var stores []asked
	for i := range 400 {
		stores = append(stores, visitTo(fmt.Sprintf("store-%d.example", i%50), i, "GET /", "GET /products/"+n.slug(3), "GET /products/"+n.slug(2), "GET /cart")...)
	}
	got, stats := learnFrom(t, written(inOrder(stores), "Caddy"))
	if steps := stepsOf(got.Scenario); steps != "GET /, GET /cart, GET /products/{name}" || stats.Sessions != 400 || got.Sites != nil {
		t.Errorf("learned %s of %v from %d visits", steps, got.Sites, stats.Sessions)
	}
}

func TestSiteName(t *testing.T) {
	for host, want := range map[string]string{
		"shop.example": "shop.example", "WWW.Shop.Example:443": "shop.example", "shop.example.": "shop.example",
		"localhost:3000": "localhost", "web-1": "web-1", "xn--9n2bp8q.kr": "xn--9n2bp8q.kr",
		"": "", "-": "", "_": "", "198.51.100.7": "", "198.51.100.7:8080": "", "[2001:db8::1]:80": "", "2001:db8::1": "",
		"shop.example/x": "", "\x1b[31mshop": "", "<script>": "", "8080": "",
	} {
		if got := siteName(host); got != want {
			t.Errorf("siteName(%q) = %q, want %q", host, got, want)
		}
	}
	for text, want := range map[string]bool{
		"shop.example": true, "Shop.example:8443": true, "ip-10-0-1-2.ec2.internal": true, "shop.xn--3e0b707e": true,
		"1.2.3": false, "v1.2.3": false, "TLSv1.3": false, "198.51.100.7:80": false, "nginx/1.25.3": false, "0.004": false,
		"nginx:": false, "2026-03-03T08:00:00.123Z": false, "MISS": false, "3.4.1-beta": false, "text/html": false,
	} {
		if got := isDomain(text); got != want {
			t.Errorf("isDomain(%q) = %v, want %v", text, got, want)
		}
	}
}
