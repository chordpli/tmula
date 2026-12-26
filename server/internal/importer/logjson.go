package importer

import (
	"encoding/json"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
)

// What the learner looks for in a JSON log line.
const (
	jsonTime = iota
	jsonMethod
	jsonURL
	jsonQuery
	jsonRequest // the whole request line in one string
	jsonStatus
	jsonForwarded
	jsonAddr
	jsonAgent
	jsonUser
	jsonHost
	jsonText // a log line of another kind, wrapped in JSON
	jsonFieldCount
)

// jsonNames are the names under which loggers keep it, the most trustworthy first:
// nginx, Caddy, Traefik, Envoy, the Elastic common schema, Google Cloud, Cloudflare,
// Logstash, pino and what people come up with themselves. Case, "_" and "-" do not
// count and nested objects are joined with dots, so "requestmethod" stands for
// request_method, requestMethod and RequestMethod alike.
var jsonNames = [jsonFieldCount]string{
	jsonTime: `startutc starttime timelocal timeiso8601 timestamp time ts @timestamp datetime date msec
		startlocal edgestarttimestamp receivetimestamp requesttime`,
	jsonMethod: `method requestmethod httpmethod verb request.method req.method http.request.method http.method
		httprequest.requestmethod clientrequestmethod`,
	// Names that carry the query come before those that may not.
	jsonURL: `requesturi request.uri originalurl url.original url uri request.url req.url http.url http.target
		httprequest.requesturl requesturl clientrequesturi xenvoyoriginalpath requestpath path request.path url.path`,
	jsonQuery:   `querystring args query url.query request.query`,
	jsonRequest: `request requestline`,
	jsonStatus: `status statuscode downstreamstatus responsestatus responsecode httpstatus httpstatuscode response
		response.status response.statuscode res.statuscode res.status http.response.statuscode http.statuscode
		httprequest.status edgeresponsestatus originstatus`,
	jsonForwarded: `xforwardedfor httpxforwardedfor requestxforwardedfor forwardedfor request.headers.xforwardedfor
		req.headers.xforwardedfor headers.xforwardedfor http.request.headers.xforwardedfor`,
	jsonAddr: `clientip realip xrealip httpxrealip trueclientip cfconnectingip httpcfconnectingip request.clientip
		client.ip source.ip client.address source.address httprequest.remoteip clienthost clientaddr clientaddress
		client remoteip request.remoteip remoteaddr remoteaddress request.remoteaddr req.remoteaddress req.ip
		downstreamremoteaddress remotehost remote sourceip srcip ip`,
	jsonAgent: `useragent httpuseragent requestuseragent agent ua request.headers.useragent req.headers.useragent
		headers.useragent useragent.original http.useragent http.request.headers.useragent httprequest.useragent
		clientrequestuseragent`,
	jsonUser: `sessionid session.id sid session visitorid userid user.id uid user username user.name remoteuser
		clientusername`,
	// "host" comes last: some loggers mean the machine by it.
	jsonHost: `requesthost request.host clientrequesthost httphost xhostheader http.request.headers.host
		request.headers.host req.headers.host headers.host httprequest.host authority request.authority url.domain
		domainname vhost virtualhost servername host`,
	jsonText: `log message msg textpayload event.original`,
}

// jsonWrappers are objects some platforms put around the fields of the logger; they
// say nothing about what is inside.
var jsonWrappers = map[string]bool{"jsonpayload": true, "fields": true, "attributes": true}

// jsonSlot numbers all the names; those of one field stand next to each other, in
// order of preference.
var (
	jsonSlot  = map[string]int{}
	jsonRange [jsonFieldCount][2]int
)

func init() {
	for field, names := range jsonNames {
		jsonRange[field][0] = len(jsonSlot)
		for _, name := range strings.Fields(names) {
			jsonSlot[name] = len(jsonSlot)
		}
		jsonRange[field][1] = len(jsonSlot)
	}
}

// jsonParser parses logs with one JSON object per line. It walks the text itself
// and only looks at the names it knows; decoding whole lines takes several times as
// long, which is felt with a million of them.
type jsonParser struct {
	text  string
	pos   int
	key   []byte   // names that lead to the current value, joined with dots
	found []string // values by slot, still escaped
}

func newJSONParser() *jsonParser { return &jsonParser{found: make([]string, len(jsonSlot))} }

var (
	errNotJSON  = domain.Tell("it is not valid JSON", "올바른 JSON이 아니에요")
	errNoMethod = domain.Tell(
		"it does not say what was asked for (method, path, uri, url, RequestPath, request)",
		"무엇을 요청했는지 적혀 있지 않아요(method, path, uri, url, RequestPath, request)")
	errNoTime = domain.Tell(
		"it does not say when (time, ts, timestamp, @timestamp, StartUTC)",
		"언제 요청했는지 적혀 있지 않아요(time, ts, timestamp, @timestamp, StartUTC)")
)

func (p *jsonParser) parse(line string) (logRecord, error) {
	rec, inner, err := p.read(line)
	if err != errNoMethod || inner == "" {
		return rec, err
	}
	// Docker and log collectors wrap the line a server wrote.
	inner = strings.TrimSpace(inner)
	if strings.HasPrefix(inner, "{") {
		if rec, _, err := p.read(inner); err == nil {
			return rec, nil
		}
		return logRecord{}, errNoMethod
	}
	if rec, err := (textParser{}).parse(inner); err == nil {
		return rec, nil
	}
	return logRecord{}, errNoMethod
}

