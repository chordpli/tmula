package importer

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/chordpli/tmula/server/internal/domain"
)

// learnFrom learns from a log that has to be readable.
func learnFrom(t *testing.T, log string) (learned, AccessLogStats) {
	t.Helper()
	sc, stats, err := FromAccessLog([]byte(log))
	if err != nil {
		t.Fatalf("%v\n%s", err, excerpt(log, 600))
	}
	return learned{sc}, stats
}

// combinedWith writes the log in the combined format with something in front of
// every line.
func (s *shopLog) with(prefix func(i int, e logEntry) string) []byte {
	var b strings.Builder
	for i, e := range s.entries {
		b.WriteString(prefix(i, e) + combinedLine(e))
	}
	return []byte(b.String())
}

// jsonLines writes the log as one JSON object per line. What is not HTTP has no
// place in such a log.
func (s *shopLog) jsonLines(row func(e logEntry, at time.Time) any) []byte {
	var b bytes.Buffer
	out := json.NewEncoder(&b)
	for _, e := range s.entries {
		if e.method != "" {
			_ = out.Encode(row(e, shopOpens.Add(e.at)))
		}
	}
	return b.Bytes()
}

type obj = map[string]any

// everyFormat writes the same log the way different servers and collectors do.
func (s *shopLog) everyFormat() map[string][]byte {
	inGzip := func(parts ...[]byte) []byte {
		var b bytes.Buffer
		for _, part := range parts {
			zw := gzip.NewWriter(&b)
			_, _ = zw.Write(part)
			_ = zw.Close()
		}
		return b.Bytes()
	}
	plain := s.combined()
	half := bytes.IndexByte(plain[len(plain)/2:], '\n') + len(plain)/2 + 1

	var alb, cloudFront strings.Builder
	cloudFront.WriteString("#Version: 1.0\n#Fields: date time x-edge-location sc-bytes c-ip cs-method cs(Host) cs-uri-stem sc-status cs(Referer) cs(User-Agent) cs-uri-query cs(Cookie)\n")
	for _, e := range s.entries {
		if e.method == "" {
			continue
		}
		at := shopOpens.Add(e.at)
		fmt.Fprintf(&alb, `https %s app/shop/50dc6c495c0c9188 %s:2817 10.0.0.1:80 0.000 0.001 0.000 %d %d 34 366 "%s https://shop.example:443%s HTTP/2.0" "%s" ECDHE-RSA-AES128-GCM-SHA256 TLSv1.2 arn:aws:elasticloadbalancing:eu-west-1:123456789012:targetgroup/web/73e2d6bc24d8a067 "Root=1-58337262-36d228ad5d99923122bbe354" "shop.example" "-" 0 %s "forward" "-" "-" "10.0.0.1:80" "200" "-" "-"`+"\n",
			at.Format("2006-01-02T15:04:05.000000Z"), e.addr, e.status, e.status, e.method, e.path, e.agent, at.Format("2006-01-02T15:04:05.000000Z"))
		stem, query, ok := strings.Cut(e.path, "?")
		if !ok {
			query = "-"
		}
		fmt.Fprintln(&cloudFront, strings.Join([]string{at.Format("2006-01-02"), at.Format("15:04:05"), "FRA2-C1", "512", e.addr, e.method,
			"d111111abcdef8.cloudfront.net", stem, fmt.Sprint(e.status), "-", url.PathEscape(e.agent), query, "-"}, "\t"))
	}

	return map[string][]byte{
		"combined": plain,
		"with Windows line ends and a byte order mark": append([]byte("\xef\xbb\xbf"), bytes.ReplaceAll(plain, []byte("\n"), []byte("\r\n"))...),
		"gzip":                     inGzip(plain),
		"gzip, appended in pieces": inGzip(plain[:half], plain[half:]),
		"with a virtual host":      s.with(func(int, logEntry) string { return "shop.example:443 " }),
		"docker compose logs":      s.with(func(int, logEntry) string { return "web-1  | " }),
		"docker compose logs -t": s.with(func(_ int, e logEntry) string {
			return "web-1  | " + shopOpens.Add(e.at).Format(time.RFC3339Nano) + " "
		}),
		"kubectl logs --prefix": s.with(func(i int, _ logEntry) string { return fmt.Sprintf("[pod/web-7d4b9c6f5-x%dk2p/nginx] ", i%3) }),
		"kubernetes node log":   s.with(func(_ int, e logEntry) string { return shopOpens.Add(e.at).Format(time.RFC3339Nano) + " stdout F " }),
		"syslog":                s.with(func(_ int, e logEntry) string { return shopOpens.Add(e.at).Format(time.Stamp) + " web01 nginx[2817]: " }),
		"syslog with a priority": s.with(func(_ int, e logEntry) string {
			return "<190>" + shopOpens.Add(e.at).Format(time.Stamp) + " web01 nginx: "
		}),
		"with absolute addresses":   []byte(strings.NewReplacer(`"GET /`, `"GET https://shop.example/`, `"POST /`, `"POST https://shop.example/`).Replace(string(plain))),
		"Application Load Balancer": []byte(alb.String()),
		"CloudFront":                []byte(cloudFront.String()),
		"nginx JSON": s.jsonLines(func(e logEntry, at time.Time) any {
			return obj{"time_iso8601": at.Format(time.RFC3339), "remote_addr": e.addr, "remote_user": "", "request": e.method + " " + e.path + " HTTP/1.1",
				"uri": "/index.html", "status": fmt.Sprint(e.status), "body_bytes_sent": "512", "request_time": "0.012", "http_user_agent": e.agent}
		}),
		"JSON with a local time": s.jsonLines(func(e logEntry, at time.Time) any {
			return obj{"time_local": at.Format("02/Jan/2006:15:04:05 -0700"), "client": e.addr, "verb": e.method, "uri": e.path, "status_code": e.status, "agent": e.agent}
		}),
		"Caddy": s.jsonLines(func(e logEntry, at time.Time) any {
			return obj{"level": "info", "ts": float64(at.UnixMilli()) / 1000, "logger": "http.log.access.log0", "msg": "handled request",
				"request": obj{"remote_ip": e.addr, "remote_port": "41342", "client_ip": e.addr, "proto": "HTTP/2.0", "method": e.method, "host": "shop.example", "uri": e.path,
					"headers": obj{"User-Agent": []string{e.agent}, "Accept": []string{"*/*"}}}, "bytes_read": 0, "user_id": "", "duration": 0.0009, "size": 512, "status": e.status}
		}),
		"Traefik": s.jsonLines(func(e logEntry, at time.Time) any {
			return obj{"ClientAddr": e.addr + ":47134", "ClientHost": e.addr, "ClientUsername": "-", "DownstreamStatus": e.status, "OriginStatus": e.status, "RequestMethod": e.method,
				"RequestPath": e.path, "RequestCount": 17, "StartUTC": at.Format(time.RFC3339Nano), "StartLocal": at.Format(time.RFC3339Nano), "level": "info", "msg": "", "request_User-Agent": e.agent}
		}),
		"Elastic common schema": s.jsonLines(func(e logEntry, at time.Time) any {
			path, query, _ := strings.Cut(e.path, "?")
			return obj{"@timestamp": at.Format("2006-01-02T15:04:05.000Z"), "log": obj{"level": "info"}, "http": obj{"request": obj{"method": e.method}, "response": obj{"status_code": e.status}},
				"url": obj{"path": path, "query": query}, "source": obj{"ip": e.addr}, "user_agent": obj{"original": e.agent}}
		}),
		"Google Cloud": s.jsonLines(func(e logEntry, at time.Time) any {
			return obj{"insertId": "1x", "severity": "INFO", "timestamp": at.Format(time.RFC3339Nano), "resource": obj{"type": "http_load_balancer"},
				"httpRequest": obj{"requestMethod": e.method, "requestUrl": "https://shop.example" + e.path, "status": e.status, "userAgent": e.agent, "remoteIp": e.addr, "latency": "0.1s"}}
		}),
		"a text line that docker wrapped": s.jsonLines(func(e logEntry, at time.Time) any {
			return obj{"log": combinedLine(e), "stream": "stdout", "time": at.Format(time.RFC3339Nano)}
		}),
	}
}

