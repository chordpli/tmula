package load

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"text/template"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/mask"
)

const (
	HeaderRunID      = "X-Tmula-Run-ID"
	HeaderScenarioID = "X-Tmula-Scenario-ID"
	HeaderNodeID     = "X-Tmula-Node-ID"
	HeaderSessionID  = "X-Tmula-Session-ID"
)

// Response is the protocol-agnostic result of one call to the system under test.
type Response struct {
	StatusCode int
	LatencyMs  float64
	Body       []byte
	// SetCookie carries the response's Set-Cookie header values (one per cookie).
	// It is populated only where a caller needs it (signing in, where the session may be
	// a cookie); the hot request path leaves it nil so a high-volume run does not retain
	// cookie strings per response.
	SetCookie []string
	// Login is the path of the login page at which the request ended up, if it had not asked for it.
	Login string
	// Next is the address the server sent the visitor on to, if that is where they are
	// going anyway; see RenderedRequest.Next.
	Next string
	// Sent is set along with an error if the request went out all the same: the server may
	// have done what it was asked to, and nobody heard of it.
	Sent bool
	// More is how many redirects were followed. The target had to answer each request on the
	// way, so to it this was more than one.
	More int
	// secrets are those that went out with the request, for Answer. Only a refusal has them.
	secrets []string
}

// RequestCorrelation identifies the synthetic traffic in downstream logs and
// traces. The REST adapter turns these fields into X-Tmula-* headers.
type RequestCorrelation struct {
	RunID      domain.ID
	ScenarioID domain.ID
	NodeID     domain.ID
	SessionID  string
}

// RenderedRequest is a concrete request produced from an API template after
// variable substitution, ready for an adapter to send.
type RenderedRequest struct {
	Method      string
	URL         string
	Headers     map[string]string
	Body        []byte
	Correlation RequestCorrelation
	// Jar holds the cookies of the visit the request belongs to; nil for a request
	// outside of any visit.
	Jar http.CookieJar
	// SkipTLSVerify accepts any certificate.
	SkipTLSVerify bool
	// Next, when set, tells whether a request is the one that comes next in the visit. A
	// redirect to it is not followed, or the server would get it twice.
	Next func(method, url string) bool
	// Again, when set, is asked before every request that goes out on top of this one, for
	// example to follow a redirect. It can take its time, and an error ends it all.
	Again func(ctx context.Context) error
	// Whole asks for the whole body, because there are values in it to go on with. Otherwise
	// the beginning has to do.
	Whole bool
	// vars are the values it was filled in with.
	vars map[string]string
}

// ErrNotSent marks a request that never left this machine because it ran out of
// ports or open files. It says nothing about the target.
var ErrNotSent = errors.New("this machine could not open another connection")

func outOfConnections(err error) bool {
	for _, no := range []syscall.Errno{syscall.EADDRNOTAVAIL, syscall.EMFILE, syscall.ENFILE, syscall.ENOBUFS} {
		if errors.Is(err, no) {
			return true
		}
	}
	return false
}

// Adapter sends a rendered request to the system under test. REST is the first
// implementation; gRPC/WS can implement the same interface later.
type Adapter interface {
	Protocol() domain.Protocol
	Send(ctx context.Context, req RenderedRequest) (Response, error)
}

// Render substitutes variables into an API template's path, headers and payload
// using Go text/template syntax (e.g. {{.token}}). The credential is exposed as
// the "subject" and "token" variables in addition to vars.
func Render(tmpl domain.APITemplate, baseURL string, cred domain.Credential, vars map[string]string) (RenderedRequest, error) {
	ctx := make(map[string]string, len(vars)+2)
	for k, v := range vars {
		ctx[k] = v
	}
	// Only a real credential may take these two names. Setting them to "" without
	// one would overwrite a token the visit itself captured under the obvious name,
	// and every request after the login would be sent without it.
	for name, value := range map[string]string{"subject": cred.Subject, "token": cred.Secret} {
		if _, taken := ctx[name]; value != "" || !taken {
			ctx[name] = value
		}
	}

	path, err := apply("path", tmpl.Path, ctx)
	if err != nil {
		return RenderedRequest{}, err
	}
	headers := make(map[string]string, len(tmpl.Headers))
	for k, v := range withLogin(tmpl, cred) {
		hv, err := apply("header:"+k, v, ctx)
		if err != nil {
			return RenderedRequest{}, err
		}
		headers[k] = hv
	}
	var body []byte
	if tmpl.PayloadTemplate != "" {
		b, err := apply("payload", keepTypes(tmpl.PayloadTemplate, ctx), ctx)
		if err != nil {
			return RenderedRequest{}, err
		}
		body = []byte(b)
		if kind := domain.ContentType(headers, b); kind != "" && len(b) > 0 && !has(headers, "Content-Type") {
			headers["Content-Type"] = kind
		}
	}

	return RenderedRequest{
		Method:  tmpl.Method,
		URL:     strings.TrimRight(baseURL, "/") + path,
		Headers: headers,
		Body:    body,
		vars:    ctx,
	}, nil
}