// read collects the known names of a line. A line of another kind that is wrapped in
// this one comes back as inner.
func (p *jsonParser) read(line string) (rec logRecord, inner string, err error) {
	// docker compose, kubectl and syslog put something in front.
	open := strings.IndexByte(line, '{')
	if open < 0 {
		return logRecord{}, "", errNotJSON
	}
	p.text, p.pos, p.key = line[open:], 0, p.key[:0]
	clear(p.found)
	if err := p.value(0); err != nil {
		return logRecord{}, "", err
	}
	// Exports of a whole array have a comma behind every object.
	if strings.Trim(p.text[p.pos:], " \t,]") != "" {
		return logRecord{}, "", errNotJSON
	}

	// The request line is what the visitor sent. A path next to it may be what the
	// server made of it: nginx's $uri is /index.html for every page of a
	// single-page app.
	request, ok := p.first(jsonRequest), false
	if rec.method, rec.target, ok = splitRequest(request); !ok {
		rec.method, rec.target = strings.ToUpper(p.first(jsonMethod)), p.first(jsonURL)
		if rec.target == "" {
			rec.target = request // Logstash's name for the path
		}
	}
	if !isMethod(rec.method) || rec.target == "" {
		return logRecord{}, p.first(jsonText), errNoMethod
	}
	if query := strings.TrimPrefix(p.first(jsonQuery), "?"); query != "" && query != "-" && !strings.Contains(rec.target, "?") {
		rec.target += "?" + query
	}
	ok = false
	for slot := jsonRange[jsonTime][0]; slot < jsonRange[jsonTime][1] && !ok; slot++ {
		if v := p.found[slot]; v != "" {
			rec.at, ok = parseTime(v)
		}
	}
	if !ok {
		return logRecord{}, "", errNoTime
	}
	rec.status = leadingStatus(p.first(jsonStatus))
	rec.agent = p.first(jsonAgent)
	rec.user = p.first(jsonUser)
	rec.host = p.first(jsonHost)
	rec.addr, rec.via = cleanAddr(p.first(jsonAddr)), firstAddr(p.first(jsonForwarded))
	return rec, "", nil
}

// first returns the preferred value of a field that says something.
func (p *jsonParser) first(field int) string {
	for slot := jsonRange[field][0]; slot < jsonRange[field][1]; slot++ {
		v := p.found[slot]
		if v == "" || v == "-" || v == "null" {
			continue
		}
		if strings.IndexByte(v, '\\') >= 0 {
			var plain string
			if json.Unmarshal([]byte(`"`+v+`"`), &plain) != nil {
				continue
			}
			v = plain
		}
		return v
	}
	return ""
}

// value reads the JSON value at pos. The first value under a name counts, so a
// header that is logged as a list gives its first entry.
func (p *jsonParser) value(depth int) error {
	const tooDeep = 40
	switch c := p.next(); {
	case c == '{' && depth < tooDeep:
		return p.object(depth)
	case c == '[' && depth < tooDeep:
		p.pos++
		for {
			switch p.next() {
			case ']':
				p.pos++
				return nil
			case ',':
				p.pos++
			default:
				if err := p.value(depth + 1); err != nil {
					return err
				}
			}
		}
	case c == '"':
		s, err := p.str()
		p.keep(s)
		return err
	case c >= '0' && c <= '9', c == '-', c == 't', c == 'f', c == 'n':
		from := p.pos
		for p.pos < len(p.text) && strings.IndexByte(",]} \t", p.text[p.pos]) < 0 {
			p.pos++
		}
		p.keep(p.text[from:p.pos])
		return nil
	}
	return errNotJSON
}

func (p *jsonParser) object(depth int) error {
	p.pos++
	for {
		switch p.next() {
		case '}':
			p.pos++
			return nil
		case ',':
			p.pos++
			continue
		case '"':
		default:
			return errNotJSON
		}
		name, err := p.str()
		if err != nil {
			return err
		}
		if p.next() != ':' {
			return errNotJSON
		}
		p.pos++
		outer := len(p.key)
		if outer > 0 {
			p.key = append(p.key, '.')
		}
		for i := 0; i < len(name); i++ {
			switch c := name[i]; {
			case c == '_', c == '-':
			case c >= 'A' && c <= 'Z':
				p.key = append(p.key, c|0x20)
			default:
				p.key = append(p.key, c)
			}
		}
		if jsonWrappers[string(p.key)] {
			p.key = p.key[:outer]
		}
		if err := p.value(depth + 1); err != nil {
			return err
		}
		p.key = p.key[:outer]
	}
}

func (p *jsonParser) keep(v string) {
	if slot, ok := jsonSlot[string(p.key)]; ok && p.found[slot] == "" {
		p.found[slot] = v
	}
}

// next skips white space and returns the character at pos, 0 at the end.
func (p *jsonParser) next() byte {
	for ; p.pos < len(p.text); p.pos++ {
		if c := p.text[p.pos]; c != ' ' && c != '\t' {
			return c
		}
	}
	return 0
}

// str reads the string at pos and returns what is between the quotes, still
// escaped.
func (p *jsonParser) str() (string, error) {
	p.pos++
	for from := p.pos; p.pos < len(p.text); p.pos++ {
		switch p.text[p.pos] {
		case '\\':
			p.pos++
		case '"':
			p.pos++
			return p.text[from : p.pos-1], nil
		}
	}
	return "", errNotJSON
}
