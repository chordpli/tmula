// Package fill adds to a learned journey what an access log cannot contain: the
// bodies of its requests and the login behind them. Both come from the browser's
// "Copy as cURL", which every developer has at hand: copy the requests once while
// clicking through the journey, paste them, and each finds its own step.
package fill

import (
	"encoding/base64"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/chordpli/tmula/server/internal/domain"
)

// Request is one request out of the pasted text.
type Request struct {
	Method  string
	URL     string
	Headers map[string]string
	Body    string
	// Unusable says why the request cannot be replayed, for example because it
	// uploads a file. Empty for all others.
	Unusable domain.Text
}

// Parse reads one or more curl commands, as Chrome, Edge, Firefox, Safari and
// Postman copy them, in the notation of a Unix shell or of the Windows prompt.
func Parse(text string) ([]Request, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return nil, errNothing
	}
	split := shellWords
	if windowsStyle.MatchString(text) {
		split = windowsWords
	}
	commands, err := split(text)
	if err != nil {
		return nil, err
	}
	var out []Request
	for _, words := range commands {
		for len(words) > 0 && !isCurl(words[0]) {
			words = words[1:] // a prompt, "sudo", "time", ...
		}
		if len(words) == 0 {
			continue
		}
		r, err := readCurl(words[1:])
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		if strings.Contains(text, "Invoke-WebRequest") || strings.Contains(text, "fetch(") {
			return nil, errOtherCopy
		}
		return nil, errNoCurl
	}
	return out, nil
}

func isCurl(word string) bool {
	w := strings.ToLower(word)
	return w == "curl" || w == "curl.exe" || strings.HasSuffix(w, "/curl")
}

// valueFlags are curl's options that take a value, by their long name. An option
// that is missing here would have its value taken for the URL.
var valueFlags = func() map[string]bool {
	m := make(map[string]bool)
	for _, f := range strings.Fields(`request header data data-ascii data-raw data-binary data-urlencode json url
		user user-agent referer cookie form form-string oauth2-bearer url-query
		cookie-jar output output-dir max-time connect-timeout cacert capath cert cert-type key key-type pass ciphers
		tls-max tls13-ciphers curves crlfile pinnedpubkey retry retry-delay retry-max-time write-out proxy proxy-user
		proxy-header preproxy noproxy socks4 socks4a socks5 socks5-hostname resolve connect-to interface local-port
		limit-rate rate range upload-file config dump-header max-redirs max-filesize unix-socket abstract-unix-socket
		dns-servers doh-url keepalive-time speed-limit speed-time time-cond trace trace-ascii stderr aws-sigv4
		delegation service-name parallel-max expect100-timeout happy-eyeballs-timeout-ms continue-at quote variable
		alt-svc hsts engine netrc-file proto proto-default proto-redir request-target haproxy-clientip`) {
		m[f] = true
	}
	return m
}()

var shortFlags = map[byte]string{
	'X': "request", 'H': "header", 'd': "data", 'F': "form", 'u': "user", 'A': "user-agent", 'e': "referer",
	'b': "cookie", 'c': "cookie-jar", 'o': "output", 'm': "max-time", 'w': "write-out", 'x': "proxy", 'T': "upload-file",
	'K': "config", 'D': "dump-header", 'E': "cert", 'C': "continue-at", 'Q': "quote", 'r': "range", 'y': "speed-time",
	'Y': "speed-limit", 'z': "time-cond", 'U': "proxy-user", 'P': "ftp-port", 't': "telnet-option",
	'G': "get", 'I': "head",
}

