// Package demo holds the self-contained assets behind `tmula demo`: a small shop
// with three planted problems and a morning of its access log. Everything is
// embedded so the demo works from a bare installed binary: no checkout, no
// example files.
package demo

import (
	"math/rand"
	"net/http"
	"sync/atomic"
	"time"
)

// The planted problems. Each one breaks the way real shops break, and none of
// them rolls dice: a demo that has to be lucky to be right proves nothing.
const (
	// CheckoutConns is how many database connections the checkout has, and
	// paymentTime how long every order keeps one of them, because the transaction
	// stays open while the payment provider answers. Together they allow about
	// three orders a second. The busiest minute of the log needs one, so nobody
	// ever noticed; at about five times that minute the queue starts to grow.
	CheckoutConns = 2
	paymentTime   = 700 * time.Millisecond
	// CheckoutWait is how long an order queues for a connection before the shop
	// gives up on it.
	CheckoutWait = time.Second

	// CartServers take turns answering "add to cart", and one of them runs a broken
	// build. So one in twelve fails, however quiet or busy the shop is.
	CartServers = 12

	// BrokenProduct lost its price in an edit, and its page has answered 500 ever
	// since. All other products are fine.
	BrokenProduct = "1042"
)

// Requests is what a browser sends for the two steps that have a body, as "Copy as
// cURL" gives it. The log cannot tell, and this shop does not mind an empty body,
// but with them the console shows the whole journey ready to go.
const Requests = `curl 'http://shop.example/cart' -H 'Content-Type: application/json' --data-raw '{"product":1007,"quantity":1}'
curl 'http://shop.example/checkout' -H 'Content-Type: application/json' --data-raw '{"payment":"card"}'
`

// Shop is the demo system-under-test: a miniature store API.
//
//	GET  /browse          healthy
//	GET  /search          healthy
//	GET  /category        healthy
//	GET  /product/{id}    healthy, except for BrokenProduct
//	POST /cart            one of CartServers is broken
//	POST /checkout        queues for one of CheckoutConns, 503 after CheckoutWait
//	GET  /healthz         healthy
//
// The state is per instance, so two demos in one process cannot skew each other.
type Shop struct {
	db    chan struct{} // holds one token per connection in use
	carts atomic.Int64
}

// NewShop returns a fresh demo shop.
func NewShop() *Shop { return &Shop{db: make(chan struct{}, CheckoutConns)} }

// Handler returns the shop's HTTP handler.
func (s *Shop) Handler() http.Handler {
	mux := http.NewServeMux()
	healthy := func(typical time.Duration, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			work(typical)
			writeJSON(w, http.StatusOK, body)
		}
	}
	mux.HandleFunc("GET /browse", healthy(5*time.Millisecond, `{"page":"home"}`))
	mux.HandleFunc("GET /search", healthy(18*time.Millisecond, `{"results":["1007","1042","1077"]}`))
	mux.HandleFunc("GET /category", healthy(8*time.Millisecond, `{"categories":["shoes","bags","jackets"]}`))
	mux.HandleFunc("GET /healthz", healthy(0, `{"status":"ok"}`))
	mux.HandleFunc("GET /product/{id}", func(w http.ResponseWriter, r *http.Request) {
		product(w, r.PathValue("id"))
	})
	// The example scenarios and the OpenAPI document ask for the product this way.
	mux.HandleFunc("GET /product", func(w http.ResponseWriter, r *http.Request) {
		product(w, r.URL.Query().Get("id"))
	})
	mux.HandleFunc("POST /cart", s.cart)
	mux.HandleFunc("POST /checkout", s.checkout)
	return mux
}

func product(w http.ResponseWriter, id string) {
	work(11 * time.Millisecond)
	if id == BrokenProduct {
		writeJSON(w, http.StatusInternalServerError, `{"error":"product has no price"}`)
		return
	}
	writeJSON(w, http.StatusOK, `{"product":"ok","price":42}`)
}

func (s *Shop) cart(w http.ResponseWriter, _ *http.Request) {
	work(14 * time.Millisecond)
	if s.carts.Add(1)%CartServers == 0 {
		writeJSON(w, http.StatusInternalServerError, `{"error":"cannot read the cart"}`)
		return
	}
	writeJSON(w, http.StatusOK, `{"cart":"ok"}`)
}

func (s *Shop) checkout(w http.ResponseWriter, r *http.Request) {
	giveUp := time.NewTimer(CheckoutWait)
	defer giveUp.Stop()
	select {
	case s.db <- struct{}{}:
		defer func() { <-s.db }()
	case <-giveUp.C:
		writeJSON(w, http.StatusServiceUnavailable, `{"error":"no free database connection"}`)
		return
	case <-r.Context().Done():
		return // the customer left the queue
	}
	time.Sleep(paymentTime)
	writeJSON(w, http.StatusOK, `{"order":"placed"}`)
}

// work takes about as long as typical, a little more or less each time: a real
// endpoint is never exactly as fast twice.
func work(typical time.Duration) {
	time.Sleep(time.Duration(float64(typical) * (0.7 + 0.6*rand.Float64())))
}

func writeJSON(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(body))
}
