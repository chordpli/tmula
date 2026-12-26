package importer

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/chordpli/tmula/server/internal/domain"
)

// logRecord is one request as a log tells it.
type logRecord struct {
	at     time.Time
	method string
	target string // as it was asked for, with the query
	status int    // 0 when the log does not say
	addr   string // who opened the connection: the visitor, or the last proxy before the server
	via    string // who is behind the proxies, if they say: the first address of X-Forwarded-For
	agent  string
	user   string // session or user id
	host   string // the site that was asked, if the log says so next to the target
}

// lineParser turns one raw log line into a logRecord. The returned error is the
// human-readable skip reason; errDirective marks a structural line that is neither
// a record nor a failure. Implementations may keep state across lines (CloudFront's
// #Fields directive defines the column order for what follows), so a parser
// belongs to a single file.
type lineParser interface {
	parse(line string) (logRecord, error)
}

// errDirective marks a line that is file structure rather than data, e.g.
// CloudFront's #Version/#Fields headers: consumed silently, never counted as
// skipped.
var errDirective = errors.New("directive line")

// parserFor maps a format onto its parser.
func parserFor(format string) (lineParser, error) {
	switch format {
	case FormatCombined:
		return textParser{}, nil
	case FormatJSONLines, FormatCaddy, FormatTraefik:
		return newJSONParser(), nil
	case FormatALB:
		return albParser{}, nil
	case FormatCloudFront:
		return &cloudFrontParser{}, nil
	}
	return nil, fmt.Errorf("importer: unknown access log format %q (supported: %s)", format, supportedFormats)
}

// textParser parses the Apache/nginx common and combined formats and what people
// make of them:
//
//	host ident user [time] "METHOD path proto" status bytes "referer" "user agent" …
//
// It looks for the two parts all of them have, a time in brackets and a quoted
// request behind it, instead of starting at the beginning of the line: docker
// compose, kubectl, syslog and virtual hosts all put something in front.
type textParser struct{}

var (
	errNotCombined = domain.Tell(
		"there is no [time] followed by a request in quotation marks, as nginx and Apache write them",
		"nginx나 Apache처럼 [시각] 뒤에 따옴표로 묶은 요청이 오지 않아요")
	errCutOff = domain.Tell("the line is cut off inside the request", "요청을 적은 부분에서 줄이 끊겼어요")
)

func (textParser) parse(line string) (logRecord, error) {
	at, before, rest, ok := cutTime(line)
	if !ok {
		return logRecord{}, errNotCombined
	}
	request, rest, ok := cutQuoted(rest)
	if !ok {
		return logRecord{}, errCutOff
	}
	method, target, ok := splitRequest(request)
	if !ok {
		request = excerpt(request, 40)
		return logRecord{}, domain.Tell(fmt.Sprintf("the request %q is not HTTP", request), fmt.Sprintf("요청 %q 부분이 HTTP가 아니에요", request))
	}
	rec := logRecord{at: at, method: method, target: target, status: leadingStatus(strings.TrimLeft(rest, " "))}
	rec.addr, rec.user, rec.host = splitClient(before)
	agent, via, host := splitTrailer(rest)
	rec.agent, rec.via, rec.host = agent, via, cmp.Or(rec.host, host)
	return rec, nil
}

// cutTime finds the bracketed time that a quoted request follows, and returns it
// with the text on both sides.
func cutTime(line string) (at time.Time, before, after string, ok bool) {
	for from := 0; ; {
		open := strings.IndexByte(line[from:], '[')
		if open < 0 {
			return time.Time{}, "", "", false
		}
		open += from
		from = open + 1
		length := strings.IndexByte(line[from:], ']')
		if length < 0 {
			return time.Time{}, "", "", false
		}
		after = strings.TrimLeft(line[from+length+1:], " ")
		if !strings.HasPrefix(after, `"`) {
			continue
		}
		if at, ok = parseTime(line[from : from+length]); ok {
			return at, line[:open], after, true
		}
	}
}

// cutQuoted splits off the quoted field s begins with. The quote ends at the first
// quotation mark without a backslash.
func cutQuoted(s string) (field, rest string, ok bool) {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return s[1:i], s[i+1:], true
		}
	}
	return "", "", false
}

