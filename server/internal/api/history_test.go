package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/store"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// ask sends a request to the API and decodes the answer.
func ask(t *testing.T, s *Server, method, path string, body, out any) int {
	t.Helper()
	var in bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&in).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(method, "http://localhost"+path, &in)
	r.Host = "localhost:8080"
	s.Handler().ServeHTTP(rec, r)
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s answered %d %s: %v", method, path, rec.Code, rec.Body, err)
		}
	}
	return rec.Code
}

type runList struct {
	Runs []RunSummary `json:"runs"`
}

func openHistory(t *testing.T, dir string) *Server {
	t.Helper()
	h, err := store.OpenHistory(dir, 10)
	if err != nil {
		t.Fatal(err)
	}
	return NewServer(load.NewRESTAdapter(5*time.Second), WithStore(h))
}

func TestRunsSurviveARestart(t *testing.T) {
	t.Parallel()
	shop := newTestShop(t, func(path string, _ int64) int {
		if path == "/cart" {
			return http.StatusUnauthorized
		}
		return http.StatusOK
	})
	spec := shop.spec(quick())
	spec.Experiment.Name = "shop.log"
	spec.Skip = []domain.ID{"exit"}
	cart := spec.Templates["/cart"]
	cart.Headers = map[string]string{"Authorization": "Bearer s3cret", "Accept": "application/json"}
	cart.PayloadTemplate = `{"qty": 1, "password": "s3cret", "note": "<b>"}`
	cart.Path = "/cart?token=s3cret&page=2"
	cart.Seen = map[string]int{"/cart?token=s3cret&page=2": 3, "/cart?token=s3cret2&page=2": 4}
	spec.Templates["/cart"] = cart

	dir := t.TempDir()
	first := openHistory(t, dir)
	exp, err := first.CreateExperiment(spec)
	if err != nil {
		t.Fatal(err)
	}
	run, err := first.StartRun(exp)
	if err != nil {
		t.Fatal(err)
	}
	var list runList
	ask(t, first, "GET", "/runs", nil, &list)
	if len(list.Runs) != 1 || list.Runs[0].ID != run || list.Runs[0].Status != domain.RunRunning {
		t.Fatalf("a run that is going on must be listed: %+v", list.Runs)
	}
	waitTerminal(t, first, run, 20*time.Second)

	// While the engine still holds the spec, it can repeat the run by itself.
	var kept StoredSpec
	ask(t, first, "GET", "/runs/"+string(run)+"/spec", nil, &kept)
	if kept.ExperimentID != exp {
		t.Errorf("experiment id %q, want %q", kept.ExperimentID, exp)
	}

	second := openHistory(t, dir) // a new process
	list = runList{}
	ask(t, second, "GET", "/runs", nil, &list)
	if len(list.Runs) != 1 {
		t.Fatalf("the run is gone after a restart: %+v", list.Runs)
	}
	got := list.Runs[0]
	if got.ID != run || got.Name != "shop.log" || got.Target != shop.URL || got.Status != domain.RunCompleted ||
		got.Outcome != verdict.OutcomeBlocked || got.Step != "cart" || got.StepLabel != "POST /cart" || got.Headline["ko"] == "" {
		t.Errorf("listed as %+v", got)
	}
	var rep Report
	ask(t, second, "GET", "/runs/"+string(run)+"/report", nil, &rep)
	if rep.Verdict == nil || rep.Verdict.Outcome != verdict.OutcomeBlocked || len(rep.Verdict.Steps) == 0 {
		t.Errorf("the report lost its verdict: %+v", rep.Verdict)
	}
	// It carries the map that was walked: without the skipped step, with a name for
	// every step that sends something.
	var names []string
	if rep.Journey != nil {
		for _, n := range rep.Journey.Nodes {
			names = append(names, n.Label)
		}
	}
	if want := []string{"GET /", "POST /cart", "POST /checkout"}; !slices.Equal(names, want) || rep.Journey.Start != "home" || len(rep.Journey.Edges) != 2 {
		t.Errorf("the journey came back as %+v", rep.Journey)
	}

	kept = StoredSpec{}
	ask(t, second, "GET", "/runs/"+string(run)+"/spec", nil, &kept)
	if want := []string{"Authorization", "password", "token"}; !slices.Equal(kept.Withheld, want) || kept.ExperimentID != "" {
		t.Errorf("withheld %v (want %v), experiment %q (want none)", kept.Withheld, want, kept.ExperimentID)
	}
	cart = kept.Spec.Templates["/cart"]
	if cart.Path != "/cart?token=***&page=2" || cart.Seen["/cart?token=***&page=2"] != 7 || cart.Headers["Accept"] != "application/json" ||
		cart.PayloadTemplate != `{"qty": 1, "password": "***", "note": "<b>"}` {
		t.Errorf("kept template: %+v", cart)
	}
	if !slices.Equal(kept.Spec.Skip, []domain.ID{"exit"}) || kept.Spec.Probe == nil || kept.Spec.Probe.PeakRPS != 300 {
		t.Errorf("the spec must be kept as it was asked for: skip %v, probe %+v", kept.Spec.Skip, kept.Spec.Probe)
	}
	for _, name := range []string{"verdict", "spec"} {
		var raw json.RawMessage
		if err := second.store.Doc(run, name, &raw); err != nil || bytes.Contains(raw, []byte("s3cret")) {
			t.Errorf("%s on disk (err %v) contains a secret: %s", name, err, raw)
		}
	}
	if code := ask(t, second, "GET", "/runs/run-nope/spec", nil, nil); code != http.StatusNotFound {
		t.Errorf("an unknown run answered %d", code)
	}

	// The kept spec is enough to run again.
	if _, err := second.CreateExperiment(kept.Spec); err != nil {
		t.Errorf("the kept spec cannot be run again: %v", err)
	}
}