// Which server wrote a log makes no difference to what its visitors did.
func TestEveryFormatTeachesTheSameJourney(t *testing.T) {
	shop := newShopLog()
	shop.visits, shop.lasts = 120, time.Hour
	formats := shop.build().everyFormat()
	want, wantStats := learnFrom(t, string(formats["combined"]))
	if len(want.Templates) != len(shopSteps) {
		t.Fatalf("learned %d steps from the plain log, want %d", len(want.Templates), len(shopSteps))
	}
	for _, name := range slices.Sorted(maps.Keys(formats)) {
		t.Run(name, func(t *testing.T) {
			got, stats := learnFrom(t, string(formats[name]))
			if !reflect.DeepEqual(got.Graph, want.Graph) {
				t.Errorf("another graph:\n%s\nwant\n%s", labels(got.Scenario), labels(want.Scenario))
			}
			if !reflect.DeepEqual(got.Templates, want.Templates) {
				t.Errorf("other inputs: %v\nwant %v", got.Templates, want.Templates)
			}
			if stats.Requests != wantStats.Requests || stats.Sessions != wantStats.Sessions || stats.Clients != wantStats.Clients ||
				stats.BusiestRPS != wantStats.BusiestRPS || !stats.From.Equal(wantStats.From) || !stats.To.Equal(wantStats.To) {
				t.Errorf("stats = %+v\nwant    %+v", stats, wantStats)
			}
		})
	}
}