// withLogin is what a step has for headers, given who sends it. A token that is one of their
// cookies goes back as that.
func withLogin(tmpl domain.APITemplate, cred domain.Credential) map[string]string {
	if len(tmpl.OwnLogin) == 0 || cred.Secret == "" {
		return tmpl.Headers
	}
	out := make(map[string]string, len(tmpl.Headers)+len(tmpl.OwnLogin))
	maps.Copy(out, tmpl.Headers)
	for name, value := range tmpl.OwnLogin {
		maps.DeleteFunc(out, func(written, _ string) bool { return strings.EqualFold(written, name) })
		if !cred.InCookie || strings.EqualFold(name, "Cookie") {
			out[name] = value
		}
	}
	return out
}

func has(headers map[string]string, name string) bool {
	for k := range headers {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

// TemplateFuncs is the function set request templates render with, exported so
// template lint/guard helpers (e.g. the importer's placeholder guard) parse with
// exactly the run path's functions. basicAuth encodes an RFC 7617 Authorization
// value from a username+password credential row, opening the http-basic route:
// "Basic {{basicAuth .subject .token}}". uuid returns a new id at every use, for
// what must not repeat between requests, such as an idempotency key.
func TemplateFuncs() template.FuncMap {
	return template.FuncMap{
		"basicAuth": func(user, pass string) string {
			return base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
		},
		"uuid": newUUID,
	}
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails since Go 1.24
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func apply(name, text string, ctx map[string]string) (string, error) {
	if !strings.Contains(text, "{{") {
		return text, nil
	}
	t, err := template.New(name).Option("missingkey=error").Funcs(TemplateFuncs()).Parse(text)
	if err != nil {
		return "", fmt.Errorf("load: parse template %s: %w", name, err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, ctx); err != nil {
		return "", fmt.Errorf("load: render template %s: %w", name, err)
	}
	return buf.String(), nil
}

const (
	// maxResponseBytes bounds how much of a response body is read, so a hostile or
	// buggy system under test cannot keep a visitor forever.
	maxResponseBytes = 8 << 20 // 8 MiB
	// glanceBytes is how much of it is kept when nobody needs the values in it. With
	// thousands of visitors at once, whole pages would fill the memory.
	glanceBytes = 64 << 10
)

// RESTAdapter sends rendered requests over HTTP.
type RESTAdapter struct {
	client *http.Client
	// trusting is a copy of client that accepts any certificate, made when the
	// first run asks for it.
	trusting func() *http.Client
}

// NewRESTAdapter builds a REST adapter with the given per-request timeout.
//
// Some defaults of net/http are wrong for a load generator and are replaced:
//
//   - It keeps only two idle connections per host. Beyond two visitors nearly
//     every request would open and close its own TCP (and TLS) connection, which
//     adds handshake time to the target's latency and, a few hundred requests per
//     second later, runs this machine out of ports. Those failures would then be
//     reported as the target's.
//   - It waits 30 s for a connection. A server that accepts nothing for five
//     seconds is not going to, and the user is watching.
//   - It follows redirects anywhere. The allowlist is checked against the URL the
//     journey asked for, so a redirect could carry the load to a host the user
//     never allowed, such as production. See sameHostRedirects.
//   - With HTTP/2 it puts a thousand visitors on one or two connections, where they
//     wait for each other. Real ones come with a connection of their own.
//   - It hides that a server hung up on a request. See watcher.
func NewRESTAdapter(timeout time.Duration) *RESTAdapter {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 0 // no limit across hosts; the per-host one below decides
	tr.MaxIdleConnsPerHost = MaxVisitors
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetHTTP1(true)
	tr.TLSClientConfig, tr.TLSNextProto = nil, nil // the default transport has put HTTP/2 there
	dialer := &net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := dialer.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &line{Conn: c}, nil
	}
	client := &http.Client{Timeout: timeout, Transport: tr}
	return &RESTAdapter{client: client, trusting: sync.OnceValue(func() *http.Client {
		c := *client
		t := tr.Clone()
		if t.TLSClientConfig == nil {
			t.TLSClientConfig = &tls.Config{}
		}
		t.TLSClientConfig.InsecureSkipVerify = true // the user asked for it, see TargetEnv
		c.Transport = t
		return &c
	})}
}

// dialTimeout bounds how long opening a connection may take.
const dialTimeout = 5 * time.Second

// maxRedirects matches net/http's own limit.
const maxRedirects = 10

// sameHostRedirects follows a redirect only while it stays on the host the
// request was allowed for. A redirect that leaves it is not an error: the 3xx
// itself is the answer the journey step gets.
func sameHostRedirects(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	from := via[0].URL
	if !strings.EqualFold(req.URL.Hostname(), from.Hostname()) {
		return http.ErrUseLastResponse
	}
	// Another port is another server. Like a browser, don't hand it the login. And over http
	// everybody on the way can read along. The usual step from http to https is no such change.
	other, open := req.URL.Port() != from.Port(), from.Scheme == "https" && req.URL.Scheme == "http"
	for name := range req.Header {
		if (open || other && name != "Cookie") && mask.Sensitive(name) {
			req.Header.Del(name)
		}
	}
	return nil
}

// Protocol reports the protocol this adapter handles.
func (a *RESTAdapter) Protocol() domain.Protocol { return domain.ProtocolREST }

// Send performs the HTTP request and measures wall-clock latency from sending it
// to receiving the last byte, which is what a visitor waits for. A non-2xx
// status is returned as a Response (not an error); only transport failures
// (DNS, connection, timeout) return an error. The time spent on a failed request
// is returned too: a request that hung for 30 s must not be recorded as 0 ms.
func (a *RESTAdapter) Send(ctx context.Context, r RenderedRequest) (Response, error) {
	var bodyReader io.Reader
	if len(r.Body) > 0 {
		bodyReader = bytes.NewReader(r.Body)
	}
	w := &watcher{again: r.Again}
	req, err := http.NewRequestWithContext(w.watch(ctx), r.Method, r.URL, bodyReader)
	if err != nil {
		return Response{}, fmt.Errorf("load: build request: %w", withoutAddress(err))
	}
	for k, v := range r.Headers {
		req.Header.Set(k, v)
	}
	setCorrelationHeaders(req.Header, r.Correlation)

	client := *a.client // the copy shares the transport, and so the connections
	if r.SkipTLSVerify {
		client = *a.trusting()
	}
	if r.Jar != nil {
		dropReplaced(r.Jar, req)
		client.Jar = r.Jar
	}
	next := ""
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := sameHostRedirects(req, via); err != nil {
			return err
		}
		if r.Next != nil && r.Next(req.Method, req.URL.String()) {
			next = req.URL.String()
			return http.ErrUseLastResponse
		}
		return w.moved(req.Context())
	}

	start := time.Now()
	elapsed := func() float64 { return float64((time.Since(start) - w.waited).Microseconds()) / 1000.0 }
	resp, err := client.Do(req)
	err = withoutAddress(err)
	if err != nil && outOfConnections(err) {
		return Response{}, fmt.Errorf("load: send: %w: %w", ErrNotSent, err)
	}
	if err != nil {
		return Response{LatencyMs: elapsed(), Sent: w.wentOut(), More: w.moves}, fmt.Errorf("load: send: %w", err)
	}
	defer resp.Body.Close()

	keep := int64(glanceBytes)
	if r.Whole {
		keep = maxResponseBytes
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, keep))
	if err == nil {
		_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes-keep))
	}
	if err != nil {
		return Response{StatusCode: resp.StatusCode, LatencyMs: elapsed(), Sent: true, More: w.moves}, fmt.Errorf("load: read body: %w", err)
	}
	if w.hungUp() {
		return Response{LatencyMs: elapsed(), Sent: true, More: w.moves}, fmt.Errorf("load: send: %w", errDropped)
	}
	out := Response{
		StatusCode: resp.StatusCode,
		LatencyMs:  elapsed(),
		Body:       body,
		SetCookie:  cookiesSet(resp),
		Login:      sentToLogin(req, resp),
		Next:       next,
		More:       w.moves,
	}
	if out.StatusCode >= 400 {
		out.secrets = secretsIn(r)
	}
	return out, nil
}

