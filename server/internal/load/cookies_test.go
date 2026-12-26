package load

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

// sessionShop keeps the cart in a session cookie, the way most server-rendered
// sites do: a checkout without the visitor's own cart is refused.
func sessionShop(t *testing.T) (*httptest.Server, *sync.Map) {
	t.Helper()
	var carts, seen sync.Map // session -> has a cart; session -> how it was first seen
	n := 0
	var mu sync.Mutex
	mux := http.NewServeMux()
	session := func(r *http.Request) string {
		c, err := r.Cookie("sid")
		if err != nil {
			return ""
		}
		return c.Value
	}
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if old := session(r); old != "" {
			seen.Store(old, r.Header.Get("Cookie"))
		}
		mu.Lock()
		n++
		id := fmt.Sprintf("s%d", n)
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: id, Path: "/", HttpOnly: true, Secure: true})
	})
	mux.HandleFunc("POST /cart", func(w http.ResponseWriter, r *http.Request) {
		if session(r) == "" {
			http.Error(w, "no session", http.StatusForbidden)
			return
		}
		if _, twice := carts.LoadOrStore(session(r), true); twice {
			http.Error(w, "somebody else's cart", http.StatusConflict)
		}
	})
	mux.HandleFunc("POST /checkout", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := carts.Load(session(r)); !ok {
			http.Error(w, "empty cart", http.StatusBadRequest)
		}
		seen.Store("checkout "+session(r), r.Header.Get("Cookie"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &seen
}

func shopJourney(headers map[string]string) (domain.ScenarioGraph, map[domain.ID]domain.APITemplate) {
	g := domain.ScenarioGraph{ID: "shop", Nodes: []domain.Node{
		{ID: "home", APITemplateID: "home"}, {ID: "cart", APITemplateID: "cart"}, {ID: "checkout", APITemplateID: "checkout"},
	}, Edges: []domain.Edge{{From: "home", To: "cart", Weight: 1}, {From: "cart", To: "checkout", Weight: 1}}}
	return g, map[domain.ID]domain.APITemplate{
		"home":     {ID: "home", Method: "GET", Path: "/", Headers: headers},
		"cart":     {ID: "cart", Method: "POST", Path: "/cart", Headers: headers},
		"checkout": {ID: "checkout", Method: "POST", Path: "/checkout", Headers: headers},
	}
}

func TestEveryVisitorKeepsTheirOwnCookies(t *testing.T) {
	srv, _ := sessionShop(t)
	g, tmpls := shopJourney(nil)
	users := make([]VirtualUser, 20)
	for i := range users {
		users[i].ID = fmt.Sprintf("u%d", i)
	}
	res, err := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, tmpls).Run(context.Background(), g, "home", 5, users, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3*len(users) {
		t.Errorf("%d requests, want %d", len(res), 3*len(users))
	}
	for _, r := range res {
		if r.Resp.StatusCode != http.StatusOK {
			t.Errorf("%s at %s: status %d (%s)", r.UserID, r.NodeID, r.Resp.StatusCode, r.Resp.Body)
		}
	}
}

func TestServersNewCookieReplacesTheWrittenOne(t *testing.T) {
	srv, seen := sessionShop(t)
	// Copied out of a browser: a session from yesterday, and a preference.
	g, tmpls := shopJourney(map[string]string{"Cookie": "sid=yesterday; theme=dark"})
	res, err := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, tmpls).
		RunSession(context.Background(), g, "home", 5, VirtualUser{ID: "u"}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Resp.StatusCode != http.StatusOK {
			t.Errorf("%s: status %d (%s)", r.NodeID, r.Resp.StatusCode, r.Resp.Body)
		}
	}
	if first, _ := seen.Load("yesterday"); first != "sid=yesterday; theme=dark" {
		t.Errorf("the first request must carry what was written, got %q", first)
	}
	if last, _ := seen.Load("checkout s1"); last != "theme=dark; sid=s1" {
		t.Errorf("after the server renewed the session, got %q", last)
	}
}

// TestWhatALoginBringsOfItsOwn: a login that somebody copied out of a browser has their session
// in it, and many a server goes on with that. 109 visitors were 60 people then.
func TestWhatALoginBringsOfItsOwn(t *testing.T) {
	from, _ := url.Parse("http://127.0.0.1:1")
	for name, c := range map[string]struct {
		written []string // the Cookie headers of the login, one for each request
		sent    []string // what the server sets, the last answer at the end
		own     string   // what is left of it
		old     string
	}{
		"nothing is written":          {nil, []string{"sid=new"}, "sid=new", ""},
		"nothing comes back":          {[]string{"sid=old"}, nil, "", "sid"},
		"the same one comes back":     {[]string{"lang=ko; sid=old"}, []string{"sid=old; Path=/; HttpOnly"}, "", "sid"},
		"a new one comes":             {[]string{"sid=old"}, []string{"sid=new"}, "sid=new", ""},
		"a new one, and then again":   {[]string{"sid=old", ""}, []string{"sid=new", "sid=new"}, "sid=new sid=new", ""},
		"the old one, and then a new": {[]string{"JSESSIONID=old", "JSESSIONID=old"}, []string{"JSESSIONID=old", "JSESSIONID=new"}, "JSESSIONID=new", ""},
		"another one comes":           {[]string{"sid=old"}, []string{"token=t-1"}, "token=t-1", "sid"},
		"only one of two is new":      {[]string{"PHPSESSID=old; accessToken=old"}, []string{"accessToken=new", "PHPSESSID=old"}, "accessToken=new", "PHPSESSID"},
		"no login":                    {[]string{"lang=ko; csrftoken=c-1"}, []string{"lang=ko", "csrftoken=c-1"}, "lang=ko csrftoken=c-1", ""},
		"filled in":                   {[]string{"sid={{.username}}"}, []string{"sid=kim"}, "sid=kim", ""},
		"filled in, nothing back":     {[]string{"sid={{.username}}"}, nil, "", ""},
		"an empty one":                {[]string{"sid="}, nil, "", ""},
		"in quotes":                   {[]string{`sid="old"`}, []string{`sid="old"`}, "", "sid"},
		"taken away":                  {[]string{"sid=old"}, []string{"sid=; Max-Age=0"}, "sid=", ""},
	} {
		login := make([]domain.APITemplate, len(c.written))
		for i, line := range c.written {
			login[i].Headers = map[string]string{"cookie": line, "Accept": "sid=1"}
		}
		all := ResponseSnapshot{Body: []byte("{}")}
		for _, raw := range c.sent {
			all.SetCookie = []string{raw}
			all.Cookies = append(all.Cookies, domain.SetCookies{From: from, Set: []*http.Cookie{parseCookie(raw)}})
		}
		before := fmt.Sprint(all.SetCookie, len(all.Cookies))
		own, old := all.Own(login...)
		var left []string
		for _, answer := range own.Cookies {
			for _, ck := range answer.Set {
				left = append(left, ck.Name+"="+ck.Value)
			}
		}
		if got := strings.Join(left, " "); got != c.own || old != c.old {
			t.Errorf("%s: %q is their own and %q is old, want %q and %q", name, got, old, c.own, c.old)
		}
		last := 0 // how much of the last answer is their own
		if len(c.sent) > 0 {
			ck := parseCookie(c.sent[len(c.sent)-1])
			if slices.Contains(left, ck.Name+"="+ck.Value) {
				last = 1
			}
		}
		if len(own.SetCookie) != last {
			t.Errorf("%s: %q is left of the last answer, want %d", name, own.SetCookie, last)
		}
		if after := fmt.Sprint(all.SetCookie, len(all.Cookies)); after != before || string(own.Body) != "{}" {
			t.Errorf("%s: %s became %s", name, before, after)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRunningOutOfPortsIsNotTheTargetsFault(t *testing.T) {
	a := NewRESTAdapter(time.Second)
	dial := func(err error) roundTrip {
		return func(*http.Request) (*http.Response, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", err)}
		}
	}
	tmpls := map[domain.ID]domain.APITemplate{"a": {ID: "a", Method: "GET", Path: "/"}}
	g := domain.ScenarioGraph{ID: "g", Nodes: []domain.Node{{ID: "a", APITemplateID: "a"}}}
	for _, tc := range []struct {
		err    error
		class  string
		events int
	}{
		{syscall.EADDRNOTAVAIL, obs.NotSentClass, 0},
		{syscall.EMFILE, obs.NotSentClass, 0},
		{syscall.ECONNREFUSED, obs.TransportClass, 1},
	} {
		a.client.Transport = dial(tc.err)
		events := 0
		res, err := NewRunner(a, "http://127.0.0.1:1", tmpls, WithEventSink(func(StepEvent) { events++ })).
			RunSession(context.Background(), g, "a", 1, VirtualUser{ID: "u"}, 1, nil)
		if err != nil || len(res) != 1 {
			t.Fatalf("%v: %v, %d results", tc.err, err, len(res))
		}
		if got := res[0].Class(); got != tc.class || events != tc.events || errors.Is(res[0].Err, ErrNotSent) != (tc.class == obs.NotSentClass) {
			t.Errorf("%v: class %q and %d live events, want %q and %d", tc.err, got, events, tc.class, tc.events)
		}
	}
}