func TestOpen(t *testing.T) {
	zipped := func(text string) string {
		var b bytes.Buffer
		zw := gzip.NewWriter(&b)
		_, _ = zw.Write([]byte(text))
		_ = zw.Close()
		return b.String()
	}
	for name, file := range map[string]string{
		"plain": "text", "with a mark": "\ufefftext", "gzip": zipped("text"), "gzip with a mark inside": zipped("\ufefftext"),
	} {
		in, err := Open(strings.NewReader(file))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if got, err := io.ReadAll(in); err != nil || string(got) != "text" {
			t.Errorf("%s: %q, %v; want the text", name, got, err)
		}
	}
}

// The outcome of a request decides whether its path is worth asking for, so no
// format may lose it.
func TestEveryFormatKeepsTheStatus(t *testing.T) {
	shop := &shopLog{entries: []logEntry{
		{at: 0, addr: "198.18.0.1", agent: "Mozilla/5.0 (X11)", method: "GET", path: "/works", status: 200},
		{at: time.Second, addr: "198.18.0.1", agent: "Mozilla/5.0 (X11)", method: "GET", path: "/gone", status: 404},
		{at: 2 * time.Second, addr: "198.18.0.1", agent: "Mozilla/5.0 (X11)", method: "GET", path: "/broken", status: 503},
	}}
	for name, log := range shop.everyFormat() {
		got, stats := learnFrom(t, string(log))
		if stats.NeverWorked != 2 || len(got.Templates) != 1 {
			t.Errorf("%s: %d requests that never worked, steps:\n%s\nwant 2, and /works", name, stats.NeverWorked, labels(got.Scenario))
		}
	}
	// A log without a status tells nothing about failures: everything counts.
	_, stats := learnFrom(t, `{"time":"2026-03-03T08:00:00Z","ip":"198.18.0.1","method":"GET","path":"/a"}`)
	if stats.Requests != 1 || stats.NeverWorked != 0 {
		t.Errorf("stats without a status = %+v", stats)
	}
}