// withoutAddress takes the address off an error of net/http. It is known anyway, and there
// may be a password in it.
func withoutAddress(err error) error {
	if named := (*url.Error)(nil); errors.As(err, &named) {
		return named.Err
	}
	return err
}

// cookiesSet lists the cookies the server set on the way to an answer, the last ones first.
// A login page sets the session and sends the visitor on, all in one answer.
func cookiesSet(resp *http.Response) []string {
	var out []string
	for ; resp != nil; resp = resp.Request.Response {
		out = append(out, resp.Header.Values("Set-Cookie")...)
	}
	return out
}

func setCorrelationHeaders(h http.Header, c RequestCorrelation) {
	setHeaderIfSafe(h, HeaderRunID, string(c.RunID))
	setHeaderIfSafe(h, HeaderScenarioID, string(c.ScenarioID))
	setHeaderIfSafe(h, HeaderNodeID, string(c.NodeID))
	setHeaderIfSafe(h, HeaderSessionID, c.SessionID)
}

func setHeaderIfSafe(h http.Header, key, value string) {
	if value == "" || strings.ContainsAny(value, "\r\n") {
		return
	}
	// A step can be called get_결제, but not every server takes more than ASCII in a header.
	var ascii strings.Builder
	for _, c := range []byte(value) {
		if c < 0x80 {
			ascii.WriteByte(c)
		} else {
			fmt.Fprintf(&ascii, "%%%02X", c)
		}
	}
	h.Set(key, ascii.String())
}
