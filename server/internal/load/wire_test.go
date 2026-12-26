package load

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/safety"
)

// hangUp closes the connection of a request without an answer, as a server does whose
// handler has crashed.
func hangUp(w http.ResponseWriter) {
	c, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		_ = c.Close()
	}
}

// TestADroppedRequestIsAFailure: a server hung up on every fourth GET, net/http sent them
// again without a word, and the answer was "It held".
func TestADroppedRequestIsAFailure(t *testing.T) {
	t.Parallel()
	const visitors, each = 8, 50
	send := func(t *testing.T, a *RESTAdapter, url string, again func(context.Context) error) (failed int) {
		var mu sync.Mutex
		var wg sync.WaitGroup
		for range visitors {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range each {
					resp, err := a.Send(context.Background(), RenderedRequest{Method: http.MethodGet, URL: url, Again: again})
					if err == nil && resp.StatusCode == http.StatusOK {
						continue
					}
					mu.Lock()
					if failed++; !errors.Is(err, errDropped) && !errors.Is(err, io.EOF) && !strings.Contains(err.Error(), "reset") {
						t.Errorf("%d %v", resp.StatusCode, err)
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		return failed
	}

	t.Run("on purpose", func(t *testing.T) {
		t.Parallel()
		var came, dropped, again atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if came.Add(1)%4 == 0 {
				dropped.Add(1)
				hangUp(w)
				return
			}
			time.Sleep(time.Millisecond)
		}))
		defer srv.Close()
		failed := send(t, NewRESTAdapter(5*time.Second), srv.URL, func(context.Context) error { again.Add(1); return nil })
		// Not every one is found: a connection has to prove first that the server keeps it.
		if failed < visitors*each/8 {
			t.Errorf("the server hung up %d times, but only %d of %d requests count as failed", dropped.Load(), failed, visitors*each)
		}
		if got := came.Load() - visitors*each; again.Load() != got {
			t.Errorf("%d requests went out on top, but we know of %d", got, again.Load())
		}
	})

	// These have done nothing wrong, and net/http is right to try again.
	t.Run("a server that closes after every answer", func(t *testing.T) {
		t.Parallel()
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				go func() {
					defer c.Close()
					buf := make([]byte, 4096)
					if n, _ := c.Read(buf); n > 0 {
						_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok") // and no word about closing
					}
				}()
			}
		}()
		if failed := send(t, NewRESTAdapter(5*time.Second), "http://"+l.Addr().String(), nil); failed > 0 {
			t.Errorf("%d of %d requests count as failed", failed, visitors*each)
		}
	})
	t.Run("a server that closes what nobody uses", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		srv.Config.IdleTimeout = 1100 * time.Millisecond
		srv.Start()
		defer srv.Close()
		a := NewRESTAdapter(5 * time.Second)
		for i := range 5 {
			if _, err := a.Send(context.Background(), RenderedRequest{Method: http.MethodGet, URL: srv.URL}); err != nil {
				t.Errorf("request %d: %v", i, err)
			}
			if i%2 == 1 {
				time.Sleep(srv.Config.IdleTimeout - 2*time.Millisecond)
			}
		}
	})
}

// TestEveryVisitorHasAConnection: over HTTP/2 a crowd shares one connection, and waits for
// itself.
func TestEveryVisitorHasAConnection(t *testing.T) {
	t.Parallel()
	var conns atomic.Int64
	const crowd = 30
	var here sync.WaitGroup
	here.Add(crowd)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		here.Done()
		here.Wait() // all of them are here at once
		_, _ = io.WriteString(w, r.Proto)
	}))
	srv.EnableHTTP2 = true
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.StartTLS()
	defer srv.Close()
	a := NewRESTAdapter(10 * time.Second)
	var wg sync.WaitGroup
	for range crowd {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := a.Send(context.Background(), RenderedRequest{Method: http.MethodGet, URL: srv.URL, SkipTLSVerify: true})
			if err != nil || string(resp.Body) != "HTTP/1.1" {
				t.Errorf("%q %v", resp.Body, err)
			}
		}()
	}
	wg.Wait()
	if n := conns.Load(); n != crowd {
		t.Errorf("%d visitors came on %d connections", crowd, n)
	}
}

