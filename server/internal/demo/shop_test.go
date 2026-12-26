package demo

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// do issues one request against the shop handler and returns the status.
func do(t *testing.T, h http.Handler, method, path string) int {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec.Code
}

// together issues n requests at the same moment and counts the statuses.
func together(h http.Handler, n int, method, path string) map[int]int {
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		counts = map[int]int{}
	)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
			mu.Lock()
			counts[rec.Code]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	return counts
}

// The pages without a planted problem are what the problems stand out against.
func TestHealthyPagesNeverFail(t *testing.T) {
	h := NewShop().Handler()
	for _, path := range []string{"/browse", "/search?q=scarf", "/category?name=shoes", "/product/1007", "/product?id=1007", "/product", "/healthz"} {
		if got := together(h, 50, http.MethodGet, path); got[http.StatusOK] != 50 {
			t.Errorf("GET %s answered %v, want 200 every time", path, got)
		}
	}
}

// One in twelve, alone or in a crowd: that is what makes it a bug and not load.
func TestCartFailsAsOftenAloneAsInACrowd(t *testing.T) {
	h := NewShop().Handler()
	const rounds = 5
	alone := map[int]int{}
	for i := 0; i < rounds*CartServers; i++ {
		alone[do(t, h, http.MethodPost, "/cart")]++
	}
	crowd := together(h, rounds*CartServers, http.MethodPost, "/cart")
	for name, got := range map[string]map[int]int{"alone": alone, "crowd": crowd} {
		if got[http.StatusInternalServerError] != rounds || got[http.StatusOK] != rounds*(CartServers-1) {
			t.Errorf("%s: cart answered %v, want exactly %d failures", name, got, rounds)
		}
	}
}

func TestCheckoutGivesWayToLoadAndComesBack(t *testing.T) {
	t.Parallel()
	h := NewShop().Handler()
	for i := 0; i < 3; i++ {
		if code := do(t, h, http.MethodPost, "/checkout"); code != http.StatusOK {
			t.Fatalf("checkout %d answered %d to a lone customer, want 200", i, code)
		}
	}
	// Whoever has not got a connection within CheckoutWait is turned away. Only
	// this many rounds of payments start in that time.
	served := CheckoutConns * (1 + int(CheckoutWait/paymentTime))
	got := together(h, served+6, http.MethodPost, "/checkout")
	if got[http.StatusOK] != served || got[http.StatusServiceUnavailable] != 6 {
		t.Errorf("a crowd of %d got %v, want %d served and 6 turned away", served+6, got, served)
	}
	if code := do(t, h, http.MethodPost, "/checkout"); code != http.StatusOK {
		t.Errorf("checkout answered %d after the crowd left, want 200: it must recover", code)
	}
}

func TestOneProductIsBroken(t *testing.T) {
	h := NewShop().Handler()
	for _, path := range []string{"/product/" + BrokenProduct, "/product?id=" + BrokenProduct} {
		for i := 0; i < 3; i++ {
			if code := do(t, h, http.MethodGet, path); code != http.StatusInternalServerError {
				t.Errorf("GET %s answered %d, want 500 every time", path, code)
			}
		}
	}
}

// Two demos in one process must not take each other's connections or turns.
func TestShopsDoNotShareState(t *testing.T) {
	a, b := NewShop(), NewShop()
	for i := 1; i < CartServers; i++ {
		do(t, a.Handler(), http.MethodPost, "/cart")
	}
	if code := do(t, b.Handler(), http.MethodPost, "/cart"); code != http.StatusOK {
		t.Errorf("the first cart request of a new shop answered %d", code)
	}
	if code := do(t, a.Handler(), http.MethodPost, "/cart"); code != http.StatusInternalServerError {
		t.Errorf("request %d of the first shop answered %d, want 500", CartServers, code)
	}
}