func TestIDsAreNeverReused(t *testing.T) {
	t.Parallel()
	a, b := NewServer(nil), NewServer(nil)
	seen := make(map[domain.ID]bool)
	last := domain.ID("")
	for i := 0; i < 1000; i++ {
		id := a.nextID("run")
		if seen[id] || id <= last {
			t.Fatalf("id %d: %q after %q", i, id, last)
		}
		seen[id], last = true, id
	}
	// Another process that starts later than the last id was given.
	time.Sleep(1100 * time.Millisecond)
	if id := b.nextID("run"); seen[id] || id <= last {
		t.Errorf("a second engine gave %q, already used or older than %q", id, last)
	}
}

func TestBodiesThatCannotBeReadAreNotKept(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]string{
		`{"qty": 1}`:                       `{"qty": 1}`,
		`{"a":[{"apiKey":"k"}]}`:           `{"a":[{"apiKey":"***"}]}`,
		`user=kim&password=pw&next=%2F`:    `user=kim&password=***&next=%2F`,
		`{"password":"{{.pw}}"}`:           `{"password":"{{.pw}}"}`,
		`<login><password>pw</password>`:   ``,
		"password=pw\nand some other text": "password=***", // everything up to the next & is the value
		"":                                 "",
	} {
		if got := maskBody(body, func(string) {}); got != want {
			t.Errorf("maskBody(%q) = %q, want %q", body, got, want)
		}
	}
}

