package importer

import "strings"

// agentKind says who sends requests under a user agent.
type agentKind uint8

const (
	// person is everybody not known to be something else: browsers, and apps with
	// their HTTP libraries (okhttp, CFNetwork, Dart).
	person agentKind = iota
	// script is a program somebody wrote: curl, an HTTP library, a load generator.
	// In the log of an API these can be the visitors.
	script
	// crawler is a robot of its own: search engines, link previews, monitors,
	// health checkers, vulnerability scanners.
	crawler
	agentKinds
)

// Parts of user agents, in lower case. An address in the user agent ("+http") is
// how crawlers say who runs them.
var (
	crawlerWords = append(strings.Fields(`bot crawl spider slurp scrap +http archiver mediapartners google-inspectiontool
		googleother google-read-aloud feedfetcher facebookexternalhit facebookcatalog meta-externalagent whatsapp/ embedly
		preview headlesschrome phantomjs lighthouse pagespeed gtmetrix validator
		healthcheck health-check health_check kube-probe googlehc envoy/hc prometheus blackbox uptime pingdom statuscake
		site24x7 monitor nagios check_http zabbix datadog newrelic
		zgrab masscan nmap nikto sqlmap nuclei censys wpscan dirbuster gobuster ffuf l9explore`),
		"health check", "health probe", "load balancer agent")
	scriptWords = strings.Fields(`curl/ wget/ python aiohttp httpx go-http-client java/ java-http-client apache-http reactornetty
		libwww lwp:: ruby faraday php/ guzzle node-fetch undici axios/ sindresorhus/got superagent bun/ deno/ restsharp
		powershell reqwest hyper/ postman insomnia httpie k6/ jmeter gatling locust artillery apachebench hey/ wrk siege
		autocannon grpc`)
)

func kindOfAgent(agent string) agentKind {
	agent = strings.ToLower(agent)
	// A phone brand with an unfortunate name.
	agent = strings.ReplaceAll(agent, "cubot", "")
	switch {
	case matchesAny(agent, crawlerWords...):
		return crawler
	case matchesAny(agent, scriptWords...), agent == "node":
		return script
	}
	return person
}

// words makes a set of the words in a text.
func words(text string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(text) {
		set[w] = true
	}
	return set
}

// pathKind says what is found at a path.
type pathKind uint8

const (
	pagePath  pathKind = iota // something a visitor asks for
	assetPath                 // a part of a page, fetched because of the page
	checkPath                 // only machines ask for it: health checks, robots.txt
	mixedPath                 // a health check for machines and a page for browsers
	probePath                 // only scanners ask for it
	oncePath                  // a link that works a single time
)

var (
	// checkNames are asked for by machines wherever they are found.
	checkNames = words(`healthz healthcheck health-check health_check livez liveness readyz readiness heartbeat
		server-status nginx_status stub_status robots.txt ads.txt app-ads.txt humans.txt security.txt crossdomain.xml
		apple-app-site-association assetlinks.json`)
	// rootNames are health checks at the top of a server or an API. Further down they
	// are pages: /news/health is a section of a newspaper.
	rootNames = words(`health healthy ping metrics prometheus`)
	// mixedNames: /live is a health check and the busiest page of a sports site.
	mixedNames = words(`live ready alive up status version`)
	checkRoots = words(`api app internal public service services system rest _ - v1 v2 v3 v4`)
	// healthParts follow in /health/ready; anything else there is an article.
	healthParts = words(`live liveness ready readiness startup status check db full details info ping`)
	assetNames  = words(`manifest.json asset-manifest.json browserconfig.xml opensearch.xml`)
	assetTypes  = words(`css js mjs map wasm png jpg jpeg gif svg ico cur bmp tif tiff webp avif heic woff woff2 ttf otf eot
		mp3 m4a ogg wav mp4 m4v mov webm m3u8 swf webmanifest`)
	// probeWords are what scanners ask every server for. A server that answers
	// unknown paths with its start page and 200, as single-page apps do, makes every
	// scan look like a success, so the status does not give them away.
	probeWords = strings.Fields(`wp-login.php wp-config wp-admin/setup wp-admin/install wlwmanifest.xml xmlrpc.php phpmyadmin
		phpunit phpinfo eval-stdin cgi-bin/ boaform hnap1 _ignition/ /etc/passwd setup.cgi autodiscover owa/auth manager/html`)
)

func kindOfPath(path string) pathKind {
	path = strings.ToLower(strings.Trim(path, "/"))
	name := path[strings.LastIndexByte(path, '/')+1:]
	first, rest, _ := strings.Cut(path, "/")
	if checkNames[name] || strings.HasPrefix(name, "sitemap") && strings.Contains(name, ".xml") ||
		first == ".well-known" || first == "cdn-cgi" || first == "actuator" {
		return checkPath
	}
	if i := strings.LastIndexByte(name, '.'); i >= 0 && assetTypes[name[i+1:]] || assetNames[name] ||
		strings.HasPrefix(path, "_next/static/") || path == "_next/image" {
		return assetPath
	}
	// No page has a name that begins with a dot.
	if strings.HasPrefix(path, ".") || strings.Contains(path, "/.") || matchesAny(path, probeWords...) {
		return probePath
	}
	for rest != "" && checkRoots[first] {
		first, rest, _ = strings.Cut(rest, "/")
	}
	first = strings.TrimLeft(first, "_-")
	switch {
	case rest == "" && rootNames[first], first == "health" && healthParts[rest]:
		return checkPath
	case rest == "" && mixedNames[first]:
		return mixedPath
	}
	return pagePath
}