// readCurl interprets the words after "curl".
func readCurl(words []string) (Request, error) {
	r := Request{Headers: make(map[string]string)}
	var data []string
	var asJSON, inQuery bool

	option := func(name, value string) {
		switch name {
		case "request":
			r.Method = strings.ToUpper(value)
		case "url":
			r.URL = value
		case "header":
			if k, v, ok := strings.Cut(value, ":"); ok && strings.TrimSpace(k) != "" {
				r.set(strings.TrimSpace(k), strings.TrimSpace(v))
			}
		case "user":
			r.set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(value)))
		case "oauth2-bearer":
			r.set("Authorization", "Bearer "+value)
		case "user-agent":
			r.set("User-Agent", value)
		case "referer":
			r.set("Referer", value)
		case "cookie":
			if strings.Contains(value, "=") { // without one it names a cookie file
				r.set("Cookie", value)
			}
		case "data", "data-ascii", "data-binary":
			if strings.HasPrefix(value, "@") {
				r.Unusable = domain.Text{domain.English: "its body is in the file " + value[1:], domain.Korean: "본문이 " + value[1:] + " 파일에 있어요"}
				return
			}
			data = append(data, value)
		case "data-raw":
			data = append(data, value)
		case "json":
			asJSON = true
			data = append(data, value)
		case "data-urlencode":
			data = append(data, urlencode(value))
		case "form", "form-string", "upload-file":
			r.Unusable = domain.Text{domain.English: "it uploads a form or a file", domain.Korean: "파일이나 폼을 올리는 요청이에요"}
			if r.Method == "" {
				r.Method = "POST"
			}
		case "get":
			inQuery = true
		case "head":
			r.Method = "HEAD"
		}
	}

	var bare []string
	for i := 0; i < len(words); i++ {
		w := words[i]
		next := func() string {
			if i+1 < len(words) {
				i++
				return words[i]
			}
			return ""
		}
		switch {
		case strings.HasPrefix(w, "--"):
			name, value, attached := strings.Cut(w[2:], "=")
			if valueFlags[name] && !attached {
				value = next()
			}
			option(name, value)
		case strings.HasPrefix(w, "-") && len(w) > 1:
			// "-sSX POST" and "-XPOST": flags may share a dash, and the last one may
			// carry its value.
			for at := 1; at < len(w); at++ {
				name := shortFlags[w[at]]
				if !valueFlags[name] && name != "ftp-port" && name != "telnet-option" {
					option(name, "")
					continue
				}
				value := w[at+1:]
				if value == "" {
					value = next()
				}
				option(name, value)
				break
			}
		default:
			bare = append(bare, w)
		}
	}
	for _, w := range bare {
		if r.URL == "" || (strings.Contains(w, "://") && !strings.Contains(r.URL, "://")) {
			r.URL = w
		}
	}
	if r.URL == "" {
		return Request{}, errNoAddress
	}
	if !strings.Contains(r.URL, "://") {
		r.URL = "http://" + r.URL // what curl does
	}

	sep := "&"
	if asJSON {
		sep = ""
	}
	r.Body = strings.Join(data, sep)
	if inQuery && r.Body != "" {
		join := "?"
		if strings.Contains(r.URL, "?") {
			join = "&"
		}
		r.URL, r.Body = r.URL+join+r.Body, ""
	}
	if r.Method == "" {
		r.Method = "GET"
		if len(data) > 0 && !inQuery {
			r.Method = "POST"
		}
	}
	if r.Body != "" && r.header("Content-Type") == "" {
		kind := "application/x-www-form-urlencoded"
		if asJSON {
			kind = "application/json"
		}
		r.set("Content-Type", kind)
	}
	return r, nil
}

// set stores a header under one spelling: browsers write "content-type", people
// "Content-Type".
func (r *Request) set(name, value string) {
	for have := range r.Headers {
		if strings.EqualFold(have, name) {
			delete(r.Headers, have)
		}
	}
	r.Headers[name] = value
}

func (r *Request) header(name string) string {
	for have, v := range r.Headers {
		if strings.EqualFold(have, name) {
			return v
		}
	}
	return ""
}