// TestNobodyAnswers: a computer that is off, or a network that has no way there, is the same
// to the user as a port that nobody listens on.
func TestNobodyAnswers(t *testing.T) {
	for _, no := range []syscall.Errno{syscall.ECONNREFUSED, syscall.EHOSTUNREACH, syscall.EHOSTDOWN, syscall.ENETUNREACH} {
		err := &url.Error{Op: "Get", Err: &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", no)}}
		if got := targetProblem(err); got != verdict.ProblemRefused {
			t.Errorf("%v: %q", no, got)
		}
	}
}

func TestTargetCheck(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /shop/health", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /away", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://elsewhere.invalid/", http.StatusFound)
	})
	up := httptest.NewServer(mux)
	defer up.Close()
	tls := httptest.NewTLSServer(mux)
	defer tls.Close()
	down := httptest.NewServer(mux)
	down.Close()
	port := strings.TrimPrefix(up.URL, "http://")
	// A database, a mail server: something that listens, but doesn't know HTTP.
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	go func() {
		for {
			c, err := other.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, "220 mail.example ready\r\n")
			_ = c.Close()
		}
	}()
	mail := "http://" + other.Addr().String()

	s := NewServer(nil)
	for _, tc := range []struct {
		base, path string
		want       TargetCheck
	}{
		{port, "/", TargetCheck{OK: true, Status: 404, URL: up.URL, Local: true}},
		{" " + up.URL + "/shop/ ", "health", TargetCheck{OK: true, Status: 200, URL: up.URL + "/shop", Local: true}},
		{up.URL, "/away", TargetCheck{OK: true, Status: 302, URL: up.URL, Local: true}},
		{down.URL, "", TargetCheck{Problem: verdict.ProblemRefused, URL: down.URL, Local: true}},
		{tls.URL, "", TargetCheck{Problem: verdict.ProblemTLS, URL: tls.URL, Local: true}},
		{"https://" + port, "", TargetCheck{Problem: verdict.ProblemTLS, URL: "https://" + port, Local: true}},
		{"http://no-such-name.invalid", "", TargetCheck{Problem: verdict.ProblemNotFound, URL: "http://no-such-name.invalid"}},
		{"ftp://x", "", TargetCheck{Problem: verdict.ProblemInvalid, URL: "ftp://x"}},
		{strings.TrimPrefix(down.URL, "http://127.0.0.1:"), "", TargetCheck{Problem: verdict.ProblemRefused, URL: strings.Replace(down.URL, "127.0.0.1", "localhost", 1), Local: true}},
		{"localhost:99999", "", TargetCheck{Problem: verdict.ProblemInvalid, URL: "localhost:99999"}},
		{mail, "", TargetCheck{Problem: verdict.ProblemOther, URL: mail, Local: true}},
		{"", "", TargetCheck{Problem: verdict.ProblemInvalid}},
	} {
		var got TargetCheck
		if code := ask(t, s, "POST", "/target/check", map[string]string{"baseUrl": tc.base, "path": tc.path}, &got); code != http.StatusOK {
			t.Errorf("%q: status %d", tc.base, code)
		}
		if (got.Problem != "") != (got.Detail != "") {
			t.Errorf("%q: problem %q with detail %q", tc.base, got.Problem, got.Detail)
		}
		if inContainer() && tc.want.Problem == verdict.ProblemRefused {
			tc.want.Suggest = "http://host.docker.internal:" + strings.TrimPrefix(down.URL, "http://127.0.0.1:")
		}
		got.LatencyMs, got.Detail = 0, ""
		if got != tc.want {
			t.Errorf("%q:\n got %+v\nwant %+v", tc.base, got, tc.want)
		}
	}
}

func TestDemo(t *testing.T) {
	t.Parallel()
	if code := ask(t, NewServer(nil), "POST", "/demo", nil, nil); code != http.StatusNotImplemented {
		t.Errorf("without a shop: %d", code)
	}
	s := NewServer(nil, WithDemo(func(context.Context) (string, []byte, error) { return "http://127.0.0.1:1", []byte("a line"), nil }))
	var got map[string]string
	if code := ask(t, s, "POST", "/demo", nil, &got); code != http.StatusOK || got["baseUrl"] != "http://127.0.0.1:1" || got["log"] != "a line" {
		t.Errorf("got %d %v", code, got)
	}
}

func TestFillEndpoint(t *testing.T) {
	t.Parallel()
	s := NewServer(nil)
	shop := (&testShop{Server: &httptest.Server{}}).spec(quick())
	in := map[string]any{"graph": shop.Graph, "templates": shop.Templates, "curl": `curl http://a/cart -b sid=1 -d '{"qty":1}' -H 'content-type: application/json'`}
	var got struct {
		Filled, Missing []domain.ID
		Auth            []string
		Templates       map[domain.ID]domain.APITemplate
	}
	if code := ask(t, s, "POST", "/fill", in, &got); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if !slices.Equal(got.Filled, []domain.ID{"cart"}) || !slices.Equal(got.Missing, []domain.ID{"checkout"}) || !slices.Equal(got.Auth, []string{"Cookie"}) {
		t.Errorf("got %+v", got)
	}
	if got.Templates["/cart"].PayloadTemplate != `{"qty":1}` || got.Templates["/checkout"].Headers["Cookie"] != "sid=1" {
		t.Errorf("templates: %+v", got.Templates)
	}
	in["curl"] = "no command"
	var refused struct {
		Error string
		Text  domain.Text
	}
	if code := ask(t, s, "POST", "/fill", in, &refused); code != http.StatusBadRequest || refused.Error == "" ||
		refused.Text["en"] != refused.Error || !strings.Contains(refused.Text["ko"], "명령이 없어요") {
		t.Errorf("a text without curl: %d %+v", code, refused)
	}
}

