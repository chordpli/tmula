// Command ticketing-api is a tiny box office for the examples, next to the shop
// (server/examples/sample-api). It copes with a crowd, but has faults of its own:
//
//	GET  /events/{id}  404 for 1 in 33, as if the show had just been pulled
//	GET  /seats        slow (150 ms) for 1 in 17
//	POST /hold         409 for about 1 in 5: somebody else was quicker
//	POST /pay          503 for 1 in 10, and for up to 4 in 10 when many pay at once
//
// Run it with `make ticketing`. It listens on localhost:9100.
package main

import (
	"log"
	"math/rand"
	"net/http"
	"os"
	"sync/atomic"
	"time"
)

// payInflight is how many payments are going on, which makes the gateway worse.
var payInflight atomic.Int64

func main() {
	addr := "127.0.0.1:9100"
	if v := os.Getenv("TICKETING_API_ADDR"); v != "" {
		addr = v
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /events", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(3 * time.Millisecond)
		writeJSON(w, http.StatusOK, `{"events":["e7","e8","e9"]}`)
	})

	mux.HandleFunc("GET /events/{id}", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(5 * time.Millisecond)
		if rand.Intn(100) < 3 {
			writeJSON(w, http.StatusNotFound, `{"error":"show not found"}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"event":"e7","title":"Live in Seoul"}`)
	})

	mux.HandleFunc("GET /seats", func(w http.ResponseWriter, _ *http.Request) {
		if rand.Intn(100) < 6 {
			time.Sleep(150 * time.Millisecond)
		} else {
			time.Sleep(6 * time.Millisecond)
		}
		writeJSON(w, http.StatusOK, `{"available":["A12","A13","B4"]}`)
	})

	mux.HandleFunc("POST /hold", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(8 * time.Millisecond)
		if rand.Intn(100) < 18 {
			writeJSON(w, http.StatusConflict, `{"error":"seat already held"}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"hold":"h-882","expiresIn":120}`)
	})

	mux.HandleFunc("POST /pay", func(w http.ResponseWriter, _ *http.Request) {
		n := payInflight.Add(1)
		defer payInflight.Add(-1)
		time.Sleep(15 * time.Millisecond)
		failProb := 0.08 + float64(n)*0.02
		if failProb > 0.4 {
			failProb = 0.4
		}
		if rand.Float64() < failProb {
			writeJSON(w, http.StatusServiceUnavailable, `{"error":"payment gateway busy"}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"order":"o-1042","tickets":2}`)
	})

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, `{"status":"ok"}`)
	})

	log.Printf("ticketing-api (concert seats) listening on %s", addr)
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

func writeJSON(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(body))
}