// urlencode follows --data-urlencode: "text", "=text" or "name=text".
func urlencode(value string) string {
	name, text, ok := strings.Cut(value, "=")
	if !ok {
		return url.QueryEscape(value)
	}
	if name == "" {
		return url.QueryEscape(text)
	}
	return name + "=" + url.QueryEscape(text)
}

var (
	errNothing = domain.Tell("nothing was pasted", "붙여 넣은 내용이 없어요")
	errNoCurl  = domain.Tell(
		`there is no curl command in this text. Paste what "Copy as cURL" gave you`,
		`붙인 글에 curl 명령이 없어요. "cURL로 복사"한 것을 그대로 붙여 넣으세요`)
	errOtherCopy = domain.Tell(
		`choose "Copy as cURL" instead: what the browser copies for PowerShell or as fetch leaves the cookies out`,
		`"cURL로 복사"를 골라 주세요. PowerShell이나 fetch로 복사하면 쿠키가 빠져요`)
	errNoAddress = domain.Tell(
		"one of the curl commands has no address. Copy all of it",
		"주소가 없는 curl 명령이 있어요. 처음부터 끝까지 다시 복사하세요")
	errOpenQuote = domain.Tell(
		"the command is cut off. Copy all of it",
		"명령이 중간에서 끊겼어요. 처음부터 끝까지 다시 복사하세요")
)

// words collects the words of one or more commands.
type words struct {
	commands [][]string
	current  []string
	word     strings.Builder
	open     bool // a word has begun, possibly an empty one: ''
}

func (w *words) add(s string) { w.word.WriteString(s); w.open = true }

func (w *words) endWord() {
	if w.open {
		w.current = append(w.current, w.word.String())
		w.word.Reset()
		w.open = false
	}
}

func (w *words) endCommand() {
	w.endWord()
	if len(w.current) > 0 {
		w.commands = append(w.commands, w.current)
		w.current = nil
	}
}

// shellWords splits text the way a Unix shell does, as far as copied commands need
// it: quotes, $'...' (Chrome uses it for bodies with a quote or a line break in
// them), line continuations, comments, and ";" or "&" between commands.
func shellWords(text string) ([][]string, error) {
	var w words
	for i := 0; i < len(text); {
		c := text[i]
		rest := text[i+1:]
		switch {
		case c == '\'':
			end := strings.IndexByte(rest, '\'')
			if end < 0 {
				return nil, errOpenQuote
			}
			w.add(rest[:end])
			i += end + 2
		case c == '$' && strings.HasPrefix(rest, "'"):
			s, n, err := ansiQuoted(text[i+2:])
			if err != nil {
				return nil, err
			}
			w.add(s)
			i += 2 + n
		case c == '"':
			s, n, err := doubleQuoted(rest)
			if err != nil {
				return nil, err
			}
			w.add(s)
			i += 1 + n
		case c == '\\':
			switch {
			case rest == "":
				i++
			case rest[0] == '\n':
				i += 2
			default:
				_, n := utf8.DecodeRuneInString(rest)
				w.add(rest[:n])
				i += 1 + n
			}
		case c == '\n', c == ';', c == '&', c == '|':
			w.endCommand()
			i++
		case c == ' ', c == '\t':
			w.endWord()
			i++
		case c == '#' && !w.open:
			end := strings.IndexByte(rest, '\n')
			if end < 0 {
				end = len(rest)
			}
			i += 1 + end
		default:
			w.add(text[i : i+1])
			i++
		}
	}
	w.endCommand()
	return w.commands, nil
}

// doubleQuoted reads up to the closing quote and returns the text and the length
// it took, quote included.
func doubleQuoted(s string) (string, int, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '"':
			return b.String(), i + 1, nil
		case s[i] == '\\' && i+1 < len(s) && s[i+1] == '\n':
			i++
		case s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\"\\$`", s[i+1]) >= 0:
			i++
			b.WriteByte(s[i])
		default:
			b.WriteByte(s[i])
		}
	}
	return "", 0, errOpenQuote
}

