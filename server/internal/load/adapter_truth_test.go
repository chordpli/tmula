package load

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// These tests hold the adapter to what its numbers claim: the load generator
// must not add cost of its own to the target's latency, must not record a wait
// as instant, and must never carry load to a host the user did not allow.

func TestAdapterReusesConnections(t *testing.T) {
	var conns atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(2 * time.Millisecond)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	const visitors, each = 40, 25
	a := NewRESTAdapter(5 * time.Second)
	var wg sync.WaitGroup
	for u := 0; u < visitors; u++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				if _, err := a.Send(context.Background(), RenderedRequest{Method: http.MethodGet, URL: srv.URL}); err != nil {
					t.Errorf("send: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	// One connection per visitor, plus a few opened while others were still busy.
	if got := conns.Load(); got > visitors*2 {
		t.Errorf("%d requests from %d visitors opened %d connections", visitors*each, visitors, got)
	}
}

func TestAdapterDoesNotFollowRedirectToAnotherHost(t *testing.T) {
	var hits atomic.Int64
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer other.Close()
	_, port, err := net.SplitHostPort(other.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			fmt.Fprint(w, "here")
			return
		}
		if r.URL.Path == "/inside" {
			http.Redirect(w, r, "/moved", http.StatusFound)
			return
		}
		// Same machine, different host name.
		http.Redirect(w, r, "http://localhost:"+port+"/", http.StatusFound)
	}))
	defer srv.Close()

	a := NewRESTAdapter(5 * time.Second)
	resp, err := a.Send(context.Background(), RenderedRequest{Method: http.MethodGet, URL: srv.URL + "/outside"})
	if err != nil || resp.StatusCode != http.StatusFound {
		t.Errorf("leaving the host: status %d err %v, want the 302 itself", resp.StatusCode, err)
	}
	if hits.Load() != 0 {
		t.Errorf("%d request(s) reached a host outside the target", hits.Load())
	}
	resp, err = a.Send(context.Background(), RenderedRequest{Method: http.MethodGet, URL: srv.URL + "/inside"})
	if err != nil || resp.StatusCode != http.StatusOK || string(resp.Body) != "here" {
		t.Errorf("staying on the host: status %d body %q err %v, want it followed", resp.StatusCode, resp.Body, err)
	}
}

// Another port of the same machine is another server.
func TestARedirectDoesNotTakeTheLoginToAnotherPort(t *testing.T) {
	var got string
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Get("Authorization") }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/other":
			http.Redirect(w, r, other.URL, http.StatusFound)
		case "/same":
			http.Redirect(w, r, "/here", http.StatusFound)
		default:
			got = r.Header.Get("Authorization")
		}
	}))
	defer srv.Close()
	a := NewRESTAdapter(5 * time.Second)
	for path, want := range map[string]string{"/other": "", "/same": "Bearer x"} {
		got = "nobody asked"
		resp, err := a.Send(context.Background(), RenderedRequest{Method: http.MethodGet, URL: srv.URL + path,
			Headers: map[string]string{"Authorization": "Bearer x"}})
		if err != nil || resp.StatusCode != http.StatusOK || got != want {
			t.Errorf("%s: status %d, err %v, login %q, want %q", path, resp.StatusCode, err, got, want)
		}
	}
}

func TestAdapterMeasuresTheWholeWait(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush() // the status line is out at once, the answer is not
		time.Sleep(120 * time.Millisecond)
		fmt.Fprint(w, "done")
	}))
	defer srv.Close()
	resp, err := NewRESTAdapter(5*time.Second).Send(context.Background(), RenderedRequest{Method: http.MethodGet, URL: srv.URL})
	if err != nil || resp.LatencyMs < 120 {
		t.Errorf("latency %v ms err %v, want at least the 120 ms the answer took", resp.LatencyMs, err)
	}

	hang := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer hang.Close()
	resp, err = NewRESTAdapter(80*time.Millisecond).Send(context.Background(), RenderedRequest{Method: http.MethodGet, URL: hang.URL})
	if err == nil || resp.LatencyMs < 80 {
		t.Errorf("a request that timed out after 80 ms was recorded as %v ms (err %v)", resp.LatencyMs, err)
	}
}
