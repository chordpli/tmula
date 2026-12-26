package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/chordpli/tmula/server/internal/demo"
)

// demoShop is the built-in shop behind an address of its own, for `tmula demo` and
// for the console's "try it on a sample shop".
type demoShop struct {
	mu  sync.Mutex
	srv *http.Server
	url string
}

// open starts the shop, or finds it open, and returns its address together with the
// access log of its visitors. It is an api.DemoFunc.
func (d *demoShop) open(context.Context) (baseURL string, log []byte, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.srv == nil {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", nil, fmt.Errorf("open the sample shop: %w", err)
		}
		d.url = "http://" + ln.Addr().String()
		d.srv = &http.Server{Handler: demo.NewShop().Handler(), ReadHeaderTimeout: 5 * time.Second}
		go func(srv *http.Server) { _ = srv.Serve(ln) }(d.srv)
	}
	return d.url, demo.AccessLog, nil
}

// close shuts the shop. The next open starts a new one.
func (d *demoShop) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.srv == nil {
		return
	}
	_ = d.srv.Close() // whoever is still in the shop is a visitor of ours
	d.srv = nil
}