func TestOtherWebSitesCannotDriveTheEngine(t *testing.T) {
	t.Parallel()
	s := NewServer(nil, WithAllowedHosts([]string{"tmula.corp.example"}))
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	port := addr[strings.LastIndexByte(addr, ':')+1:]

	for _, tc := range []struct {
		name, method, host, origin, site string
		allowed                          bool
	}{
		{"curl", "POST", addr, "", "", true},
		{"the console", "POST", addr, "http://" + addr, "same-origin", true},
		{"the console as localhost", "POST", "localhost:" + port, "http://localhost:" + port, "same-origin", true},
		{"the console behind the dev server", "POST", addr, "http://localhost:5173", "same-origin", false},
		{"typing the address", "GET", addr, "", "none", true},
		{"a link from another page", "GET", addr, "", "cross-site", true},
		{"another site posting", "POST", addr, "http://evil.example", "cross-site", false},
		{"another site, old browser", "POST", addr, "http://evil.example", "", false},
		{"another program on this machine", "POST", addr, "http://localhost:3000", "same-site", false},
		{"a file or sandboxed frame", "POST", addr, "null", "cross-site", false},
		{"another site stopping a run", "DELETE", addr, "http://evil.example", "cross-site", false},
		{"a name pointed at this machine", "POST", "evil.example:" + port, "http://evil.example:" + port, "same-origin", false},
		{"reading through such a name", "GET", "evil.example:" + port, "", "same-origin", false},
		{"reading through it in an old browser", "GET", "evil.example:" + port, "", "", false},
		{"a service of Docker Compose", "GET", "tmula:8080", "", "", true},
		{"behind the company's proxy", "POST", "tmula.corp.example", "https://tmula.corp.example", "same-origin", true},
		{"proxy that passes its own address", "POST", addr, "https://tmula.corp.example", "same-origin", true},
	} {
		req, err := http.NewRequest(tc.method, srv.URL+"/runs", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.site != "" {
			req.Header.Set("Sec-Fetch-Site", tc.site)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if allowed := resp.StatusCode != http.StatusForbidden; allowed != tc.allowed {
			t.Errorf("%s: %s with host %s, origin %q, site %q: allowed %v, want %v", tc.name, tc.method, tc.host, tc.origin, tc.site, allowed, tc.allowed)
		}
	}
}

// In a container the connection does not come from the machine itself. The name has to be
// ours all the same.
func TestForeignNamesAreRefusedWhereverTheyComeFrom(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "http://evil.example/runs", nil) // knows no local address
	rec := httptest.NewRecorder()
	NewServer(nil).Handler().ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Errorf("answered %d", rec.Code)
	}
}

// Whoever reaches the console can read an experiment, but not the logins in it.
func TestAnExperimentIsShownWithoutItsLogins(t *testing.T) {
	s := NewServer(nil)
	spec := specFor("http://alice:Pa55@127.0.0.1:3000", 1)
	for id, tmpl := range spec.Templates {
		tmpl.Headers = map[string]string{"Authorization": "Bearer s3cr3t", "Cookie": "sid=c00kie; t={{.token}}", "X-Token": "{{.token}}", "Accept": "text/html"}
		tmpl.PayloadTemplate = `{"userPw":"pa55word","token":"{{.token}}","note":"hi"}`
		spec.Templates[id] = tmpl
	}
	var created struct{ ID, Error string }
	if code := ask(t, s, "POST", "/experiments", spec, &created); code != http.StatusCreated {
		t.Fatalf("answered %d %s", code, created.Error)
	}
	var shown json.RawMessage
	ask(t, s, "GET", "/experiments/"+created.ID, nil, &shown)
	for _, secret := range []string{"Pa55", "alice", "s3cr3t", "c00kie", "pa55word"} {
		if strings.Contains(string(shown), secret) {
			t.Errorf("%q is in there: %s", secret, shown)
		}
	}
	for _, harmless := range []string{"text/html", "{{.token}}", "note"} {
		if !strings.Contains(string(shown), harmless) {
			t.Errorf("%q is missing: %s", harmless, shown)
		}
	}
}

func TestRunRefusesASpecThatCannotBePlayed(t *testing.T) {
	t.Parallel()
	s := NewServer(nil)
	spec := (&testShop{Server: &httptest.Server{URL: "http://127.0.0.1:1"}}).spec(quick())
	var got map[string]string
	ask(t, s, "POST", "/experiments", spec, &got)
	s.mu.Lock()
	broken := s.specs[domain.ID(got["id"])]
	broken.Skip = []domain.ID{"no-such-step"}
	s.specs[domain.ID(got["id"])] = broken
	s.mu.Unlock()
	if code := ask(t, s, "POST", fmt.Sprintf("/experiments/%s/run", got["id"]), nil, &got); code != http.StatusBadRequest {
		t.Errorf("status %d %v, want 400: the request is wrong, not the engine", code, got)
	}
}
