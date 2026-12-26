package importer

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

func TestWhoSendsRequests(t *testing.T) {
	for kind, agents := range map[agentKind]string{
		person: `Mozilla/5.0 (iPhone; CPU iPhone OS 18_3 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.3 Mobile/15E148 Safari/604.1
			Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:135.0) Gecko/20100101 Firefox/135.0
			Mozilla/5.0 (Linux; Android 9; CUBOT P40) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Mobile Safari/537.36
			Mozilla/5.0 (Linux; Android 14; SM-S921B; wv) AppleWebKit/537.36 Chrome/133.0.0.0 Mobile Safari/537.36 KAKAOTALK 11.0.0
			ShopApp/3.2 CFNetwork/1568.200.51 Darwin/24.1.0
			okhttp/4.12.0
			Dart/3.6 (dart:io)
			ua-a`,
		script: `curl/8.7.1
			Wget/1.21.4
			python-requests/2.32.3
			Go-http-client/1.1
			node
			axios/1.7.9
			Java/17.0.2
			Apache-HttpClient/4.5.14 (Java/17.0.2)
			PostmanRuntime/7.43.0
			k6/0.56.0 (https://k6.io/)`,
		crawler: `Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)
			Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; GPTBot/1.2; +https://openai.com/gptbot)
			Mozilla/5.0 (compatible; Yeti/1.1; +https://naver.me/spd)
			Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/133.0.0.0 Safari/537.36
			facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)
			Mozilla/5.0+(compatible; UptimeRobot/2.0; http://www.uptimerobot.com/)
			ELB-HealthChecker/2.0
			GoogleHC/1.0
			kube-probe/1.31
			Prometheus/2.54.1
			Pingdom.com_bot_version_1.4_(http://www.pingdom.com/)
			Mozilla/5.0 zgrab/0.x`,
	} {
		for agent := range strings.Lines(agents) {
			agent = strings.TrimSpace(agent)
			if got := kindOfAgent(agent); got != kind {
				t.Errorf("kindOfAgent(%q) = %d, want %d", agent, got, kind)
			}
		}
	}
}

func TestWhatIsAskedFor(t *testing.T) {
	for kind, paths := range map[pathKind]string{
		pagePath: `/ /products/42 /products/health /news/health /health/diabetes /healthy-recipes /blog/ping /api/users /api/status/history
			/docs/metrics /css /api/v1/orders /feed.xml /report.pdf /data.json /product/list.do`,
		assetPath: `/app.js /static/app.3f9c.css /img/red-hat.JPG /fonts/inter.woff2 /_next/static/chunks/12.js /_next/image /favicon.ico
			/manifest.json /site.webmanifest`,
		checkPath: `/health /healthz /health/ready /api/health /api/v1/health /_health /ping /metrics /livez /readyz /robots.txt
			/sitemap.xml /sitemap-products-1.xml.gz /.well-known/security.txt /.well-known/acme-challenge/abc /actuator/health /server-status`,
		mixedPath: `/live /ready /status /api/status /version`,
		probePath: `/.env /.git/config /app/.env.production /wp-login.php /blog/wp-login.php /phpmyadmin/index.php /cgi-bin/luci /xmlrpc.php
			/vendor/phpunit/phpunit/src/Util/PHP/eval-stdin.php /HNAP1/`,
	} {
		for _, path := range strings.Fields(paths) {
			if got := kindOfPath(path); got != kind {
				t.Errorf("kindOfPath(%q) = %d, want %d", path, got, kind)
			}
		}
	}
}

const safari = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.3 Safari/605.1.15"

// journeyOf writes what one visitor asked for, ten seconds apart. A number behind
// a request is its status.
func journeyOf(who somebody, start time.Duration, requests ...string) string {
	var b strings.Builder
	for i, r := range requests {
		e := logEntry{at: start + time.Duration(i)*10*time.Second, addr: who.addr, agent: who.agent, status: 200, referer: "-"}
		_, _ = fmt.Sscan(r, &e.method, &e.path, &e.status)
		b.WriteString(combinedLine(e))
	}
	return b.String()
}