// splitRequest takes a request line apart. Clients that forget to encode a space
// leave more than three parts, so only the first and the last space count.
func splitRequest(request string) (method, target string, ok bool) {
	method, target, ok = strings.Cut(strings.TrimSpace(request), " ")
	if !ok || !isMethod(method) {
		return "", "", false
	}
	target = strings.TrimSpace(target)
	if i := strings.LastIndexByte(target, ' '); i >= 0 && strings.HasPrefix(target[i+1:], "HTTP/") {
		target = strings.TrimSpace(target[:i])
	}
	return strings.ToUpper(method), unescapeLog(target), target != ""
}

func isMethod(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i] | 0x20; c < 'a' || c > 'z' {
			return false
		}
	}
	return s != "" && len(s) <= 20
}

// unescapeLog undoes the escapes that servers write for bytes that would break the
// line: \xHH, and \" or \\ in Apache.
func unescapeLog(s string) string {
	if strings.IndexByte(s, '\\') < 0 {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		if s[i] == 'x' && i+2 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(n))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// leadingStatus reads the three-digit status s begins with, 0 when there is none.
func leadingStatus(s string) int {
	if len(s) < 3 || len(s) > 3 && s[3] >= '0' && s[3] <= '9' {
		return 0
	}
	n, err := strconv.Atoi(s[:3])
	if err != nil || n < 100 || n > 599 {
		return 0
	}
	return n
}

// splitClient reads "client ident user" at the end of what stands before the time. The
// client may be a whole X-Forwarded-For list, of which the first is the visitor. A server
// with several sites writes the name of the site in front.
func splitClient(before string) (addr, user, site string) {
	fields := strings.Fields(before)
	at := len(fields) - 3
	for i := len(fields) - 1; i >= 0; i-- {
		if firstAddr(fields[i]) != "" {
			at = i
			break
		}
	}
	if at < 0 {
		return "", "", ""
	}
	if at+2 < len(fields) {
		user = strings.Join(fields[at+2:], " ")
	}
	for at > 0 && strings.HasSuffix(fields[at-1], ",") {
		at--
	}
	if addr = firstAddr(fields[at]); addr == "" {
		addr = cleanAddr(fields[at])
	}
	if at > 0 && isDomain(fields[at-1]) {
		site = fields[at-1]
	}
	return addr, user, site
}

// splitTrailer reads the user agent and the X-Forwarded-For list from the quoted
// fields behind the status. nginx and Apache write referer and user agent first and
// people append the list, or the host; Envoy writes the list right before the user agent.
func splitTrailer(rest string) (agent, via, site string) {
	var fields [8]string
	list := -1
	for n := range fields {
		i := strings.IndexByte(rest, '"')
		if i < 0 {
			break
		}
		var ok bool
		if fields[n], rest, ok = cutQuoted(rest[i:]); !ok {
			break
		}
		if site == "" && n > 1 && isDomain(fields[n]) {
			site = fields[n]
		}
		if list >= 0 {
			continue
		}
		if addr := firstAddr(fields[n]); addr != "" {
			// With a port it is the server behind the proxy, not a visitor.
			first, _, _ := strings.Cut(fields[n], ",")
			if _, err := netip.ParseAddrPort(first); err != nil {
				via, list = addr, n
			}
		}
	}
	if list == 1 {
		return fields[2], via, site
	}
	return fields[1], via, site
}

// albTypes are the connection types an ALB entry can open with.
var albTypes = map[string]bool{
	"http": true, "https": true, "h2": true, "grpcs": true, "ws": true, "wss": true,
}

// albParser parses AWS Application Load Balancer access logs: space-delimited
// fields with the request line and user agent as double-quoted fields. The
// positions used here are type (1), time (2, ISO 8601), client:port (4),
// elb_status_code (9), "request" (13, `METHOD protocol://host:port/uri
// HTTP-version`) and "user_agent" (14); trailing fields vary by feature and
// release, so parsing stops after the user agent.
// Source: https://docs.aws.amazon.com/elasticloadbalancing/latest/application/load-balancer-access-logs.html
type albParser struct{}

func (albParser) parse(line string) (logRecord, error) {
	if kind, _, _ := strings.Cut(line, " "); !albTypes[kind] {
		kind = excerpt(kind, 20)
		return logRecord{}, domain.Tell(
			fmt.Sprintf("a load balancer's line begins with http, https, h2, grpcs, ws or wss, not with %q", kind),
			fmt.Sprintf("로드 밸런서의 줄은 http, https, h2, grpcs, ws, wss 중 하나로 시작하는데 여기는 %q예요", kind))
	}
	fields := splitQuoted(line)
	if len(fields) < 14 {
		return logRecord{}, domain.Tell(
			fmt.Sprintf("a load balancer's line has at least 14 fields, this one has %d", len(fields)),
			fmt.Sprintf("로드 밸런서의 줄에는 항목이 14개 이상 있는데 여기는 %d개예요", len(fields)))
	}
	at, ok := parseTime(fields[1])
	if !ok {
		return logRecord{}, domain.Tell(fmt.Sprintf("%q is no time", fields[1]), fmt.Sprintf("%q 부분이 시각이 아니에요", fields[1]))
	}
	// A request the balancer could not understand is logged as "- - -".
	method, target, ok := splitRequest(fields[12])
	if !ok {
		return logRecord{}, domain.Tell(fmt.Sprintf("the request %q is not HTTP", fields[12]), fmt.Sprintf("요청 %q 부분이 HTTP가 아니에요", fields[12]))
	}
	return logRecord{
		at: at, method: method, target: target, status: leadingStatus(fields[8]),
		addr: cleanAddr(fields[3]), agent: fields[13],
	}, nil
}

// splitQuoted splits a line on spaces, keeping double-quoted runs (which may
// contain spaces) together as single fields with the quotes stripped. ALB does
// not escape embedded quotes, so none are unescaped here.
func splitQuoted(line string) []string {
	var fields []string
	for {
		line = strings.TrimLeft(line, " ")
		if line == "" {
			return fields
		}
		end, next := strings.IndexByte(line, ' '), 1
		if line[0] == '"' {
			line = line[1:]
			end = strings.IndexByte(line, '"')
		}
		if end < 0 {
			end, next = len(line), 0
		}
		fields = append(fields, line[:end])
		line = line[end+next:]
	}
}

// cloudFrontParser parses CloudFront standard (access) log files: tab-separated
// columns whose order is declared by a leading "#Fields:" directive (W3C
// extended log format). The columns used are date (YYYY-MM-DD, UTC), time
// (HH:MM:SS, UTC), c-ip, x-forwarded-for, cs-method, x-host-header, cs-uri-stem (path
// without the query), cs-uri-query ("-" when absent), sc-status and cs(User-Agent)
// (URL-encoded). The parser is header-driven, so it follows whatever column order
// the file declares.
// Source: https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/standard-logs-reference.html
type cloudFrontParser struct {
	cols map[string]int // column name -> index, from the #Fields directive
	n    int            // declared column count
}

func (p *cloudFrontParser) parse(line string) (logRecord, error) {
	if strings.HasPrefix(line, "#") {
		if rest, ok := strings.CutPrefix(line, "#Fields:"); ok {
			names := strings.Fields(rest)
			p.cols = make(map[string]int, len(names))
			for i, name := range names {
				p.cols[name] = i
			}
			p.n = len(names)
		}
		return logRecord{}, errDirective // #Version and friends carry no data
	}
	if p.cols == nil {
		return logRecord{}, domain.Tell(
			"the line #Fields, which names the columns of a CloudFront log, is missing before it",
			"CloudFront 로그의 열 이름을 적은 #Fields 줄이 앞에 없어요")
	}
	cells := strings.Split(line, "\t")
	if len(cells) < p.n {
		return logRecord{}, domain.Tell(
			fmt.Sprintf("it has %d columns, the line #Fields names %d", len(cells), p.n),
			fmt.Sprintf("열이 %d개인데 #Fields 줄에는 %d개가 적혀 있어요", len(cells), p.n))
	}
	get := func(name string) string {
		i, ok := p.cols[name]
		if !ok {
			return ""
		}
		v := strings.TrimSpace(cells[i])
		if v == "-" {
			return "" // the documented empty marker
		}
		return v
	}
	when := get("date") + " " + get("time")
	at, ok := parseTime(when)
	if !ok {
		return logRecord{}, domain.Tell(fmt.Sprintf("%q is no time", when), fmt.Sprintf("%q 부분이 시각이 아니에요", when))
	}
	rec := logRecord{
		at: at, method: strings.ToUpper(get("cs-method")), target: get("cs-uri-stem"), status: leadingStatus(get("sc-status")),
		addr: cleanAddr(get("c-ip")), via: firstAddr(get("x-forwarded-for")), agent: get("cs(User-Agent)"),
		host: get("x-host-header"), // the name that was asked for; cs(Host) is that of the distribution
	}
	if rec.method == "" || rec.target == "" {
		return logRecord{}, domain.Tell("cs-method or cs-uri-stem is empty", "cs-method나 cs-uri-stem이 비어 있어요")
	}
	if q := get("cs-uri-query"); q != "" {
		rec.target += "?" + q // the stem never carries the query; reattach it
	}
	if decoded, err := url.PathUnescape(rec.agent); err == nil {
		rec.agent = decoded
	}
	return rec, nil
}

// timeLayouts are the ways logs write a time, by the character that tells them
// apart. Without a zone the time counts as UTC: only differences matter here.
var (
	localLayouts = []string{"02/Jan/2006:15:04:05 -0700", "02/Jan/2006:15:04:05", "02/Jan/2006 15:04:05"}
	isoLayouts   = []string{"2006-01-02T15:04:05Z07:00", "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05"}
)

// parseTime reads the times that logs write: nginx's time_local, ISO 8601 with or
// without a zone, and unix time.
func parseTime(s string) (time.Time, bool) {
	s = strings.TrimSuffix(strings.TrimSpace(s), " UTC")
	layouts := isoLayouts
	switch {
	case len(s) > 11 && s[2] == '/':
		layouts = localLayouts
	case len(s) > 18 && s[4] == '-':
		if s[10] == ' ' {
			s = s[:10] + "T" + strings.Replace(s[11:], " ", "", 1)
		}
	default:
		n, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return time.Time{}, false
		}
		return unixTime(n)
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// unixTime tells seconds, milliseconds, microseconds and nanoseconds apart by
// their size. Anything outside this century is some other number, such as a
// duration.
func unixTime(n float64) (time.Time, bool) {
	const from, to = 946684800, 4102444800 // the years 2000 and 2100
	for _, unit := range []float64{1, 1e3, 1e6, 1e9} {
		if sec := n / unit; sec >= from && sec < to {
			return time.UnixMicro(int64(sec * 1e6)).UTC(), true
		}
	}
	return time.Time{}, false
}

// parseAddr reads an IP address with or without a port.
func parseAddr(s string) netip.Addr {
	// Mostly it is a user agent that is asked about.
	if s == "" || !isHex(s[0]) && s[0] != ':' && s[0] != '[' {
		return netip.Addr{}
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap()
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr().Unmap()
	}
	// An IPv6 address with a port but without the brackets it should have.
	if i := strings.LastIndexByte(s, ':'); i > 0 {
		if a, err := netip.ParseAddr(s[:i]); err == nil {
			return a.Unmap()
		}
	}
	return netip.Addr{}
}

// cleanAddr drops the port, which changes with every connection of the same
// visitor. A host name stays as it is.
func cleanAddr(s string) string {
	if a := parseAddr(s); a.IsValid() {
		return a.String()
	}
	if s == "-" {
		return ""
	}
	return s
}

// firstAddr returns the first address of an X-Forwarded-For list, "" when s is no
// such list. Every proxy appends the address it saw, so the first is the visitor.
func firstAddr(s string) string {
	for part := range strings.SplitSeq(s, ",") {
		part = strings.TrimSpace(part)
		if a := parseAddr(part); a.IsValid() {
			return a.String()
		}
		if part != "unknown" && part != "-" && part != "" {
			return ""
		}
	}
	return ""
}

// excerpt returns the first n characters of a line to show to somebody. Strangers write
// into a log, so control characters stay out: in a terminal they could hide the line or
// change what is around it.
func excerpt(line string, n int) string {
	line = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, line)
	if utf8.RuneCountInString(line) <= n {
		return line
	}
	return string([]rune(line)[:n])
}
