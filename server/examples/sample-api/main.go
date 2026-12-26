// Command sample-api is the shop of `tmula demo` as a server of its own, for the
// examples and for trying out scenarios. It has three deliberate faults, described in
// internal/demo:
//
//	POST /checkout      waits for one of two database connections; fine alone, slow
//	                    and then 503 in a crowd
//	POST /cart          500 for one call in twelve, crowd or not
//	GET  /product/1042  500 every time; all other products are fine
//
// GET /openapi.json describes it, so tmula can also start from the running server.
//
// Run it with `make shop`. It listens on localhost:9000.
package main

import (
	"io"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/chordpli/tmula/server/internal/demo"
)

func main() {
	addr := "127.0.0.1:9000"
	if v := os.Getenv("SAMPLE_API_ADDR"); v != "" {
		addr = v
	}

	mux := http.NewServeMux()
	mux.Handle("/", demo.NewShop().Handler())
	mux.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, openapiSpec)
	})

	log.Printf("sample-api (shop) listening on %s", addr)
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

// openapiSpec is the shop's own OpenAPI 3 description. The single server URL is
// relative ("/"), so a tool that fetches this from http://host:port targets that same
// host:port. It mirrors examples/imports/shop.openapi.yaml.
const openapiSpec = `{
  "openapi": "3.0.0",
  "info": { "title": "Shop API", "version": "1.0.0",
    "description": "The demo shop API the tmula examples target. Served by server/examples/sample-api." },
  "servers": [ { "url": "/" } ],
  "paths": {
    "/browse":   { "get":  { "operationId": "browse",   "summary": "Landing page" } },
    "/search":   { "get":  { "operationId": "search",   "summary": "Search products" } },
    "/category": { "get":  { "operationId": "category", "summary": "Category listing" } },
    "/product":  { "get":  { "operationId": "product",  "summary": "Product detail" } },
    "/cart": {
      "post": {
        "operationId": "addToCart", "summary": "Add an item to the cart",
        "requestBody": { "content": { "application/json": { "example": { "productId": "p7", "qty": 1 } } } }
      }
    },
    "/checkout": {
      "post": {
        "operationId": "checkout", "summary": "Place the order",
        "requestBody": { "content": { "application/json": { "example": { "total": 42 } } } }
      }
    }
  }
}`