func TestBrokenLinesAreCountedAndTheRestIsLearned(t *testing.T) {
	at := func(second int, request string) string {
		return fmt.Sprintf(`198.18.0.1 - - [03/Mar/2026:08:00:%02d +0000] "%s" 200 5 "-" "Mozilla/5.0"`, second, request) + "\n"
	}
	good := at(1, "GET /a HTTP/1.1") + at(5, "GET /b HTTP/1.1")
	for name, log := range map[string]string{
		"a TLS handshake on the plain port": good + at(6, `\x16\x03\x01\x00\xEE\x01\x00\x00`),
		"an empty request":                  good + at(6, ""),
		"the last line is cut off":          good + `198.18.0.1 - - [03/Mar/2026:08:00:06 +0000] "GET /c HT`,
		"the last line has no end":          "no log line\n" + strings.TrimSuffix(good, "\n"),
		"rotation cut the first line":       `:08:00:00 +0000] "GET /c HTTP/1.1" 200 5 "-" "Mozilla/5.0"` + "\n" + good,
		"a line of another service":         "db-1  | LOG:  database system is ready to accept connections\n" + good,
		"a line in another format":          good + `{"time":"2026-03-03T08:00:06Z","ip":"198.18.0.1","method":"GET","path":"/c","status":200}`,
		"bytes that are no text":            good + "\x00\xff\xfe\x80\n",
		"a time that does not exist":        good + strings.Replace(at(6, "GET /c HTTP/1.1"), "03/Mar", "42/Mar", 1),
	} {
		got, stats := learnFrom(t, log)
		if stats.Requests != 2 || stats.Unreadable != 1 || stats.Skipped != 1 || len(got.Templates) != 2 {
			t.Errorf("%s: %+v\n%s\nwant /a and /b, and one unreadable line", name, stats, labels(got.Scenario))
		}
	}
}

func TestAnEndlessLineIsSkipped(t *testing.T) {
	good := `198.18.0.1 - - [03/Mar/2026:08:00:01 +0000] "GET /a HTTP/1.1" 200 5 "-" "Mozilla/5.0"` + "\n"
	long := strings.Replace(good, "/a", "/"+strings.Repeat("x", 3*maxLine), 1)
	got, stats := learnFrom(t, good+long+strings.Replace(good, "/a", "/b", 1))
	if stats.Unreadable != 1 || len(got.Templates) != 2 {
		t.Fatalf("%d unreadable, steps:\n%s\nwant the long line left out", stats.Unreadable, labels(got.Scenario))
	}
	if s := stats.SkippedSamples[0]; s.Line != 2 || !strings.Contains(s.Reason[domain.English], "1 MiB") {
		t.Errorf("sample = %+v, want line 2 and why", s)
	}
}

// endless is a log that never ends. Whoever reads it to the end hangs.
type endless struct {
	line []byte
	at   int
	read int
}

func (e *endless) Read(p []byte) (int, error) {
	n := copy(p, e.line[e.at:])
	e.at = (e.at + n) % len(e.line)
	e.read += n
	return n, nil
}

func TestReadingStopsWhenThereIsEnough(t *testing.T) {
	line := `198.18.0.1 - - [03/Mar/2026:08:00:01 +0000] "GET /a HTTP/1.1" 200 5 "-" "Mozilla/5.0"` + "\n"
	log := &endless{line: []byte(line)}
	_, stats, err := FromAccessLogReader(log, AccessLogOptions{maxRequests: 5000})
	if err != nil {
		t.Fatal(err)
	}
	if !stats.Truncated || stats.Requests != 5000 {
		t.Errorf("truncated = %v after %d requests, want 5000", stats.Truncated, stats.Requests)
	}
	if ahead := log.read - 5000*len(line); ahead > maxLine {
		t.Errorf("read %d bytes more than it needed", ahead)
	}

	_, stats, err = FromAccessLogReader(strings.NewReader(strings.Repeat(line, 5000)), AccessLogOptions{maxRequests: 5000})
	if err != nil || stats.Truncated {
		t.Errorf("a log that ends there: truncated = %v, err = %v", stats.Truncated, err)
	}
}

