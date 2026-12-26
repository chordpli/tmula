package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/chordpli/tmula/server/internal/demo"
)

// DemoFunc starts the built-in shop, or finds it running, and returns its address
// together with an access log of its visitors. It is injected because the shop
// belongs to the command, not to the API.
type DemoFunc func(ctx context.Context) (baseURL string, log []byte, err error)

// WithDemo lets the console offer the built-in shop to people who have no log at
// hand.
func WithDemo(fn DemoFunc) Option {
	return func(s *Server) { s.demoFn = fn }
}

// startDemo answers POST /demo with {baseUrl, log, curl}. The log goes to the browser
// and comes back through /import, and the requests through /fill, so the demo takes
// exactly the way a real log takes.
func (s *Server) startDemo(w http.ResponseWriter, r *http.Request) {
	if s.demoFn == nil {
		writeErr(w, http.StatusNotImplemented, fmt.Errorf("this engine has no built-in shop"))
		return
	}
	baseURL, log, err := s.demoFn(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("start the built-in shop: %w", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"baseUrl": baseURL, "log": string(log), "curl": demo.Requests})
}