func TestWhatIsNoVisitorIsLeftOutAndCounted(t *testing.T) {
	visitor := journeyOf(somebody{"198.18.0.1", safari}, 0, "GET /", "GET /app.js", "GET /cart", "GET /old-page 404", "GET /old-page 410", "OPTIONS /cart")
	bot := journeyOf(somebody{"198.18.0.2", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"}, 0, "GET /robots.txt", "GET /cart", "GET /imprint")
	monitor := journeyOf(somebody{"198.18.0.3", "kube-probe/1.31"}, 0, "GET /healthz", "GET /", "GET /healthz")
	got, stats := learnFrom(t, visitor+bot+monitor)

	if len(got.Templates) != 2 || got.weight("get", "get_cart") != 1 {
		t.Errorf("steps:\n%s\nwant / and then /cart", labels(got.Scenario))
	}
	want := AccessLogStats{Requests: 2, Skipped: 10, Assets: 1, Bots: 3, Checks: 3, NeverWorked: 2, Sessions: 1, Clients: 1}
	have := AccessLogStats{Requests: stats.Requests, Skipped: stats.Skipped, Assets: stats.Assets, Bots: stats.Bots, Checks: stats.Checks,
		NeverWorked: stats.NeverWorked, Sessions: stats.Sessions, Clients: stats.Clients, BotsKept: stats.BotsKept}
	if fmt.Sprint(have) != fmt.Sprint(want) {
		t.Errorf("stats = %+v\nwant    %+v", have, want)
	}
	if left := strings.Join(stats.LeftOut(domain.English), ", "); left != "3 health checks and other automatic requests, 3 requests by bots, 2 requests that never worked, 1 image or script, 1 redirect or technical request" {
		t.Errorf("left out: %s", left)
	}
}

// A test must not delete anything unasked. The moves lead around it.
func TestDeletingIsLeftOut(t *testing.T) {
	visitor := journeyOf(somebody{"198.18.0.1", safari}, 0, "GET /cart", "DELETE /cart/items/57 204", "POST /cart/remove 204", "POST /cart/remove 204", "POST /member/withdraw.do 204", "GET /checkout", "DELETE /sessions/9 404")
	bot := journeyOf(somebody{"198.18.0.2", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"}, 0, "DELETE /cart/items/59 204")
	got, stats := learnFrom(t, visitor+bot)
	if len(got.Templates) != 2 || got.weight("get_cart", "get_checkout") != 1 {
		t.Errorf("steps:\n%s\nwant the cart and then the checkout", labels(got.Scenario))
	}
	if stats.Requests != 2 || stats.Skipped != 6 || stats.Deletes != 4 || stats.NeverWorked != 1 || stats.Bots != 1 {
		t.Errorf("stats = %+v, want 2 requests learned from, and of 6 left out 4 that delete, 1 that never worked and 1 of a bot", stats)
	}
	if left := strings.Join(stats.LeftOut(domain.English), ", "); left != "4 requests to delete something, 1 request by a bot, 1 request that never worked" {
		t.Errorf("left out: %s", left)
	}
	if named := strings.Join(stats.Deleting, ", "); named != "POST /cart/remove, DELETE /cart/items/{id}, POST /member/withdraw.do" {
		t.Errorf("they delete something: %s", named)
	}

	// A script that does little else is no visitor because of it.
	var cleaner strings.Builder
	for i := range 60 {
		cleaner.WriteString(journeyOf(somebody{"198.18.0.3", "python-requests/2.32.3"}, time.Duration(i)*time.Minute, "DELETE /tmp/1 204"))
	}
	if _, stats := learnFrom(t, visitor+cleaner.String()); stats.BotsKept || stats.Bots != 60 {
		t.Errorf("stats = %+v, want the script left out", stats)
	}
}

// A page that failed once is a page. Only what never worked is none.
func TestAPageThatFailedOnceStays(t *testing.T) {
	got, stats := learnFrom(t, journeyOf(somebody{"198.18.0.1", safari}, 0, "GET /a", "GET /b 500", "GET /b", "GET /c 503"))
	if stats.NeverWorked != 1 || stats.Requests != 3 || len(got.Templates) != 2 {
		t.Errorf("stats = %+v, steps:\n%s\nwant /a and /b", stats, labels(got.Scenario))
	}
}

// Many pages ask a browser for nothing more than a "status" of their own, while
// machines ask for it to see whether the server lives.
func TestAStatusPageIsAPageOnlyForBrowsers(t *testing.T) {
	_, stats := learnFrom(t, journeyOf(somebody{"198.18.0.1", safari}, 0, "GET /", "GET /status")+
		journeyOf(somebody{"198.18.0.2", "internal-poller"}, 0, "GET /status", "GET /status"))
	if stats.Requests != 2 || stats.Checks != 2 {
		t.Errorf("stats = %+v, want the visit to /status kept and the two checks left out", stats)
	}
}

// The log of an API: its clients are scripts, and leaving them out would leave
// nothing to learn from.
func TestScriptsAreKeptWhenTheyAreNearlyAll(t *testing.T) {
	var log strings.Builder
	for i := range 60 {
		log.WriteString(journeyOf(somebody{fmt.Sprintf("198.18.0.%d", i), "python-requests/2.32.3"}, time.Duration(i)*time.Minute, "GET /v1/items", "POST /v1/orders"))
	}
	crawler := journeyOf(somebody{"198.18.1.1", "Mozilla/5.0 (compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm)"}, 0, "GET /imprint", "GET /v1/items")
	few := journeyOf(somebody{"198.18.2.1", safari}, 0, "GET /v1/items")

	got, stats := learnFrom(t, log.String()+crawler+few)
	if !stats.BotsKept || stats.Requests != 121 || stats.Bots != 2 || got.weight("get_v1_items", "post_v1_orders") < 0.9 {
		t.Errorf("stats = %+v\n%s\nwant the scripts kept, and the search engine still left out", stats, labels(got.Scenario))
	}

	// With as many people as in a normal log, the same scripts are noise.
	for i := range 30 {
		few += journeyOf(somebody{fmt.Sprintf("198.18.2.%d", 2+i), safari}, time.Duration(i)*time.Minute, "GET /v1/items")
	}
	if _, stats = learnFrom(t, log.String()+crawler+few); stats.BotsKept || stats.Requests != 31 || stats.Bots != 122 {
		t.Errorf("stats = %+v, want only the 31 requests of people", stats)
	}

	// Nothing but a search engine: that is all there is to know about this server.
	if _, stats = learnFrom(t, crawler); !stats.BotsKept || stats.Requests != 2 {
		t.Errorf("stats = %+v, want the crawler kept", stats)
	}
}

// A server that answers every address with its start page makes a scan look like a
// success. The company its requests keep gives a scanner away all the same.
func TestScannersAreKnownByWhatTheyAskFor(t *testing.T) {
	scanner := journeyOf(somebody{"198.18.9.9", safari}, 0, "GET /.env", "GET /admin", "GET /wp-login.php", "GET /console", "GET /.git/config", "GET /backup")
	office := somebody{"198.18.9.9", "Mozilla/5.0 (X11; Linux x86_64; rv:135.0) Gecko/20100101 Firefox/135.0"} // a colleague behind the same address
	visitors := journeyOf(office, 0, "GET /", "GET /cart", "GET /", "GET /cart", "GET /", "GET /cart", "GET /", "GET /cart")
	got, stats := learnFrom(t, scanner+visitors)
	if len(got.Templates) != 2 || stats.Bots != 6 || stats.Requests != 8 {
		t.Errorf("stats = %+v, steps:\n%s\nwant only the colleague", stats, labels(got.Scenario))
	}
}