// lineOf finds our own connection below the encryption.
func TestLineOf(t *testing.T) {
	plain := &line{}
	if lineOf(plain) != plain || lineOf(tls.Client(plain, &tls.Config{})) != plain || lineOf(&net.TCPConn{}) != nil {
		t.Error("the connection got lost")
	}
}

// TestALongAnswerIsNotKept: thousands of visitors at once would fill the memory with pages
// nobody looks at. A value to go on with may still be anywhere in it.
func TestALongAnswerIsNotKept(t *testing.T) {
	t.Parallel()
	long := `{"pad":"` + strings.Repeat("x", 3*glanceBytes) + `","id":"17"}`
	var asked sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Store(r.URL.Path, true)
		_, _ = io.WriteString(w, long)
	}))
	defer srv.Close()
	r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, map[domain.ID]domain.APITemplate{
		"look": {ID: "look", Method: "GET", Path: "/look"},
		"add":  {ID: "add", Method: "POST", Path: "/add", Extract: map[string]string{"id": "$.id"}},
		"pay":  {ID: "pay", Method: "POST", Path: "/pay/{{.id}}"},
	})
	var kept []int
	walk(t, r, []domain.ID{"look", "add", "pay"}, func(sr StepResult) {
		if sr.Failed() {
			t.Errorf("%s: %d %v", sr.NodeID, sr.Resp.StatusCode, sr.Err)
		}
		kept = append(kept, len(sr.Resp.Body))
	})
	if fmt.Sprint(kept) != fmt.Sprint([]int{glanceBytes, len(long), glanceBytes}) {
		t.Errorf("kept %v bytes", kept)
	}
	if _, ok := asked.Load("/pay/17"); !ok {
		t.Error("the value behind the first part of the answer is lost")
	}
}

// walk plays the steps one after the other.
func walk(t *testing.T, r *Runner, steps []domain.ID, saw func(StepResult)) {
	t.Helper()
	g := domain.ScenarioGraph{ID: "g"}
	for i, id := range steps {
		g.Nodes = append(g.Nodes, domain.Node{ID: id, APITemplateID: id})
		if i > 0 {
			g.Edges = append(g.Edges, domain.Edge{From: steps[i-1], To: id, Weight: 1})
		}
	}
	if err := r.Walk(context.Background(), Session{Graph: g, Start: steps[0], MaxSteps: len(steps), User: VirtualUser{ID: "u"}, Seed: 1}, saw); err != nil {
		t.Fatal(err)
	}
}

// TestVisitorsGoWhereTheServerSendsThem: an order is answered with the address of the new
// order. In the log that page is the next step, so following the redirect as well asked
// for it twice, and the second time it was somebody else's order.
func TestVisitorsGoWhereTheServerSendsThem(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.URL.String())
		mu.Unlock()
		switch r.URL.Path {
		case "/orders":
			http.Redirect(w, r, "/orders/17?new=1", http.StatusSeeOther)
		case "/old":
			http.Redirect(w, r, "/new", http.StatusMovedPermanently)
		case "/loop":
			http.Redirect(w, r, "/orders/5", http.StatusFound)
		}
	}))
	defer srv.Close()
	guard, err := safety.NewGuard(safety.Config{Allowlist: []string{"127.0.0.1"}, MaxRPS: 1000, MaxConcurrency: 10})
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, map[domain.ID]domain.APITemplate{
		"order":  {ID: "order", Method: "POST", Path: "/orders", PayloadTemplate: `{}`},
		"thanks": {ID: "thanks", Method: "GET", Path: "/orders/{id}", Seen: map[string]int{"/orders/1": 1}},
		"later":  {ID: "later", Method: "GET", Path: "/orders/{id}", Seen: map[string]int{"/orders/1": 1}},
		"mine":   {ID: "mine", Method: "GET", Path: "/orders/{{.unknown}}"},
		"old":    {ID: "old", Method: "GET", Path: "/old"},
		"loop":   {ID: "loop", Method: "GET", Path: "/loop"},
	}, WithGuard(guard))
	for _, c := range []struct {
		steps  []domain.ID
		asked  string
		result string
	}{
		{[]domain.ID{"order", "thanks"}, "POST /orders, GET /orders/17?new=1", "303 /orders, 200 /orders/17?new=1"},
		// A value is not needed where the server names the address.
		{[]domain.ID{"order", "mine"}, "POST /orders, GET /orders/17?new=1", "303 /orders, 200 /orders/17?new=1"},
		// These lead elsewhere, so they are followed.
		{[]domain.ID{"order", "old"}, "POST /orders, GET /orders/17?new=1, GET /old, GET /new", "200 /orders, 200 /old"},
		{[]domain.ID{"order"}, "POST /orders, GET /orders/17?new=1", "200 /orders"},
		// What one answer said does not count for the step after the next.
		{[]domain.ID{"loop", "thanks", "later"}, "GET /loop, GET /orders/5, GET /orders/1", "302 /loop, 200 /orders/5, 200 /orders/1"},
	} {
		asked = nil
		var got []string
		walk(t, r, c.steps, func(sr StepResult) { got = append(got, fmt.Sprint(sr.Resp.StatusCode, " ", sr.URL)) })
		if a, g := strings.Join(asked, ", "), strings.Join(got, ", "); a != c.asked || g != c.result {
			t.Errorf("%v:\nasked for %s\nwant      %s\ngot  %s\nwant %s", c.steps, a, c.asked, g, c.result)
		}
	}
}

