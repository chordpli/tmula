package verdict

import (
	"math/rand"

	"github.com/chordpli/tmula/server/internal/domain"
)

// Server is a simulated target, for tests that need whole runs of it.
type Server struct {
	// Takes is how many visitors a second it can take. From there on the checkout
	// answers Overload of the requests with 503. 0 takes everybody.
	Takes, Overload float64
	// Page is the same for the product page, which comes before, and Cart for the cart.
	Page, Cart float64
	// Bug is the share of requests the cart answers with 500, crowded or not.
	Bug float64
}

// Run plays a run against the server, the way a real one goes.
func (srv Server) Run(seed int64) Analysis {
	return newWorld(seed, func(rng *rand.Rand, s domain.ID, v float64, after bool) (float64, int) {
		ms, status := healthy(rng, s, v, after)
		switch {
		case s == "checkout" && srv.Takes > 0 && v > srv.Takes && rng.Float64() < srv.Overload,
			s == "product" && srv.Page > 0 && v > srv.Page && rng.Float64() < srv.Overload,
			s == "cart" && srv.Cart > 0 && v > srv.Cart && rng.Float64() < srv.Overload,
			s == "cart" && rng.Float64() < srv.Bug:
			status = 503
		}
		return ms, status
	}).settle(5, 30, 60)
}