func TestLogsThatCannotBeReadToTheEnd(t *testing.T) {
	text := []byte(strings.Repeat(`198.18.0.1 - - [03/Mar/2026:08:00:01 +0000] "GET /a HTTP/1.1" 200 5 "-" "Mozilla/5.0"`+"\n", 3000))
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	_, _ = zw.Write(text[:len(text)/2])
	_ = zw.Flush() // as a server does that is still writing
	_, _ = zw.Write(text[len(text)/2:])
	_ = zw.Close()

	for name, log := range map[string][]byte{
		"a compressed log that is still written": zipped.Bytes()[:zipped.Len()-20],
		"something behind the compressed log":    append(slices.Clone(zipped.Bytes()), "a signature or so that is not gzip"...),
	} {
		if _, stats, err := FromAccessLog(log); err != nil || stats.Requests < 1400 {
			t.Errorf("%s: %d requests, err = %v; want what is there", name, stats.Requests, err)
		}
	}

	// A disk or a network that fails is something else: half a journey would pass for
	// the whole one.
	broken := io.MultiReader(bytes.NewReader(text), failing{})
	if _, _, err := FromAccessLogReader(broken, AccessLogOptions{}); err == nil || !strings.Contains(err.Error(), "disk on fire") {
		t.Errorf("err = %v, want the read error", err)
	}
}

// TestAZipThatBreaksOffAtOnce: "the file is empty" would send the user to look for the
// requests, though it is the copy that is damaged.
func TestAZipThatBreaksOffAtOnce(t *testing.T) {
	zipped := func(text string) []byte {
		var b bytes.Buffer
		zw := gzip.NewWriter(&b)
		_, _ = zw.Write([]byte(text))
		_ = zw.Close()
		return b.Bytes()
	}
	cut := zipped(strings.Repeat("198.18.0.1 - - text ", 50))[:11]
	if _, err := Open(bytes.NewReader(cut)); err == nil || domain.InWords(err)[domain.Korean] != "gzip 파일 같은데 풀 수 없어요" {
		t.Errorf("err = %v, want that it can't be unpacked", err)
	}
	in, err := Open(bytes.NewReader(zipped("")))
	if err != nil {
		t.Fatalf("an empty log that was compressed: %v", err)
	}
	if rest, err := io.ReadAll(in); err != nil || len(rest) != 0 {
		t.Errorf("%q, %v", rest, err)
	}
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, fmt.Errorf("disk on fire") }

func TestFilesThatAreNoLogSayWhatTheyAre(t *testing.T) {
	windows := []byte{0xff, 0xfe}
	for _, u := range utf16.Encode([]rune(`198.18.0.1 - - [03/Mar/2026:08:00:01 +0000] "GET /a HTTP/1.1" 200 5`)) {
		windows = append(windows, byte(u), byte(u>>8))
	}
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"nothing":     {nil, "empty"},
		"blank lines": {[]byte("\n\n  \n"), "empty"},
		"zip":         {[]byte("PK\x03\x04rest"), "zip archive"},
		"zstd":        {[]byte("\x28\xb5\x2f\xfdrest"), "zstd"},
		"PowerShell":  {windows, "UTF-16"},
		"prose":       {[]byte("Dear diary,\ntoday I deployed.\n"), `"Dear diary,"`},
		"only health checks": {[]byte(`198.18.0.1 - - [03/Mar/2026:08:00:01 +0000] "GET /healthz HTTP/1.1" 200 5 "-" "kube-probe/1.31"` + "\n" +
			`198.18.0.1 - - [03/Mar/2026:08:00:02 +0000] "OPTIONS / HTTP/1.1" 200 5 "-" "Mozilla/5.0"` + "\n"), "only 1 health check or other automatic request, 1 redirect or technical request"},
	} {
		if _, _, err := FromAccessLog(c.data); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, c.want)
		}
	}
}

func TestTimesInEveryZone(t *testing.T) {
	want := time.Date(2026, time.March, 3, 8, 0, 1, 0, time.UTC)
	for _, text := range []string{
		"03/Mar/2026:08:00:01 +0000", "03/Mar/2026:17:00:01 +0900", "03/Mar/2026:08:00:01",
		"2026-03-03T08:00:01Z", "2026-03-03T17:00:01+09:00", "2026-03-03T08:00:01", "2026-03-03 08:00:01", "2026-03-03T08:00:01.000Z",
		"1772524801", "1772524801.000", "1772524801000", "1772524801000000", "1.772524801e9",
	} {
		if got, ok := parseTime(text); !ok || !got.Equal(want) {
			t.Errorf("parseTime(%q) = %v, %v; want %v", text, got, ok, want)
		}
	}
	for _, text := range []string{"", "yesterday", "12", "2026-13-03T08:00:01Z", "0.012"} {
		if got, ok := parseTime(text); ok {
			t.Errorf("parseTime(%q) = %v, want nothing", text, got)
		}
	}
}