var ansiEscapes = map[byte]string{
	'n': "\n", 't': "\t", 'r': "\r", 'a': "\a", 'b': "\b", 'e': "\x1b", 'E': "\x1b", 'f': "\f", 'v': "\v",
	'\\': "\\", '\'': "'", '"': "\"", '?': "?",
}

// ansiQuoted reads the inside of $'...'.
func ansiQuoted(s string) (string, int, error) {
	var b strings.Builder
	number := func(at, digits, base int) (uint64, int) {
		n := 0
		for n < digits && at+n < len(s) && isDigit(s[at+n], base) {
			n++
		}
		v, _ := strconv.ParseUint(s[at:at+n], base, 32)
		return v, n
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			return b.String(), i + 1, nil
		}
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		c := s[i]
		if plain, ok := ansiEscapes[c]; ok {
			b.WriteString(plain)
			continue
		}
		switch {
		case c == 'x':
			v, n := number(i+1, 2, 16)
			b.WriteByte(byte(v))
			i += n
		case c == 'u' || c == 'U':
			digits := 4
			if c == 'U' {
				digits = 8
			}
			v, n := number(i+1, digits, 16)
			i += n
			// Chrome writes characters beyond the basic plane as two halves.
			if v >= 0xD800 && v < 0xDC00 && strings.HasPrefix(s[i+1:], `\u`) {
				low, m := number(i+3, 4, 16)
				if low >= 0xDC00 && low < 0xE000 {
					v = 0x10000 + (v-0xD800)<<10 + (low - 0xDC00)
					i += 2 + m
				}
			}
			b.WriteRune(rune(v))
		case c >= '0' && c <= '7':
			v, n := number(i, 3, 8)
			b.WriteByte(byte(v))
			i += n - 1
		default:
			b.WriteByte('\\')
			b.WriteByte(c)
		}
	}
	return "", 0, errOpenQuote
}

func isDigit(c byte, base int) bool {
	switch {
	case c >= '0' && c <= '9':
		return int(c-'0') < base
	case base == 16:
		return (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
	}
	return false
}

// windowsStyle recognizes "Copy as cURL (cmd)": arguments in ^"...^" or lines that
// go on after a caret.
var windowsStyle = regexp.MustCompile(`(?m)\bcurl(\.exe)?\s+\^"|\s\^$`)

// windowsWords undoes the two layers of quoting in a command for the Windows
// prompt: the prompt's own carets, and then the quotes and backslashes of the
// program's arguments.
func windowsWords(text string) ([][]string, error) {
	const between = '\x00' // stands for "&", which separates commands
	var b strings.Builder
	quoted := false
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == '"':
			quoted = !quoted
			b.WriteByte(c)
		case c == '^' && !quoted:
			if i+1 < len(text) && text[i+1] == '\n' {
				i++ // the line goes on, and its first character is taken as it is
			}
			if i+1 < len(text) {
				i++
				b.WriteByte(text[i])
			}
		case (c == '&' || c == '\n') && !quoted:
			b.WriteByte(between)
		default:
			b.WriteByte(c)
		}
	}

	var w words
	quoted = false
	s := b.String()
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\'):
			i++
			w.add(s[i : i+1])
		case c == '"':
			quoted = !quoted
			w.add("")
		case quoted:
			w.add(s[i : i+1])
		case c == between:
			w.endCommand()
		case c == ' ' || c == '\t' || c == '\n':
			w.endWord()
		default:
			w.add(s[i : i+1])
		}
	}
	if quoted {
		return nil, errOpenQuote
	}
	w.endCommand()
	return w.commands, nil
}

// String names a request without its host and query: "POST /cart".
func (r Request) String() string {
	name := r.Method + " " + r.URL
	if u, err := url.Parse(r.URL); err == nil {
		path := u.EscapedPath()
		if path == "" {
			path = "/"
		}
		name = r.Method + " " + path
	}
	return name
}