// TestRedirectsKeepToTheLimit: to the server a redirect is a request like any other. The time
// a visitor has to wait for it because of our own limit is not the server's.
//
// A busy computer may hold a request up on its way, and then the next ones come close behind
// it. That doesn't happen three times in a row, and a limit that isn't kept does.
func TestRedirectsKeepToTheLimit(t *testing.T) {
	t.Parallel()
	for try := 1; ; try++ {
		wrong := redirectsAtTheLimit(t)
		if wrong == "" {
			return
		}
		if t.Logf("try %d: %s", try, wrong); try == 3 {
			t.Fatal("the limit was not kept")
		}
	}
}

// redirectsAtTheLimit sends more visitors than the limit lets through at a time, and says
// what is wrong with the way they came.
func redirectsAtTheLimit(t *testing.T) (wrong string) {
	t.Helper()
	const most, visitors, patience = 20, 45, 300 * time.Millisecond
	var mu sync.Mutex
	var came []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		came = append(came, time.Now())
		mu.Unlock()
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusFound)
		}
	}))
	defer srv.Close()
	guard, err := safety.NewGuard(safety.Config{Allowlist: []string{"127.0.0.1"}, MaxRPS: most, MaxConcurrency: visitors})
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil, WithGuard(guard), WithPatience(patience))
	var wg sync.WaitGroup
	for range visitors {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := r.send(context.Background(), nil, RenderedRequest{Method: "GET", URL: srv.URL + "/old"})
			if err != nil || resp.StatusCode != http.StatusOK || resp.More != 1 || resp.LatencyMs > float64(patience.Milliseconds()) {
				mu.Lock()
				wrong = fmt.Sprintf("%d after %.0f ms, %d more, %v", resp.StatusCode, resp.LatencyMs, resp.More, err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(came) != 2*visitors {
		return fmt.Sprintf("%d requests came, want %d", len(came), 2*visitors)
	}
	// What was let out in time can still be held up a little on its way.
	const slack = 100 * time.Millisecond
	slices.SortFunc(came, time.Time.Compare)
	for i := most; i < len(came); i++ {
		if within := came[i].Sub(came[i-most]); within < time.Second-slack {
			return fmt.Sprintf("%d requests came within %v", most+1, within)
		}
	}
	return wrong
}

// A visitor who has waited long enough goes, and that is a timeout, not a cancellation.
func TestPatienceEnds(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer srv.Close()
	const patience = 400 * time.Millisecond // much more than a busy computer needs to send something
	r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil, WithPatience(patience))
	since := time.Now()
	resp, err := r.send(context.Background(), nil, RenderedRequest{Method: "GET", URL: srv.URL})
	waited := time.Since(since)
	// On a busy computer the request sets out late, and has less time left for the answer.
	if !errors.Is(err, context.DeadlineExceeded) || waited < patience || resp.LatencyMs < 0.5*float64(patience.Milliseconds()) || !resp.Sent {
		t.Errorf("%+v, %v, after %v", resp, err, waited)
	}
	ctx, stop := context.WithCancel(context.Background())
	time.AfterFunc(patience/4, stop)
	if _, err = r.send(ctx, nil, RenderedRequest{Method: "GET", URL: srv.URL}); errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
}

// TestALoginStaysOnItsServer: a balancer that doesn't know about https sends its visitors
// to http, and everybody on the way could read the login.
func TestALoginStaysOnItsServer(t *testing.T) {
	for _, c := range []struct {
		from, to string
		kept     string
	}{
		{"https://shop.example/a", "https://shop.example/a/", "Accept Authorization Cookie X-Api-Key"},
		{"http://shop.example/a", "https://shop.example/a/", "Accept Authorization Cookie X-Api-Key"},
		{"https://shop.example/a", "http://shop.example/a/", "Accept"},
		{"https://shop.example/a", "https://shop.example:8443/a/", "Accept Cookie"}, // cookies have no port
	} {
		first, _ := http.NewRequest("GET", c.from, nil)
		next, _ := http.NewRequest("GET", c.to, nil)
		for _, name := range []string{"Accept", "Authorization", "Cookie", "X-Api-Key"} {
			next.Header.Set(name, "x=y")
		}
		if err := sameHostRedirects(next, []*http.Request{first}); err != nil {
			t.Fatal(err)
		}
		if kept := strings.Join(slices.Sorted(maps.Keys(next.Header)), " "); kept != c.kept {
			t.Errorf("from %s to %s it takes %s along, want %s", c.from, c.to, kept, c.kept)
		}
	}
}

func TestIsOneOf(t *testing.T) {
	for _, c := range []struct {
		pattern, path string
		want          bool
	}{
		{"/orders/{id}", "/orders/7", true},
		{"/orders/{{.order}}?a={{.b}}", "/orders/7?new=1", true},
		{"/orders/{id}", "/orders/", false},
		{"/orders/{id}", "/orders/7/items", false},
		{"/orders/new", "/orders/7", false},
		{"/상품/{id}", "/%EC%83%81%ED%92%88/3", true},
		{"/", "/", true},
	} {
		if got := isOneOf(c.pattern, c.path); got != c.want {
			t.Errorf("isOneOf(%q, %q) = %v", c.pattern, c.path, got)
		}
	}
}

// TestALoginThatSendsOn: the usual login of a web site sets the cookie and leads to the
// front page in one answer.
func TestALoginThatSendsOn(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			http.SetCookie(w, &http.Cookie{Name: "sessionid", Value: "s3cr3t"})
			http.Redirect(w, r, "/", http.StatusFound)
		}
	}))
	defer srv.Close()
	resp, err := NewRESTAdapter(5*time.Second).Send(context.Background(), RenderedRequest{Method: "POST", URL: srv.URL + "/login", Whole: true})
	if err != nil {
		t.Fatal(err)
	}
	if token, _, from := DetectCredentialSource(resp.Body, resp.SetCookie); token == "" {
		t.Errorf("no login found in %v (%s)", resp.SetCookie, from)
	}
}

// TestASignUpThatIsThereAlready is no error of the target. For a login the same status is.
func TestASignUpThatIsThereAlready(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusConflict) }))
	defer srv.Close()
	r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil)
	for _, signUp := range []bool{true, false} {
		var got []StepResult
		ctx := r.SigningIn(context.Background(), "u", func(sr StepResult) { got = append(got, sr) })
		if _, err := r.signIn(ctx, "s", RenderedRequest{Method: "POST", URL: srv.URL}, signUp); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Failed() == signUp || (got[0].Class() == obs.FineClass) != signUp || got[0].Resp.StatusCode != http.StatusConflict {
			t.Errorf("sign-up %v: %+v", signUp, got)
		}
	}
}