// The reader for JSON lines is made by hand for speed, so it is held against the
// one from the standard library: it has to find the same values, and nothing in a
// line that is cut off.
func TestJSONLinesAreReadLikeEncodingJSON(t *testing.T) {
	line := `{"time":"2026-03-03T08:00:01Z","level":"info","nested":{"deep":[1,{"a":"}"},["x"]],"path":"/wrong"},"method":"POST",` +
		`"path":"/caf\u00e9/\"quoted\"/a\\b","status":201,"n":-1.5e3,"ok":true,"none":null,"user_agent":"M\u00f6zilla \/5.0","remote_addr":"198.18.0.7","session_id":"s-1"}`
	var want struct {
		Path      string `json:"path"`
		UserAgent string `json:"user_agent"`
	}
	if err := json.Unmarshal([]byte(line), &want); err != nil {
		t.Fatal(err)
	}
	rec, err := newJSONParser().parse(line)
	if err != nil {
		t.Fatal(err)
	}
	if rec.target != want.Path || rec.agent != want.UserAgent || rec.method != "POST" || rec.status != 201 || rec.addr != "198.18.0.7" || rec.user != "s-1" {
		t.Errorf("record = %+v, want path %q and agent %q", rec, want.Path, want.UserAgent)
	}
	parser := newJSONParser()
	for i := range line {
		if rec, err := parser.parse(line[:i]); err == nil {
			t.Fatalf("learned %+v from half a line: %s", rec, line[:i])
		}
	}
	for _, bad := range []string{line + "x", line + "{}", strings.Replace(line, ":", " ", 1), strings.Repeat(`{"a":`, 5000)} {
		if _, err := parser.parse(bad); err == nil {
			t.Errorf("accepted %s", excerpt(bad, 80))
		}
	}
}

// A docker compose log begins with what the other services have to say.
func TestTheFormatOfMostLinesWins(t *testing.T) {
	log := `api-1  | {"time":"2026-03-03T07:59:59Z","method":"GET","path":"/internal","status":200}` + "\n" +
		journeyOf(somebody{"198.18.0.1", safari}, 0, "GET /a", "GET /b")
	if _, stats := learnFrom(t, log); stats.Format != FormatCombined || stats.Requests != 2 || stats.Unreadable != 1 {
		t.Errorf("format %s, %d requests, %d unreadable; want the two combined lines", stats.Format, stats.Requests, stats.Unreadable)
	}
}

// Envoy, and Istio with it, puts the forwarded address where others have the referer
// and names servers with their port behind it.
func TestForwardedAddressInOtherPlaces(t *testing.T) {
	line := `[2026-03-03T08:00:01.310Z] "GET /orders?page=2 HTTP/2" 200 - 154 0 226 100 "198.18.0.7, 10.0.35.28" "ShopApp/3.2" "cc21d9b0-cf5c-432b-8c7e-98aeb7988cd2" "shop.example" "10.0.2.1:80"`
	rec, err := textParser{}.parse(line)
	if err != nil {
		t.Fatal(err)
	}
	if rec.via != "198.18.0.7" || rec.agent != "ShopApp/3.2" || rec.target != "/orders?page=2" || rec.status != 200 {
		t.Errorf("record = %+v", rec)
	}
	// Somebody put it between the referer and the user agent.
	between := strings.Replace(line, `"198.18.0.7, 10.0.35.28"`, `"-" "198.18.0.7"`, 1)
	if rec, _ = (textParser{}).parse(between); rec.via != "198.18.0.7" || rec.agent != "ShopApp/3.2" {
		t.Errorf("record = %+v", rec)
	}
	line = strings.Replace(line, "198.18.0.7, 10.0.35.28", "-", 1)
	if rec, _ = (textParser{}).parse(line); rec.via != "" {
		t.Errorf("via = %q: that is the server behind the proxy", rec.via)
	}
}
