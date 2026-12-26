package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/demo"

	"github.com/chordpli/tmula/server/internal/api"
)

func portOf(t *testing.T, ln net.Listener) int {
	t.Helper()
	return ln.Addr().(*net.TCPAddr).Port
}

// TestFirstFreePort: when the console's port is taken, the next free one is used and
// the user is told, instead of an error about a bind.
func TestFirstFreePort(t *testing.T) {
	// The other program has the port on another address of this machine, as many
	// development servers do. The system would let us have ours, and "localhost" would
	// then lead to one of the two.
	other, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		other, err = net.Listen("tcp", "127.0.0.1:0") // a machine without IPv6
	}
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	taken := portOf(t, other)

	ln, moved, err := firstFree(taken, taken+20, english)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if got := portOf(t, ln); got <= taken || got > taken+20 {
		t.Errorf("port = %d, want one of the next after %d", got, taken)
	}
	if want := "port " + strconv.Itoa(taken) + " is taken"; !strings.Contains(moved, want) {
		t.Errorf("moved = %q, want it to say %q", moved, want)
	}
	if exposed(ln.Addr()) {
		t.Errorf("%s is open to the network, want this machine only", ln.Addr())
	}

	if _, _, err := firstFree(taken, taken, korean); err == nil || !strings.Contains(err.Error(), "--addr") {
		t.Errorf("no port left: err = %v, want a hint at --addr", err)
	}
}

func TestListenConsoleWithAddress(t *testing.T) {
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	addr := other.Addr().String()
	if _, _, err := listenConsole(addr, english); err == nil || !strings.Contains(err.Error(), addr) || !strings.Contains(err.Error(), "--addr") {
		t.Errorf("err = %v, want it to name %s and --addr: the user asked for this very address", err, addr)
	}
	// "--addr 9000" is a port on this machine, not on the network.
	port := strconv.Itoa(portOf(t, other))
	if _, _, err := listenConsole(port, english); err == nil || !strings.Contains(err.Error(), "127.0.0.1:"+port) {
		t.Errorf("err = %v, want a bare port to mean 127.0.0.1", err)
	}
}

func TestExposed(t *testing.T) {
	for addr, want := range map[string]bool{"127.0.0.1": false, "::1": false, "0.0.0.0": true, "::": true, "192.168.0.7": true} {
		if got := exposed(&net.TCPAddr{IP: net.ParseIP(addr), Port: 1}); got != want {
			t.Errorf("exposed(%s) = %v, want %v", addr, got, want)
		}
	}
	for addr, want := range map[string]string{
		"127.0.0.1:8081": "http://127.0.0.1:8081",
		"[::]:8080":      "http://localhost:8080",
		"0.0.0.0:8080":   "http://localhost:8080",
	} {
		if got := consoleURL(addr); got != want {
			t.Errorf("consoleURL(%s) = %s, want %s", addr, got, want)
		}
	}
}

// TestAnnounce: the network can only open the console when the user asked for that, and
// then it is said.
func TestAnnounce(t *testing.T) {
	for _, c := range []struct {
		ip, url string
		warned  bool
	}{
		{"127.0.0.1", "http://127.0.0.1:8081 (port 8080 is taken)", false},
		{"::", "http://localhost:8081 (port 8080 is taken)", true},
		{"192.168.0.7", "http://192.168.0.7:8081 (port 8080 is taken)", true},
	} {
		var out bytes.Buffer
		announce(&out, english, &net.TCPAddr{IP: net.ParseIP(c.ip), Port: 8081}, " (port 8080 is taken)")
		if !strings.HasPrefix(out.String(), "tmula is ready: "+c.url+"\n") || !strings.Contains(out.String(), "Press Ctrl-C to stop it.\n") {
			t.Errorf("%s: want the address and how to stop, got:\n%s", c.ip, out.String())
		}
		if warned := strings.Contains(out.String(), "anyone on your network"); warned != c.warned {
			t.Errorf("%s: warned about the network = %v, want %v:\n%s", c.ip, warned, c.warned, out.String())
		}
	}
}

// TestServeConsole: by the time the console waits for Ctrl-C it answers.
func TestServeConsole(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	free.Close()
	_, o := serveFlags(english)
	o.addr, o.store = addr, "none"
	answered := 0
	o.interrupted = func() (context.Context, context.CancelFunc) {
		if resp, err := http.Get("http://" + addr + "/healthz"); err == nil {
			answered = resp.StatusCode
			resp.Body.Close()
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx, cancel
	}
	out := captureStdout(t, func() error { return serveConsole(o, english, false) })
	if answered != http.StatusOK || !strings.Contains(out, "http://"+addr) {
		t.Errorf("healthz = %d, want 200, and the address in:\n%s", answered, out)
	}
}

// TestStopAtOnce: browsers keep a connection open in case they need it. Ctrl-C must not
// wait for that one.
func TestStopAtOnce(t *testing.T) {
	eng, err := localEngine()
	if err != nil {
		t.Fatal(err)
	}
	spare, err := net.Dial("tcp", strings.TrimPrefix(eng.base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer spare.Close()
	if err := getJSON(context.Background(), eng.base+"/healthz", nil); err != nil {
		t.Fatal(err) // the engine has taken both connections by now
	}
	began := time.Now()
	eng.stop()
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("it took %s to stop, want a moment", took)
	}
	if _, err := http.Get(eng.base + "/healthz"); err == nil {
		t.Error("the engine still answers")
	}
}

// TestServeMisuse: words in the wrong place are answered with the right line to type.
func TestServeMisuse(t *testing.T) {
	err := run([]string{"--lang", "en", "demo"})
	if err == nil || !strings.Contains(err.Error(), "demo --lang en") {
		t.Errorf("err = %v, want the command in its place", err)
	}
	file := filepath.Join(t.TempDir(), "my.log")
	if err := os.WriteFile(file, demo.AccessLog, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"--lang", "en", file}); err == nil || !strings.Contains(err.Error(), file+" --lang en") {
		t.Errorf("err = %v, want the file in its place", err)
	}
	if err := run([]string{"serve", "8081"}); err == nil || !strings.Contains(err.Error(), `"8081"`) {
		t.Errorf("err = %v, want it to name what is too much", err)
	}
}

// TestDemoShopOpensOnce: the console may ask for the shop as often as it likes, and
// always gets the same one. Two shops would mean two addresses in one story.
func TestDemoShopOpensOnce(t *testing.T) {
	shop := &demoShop{}
	first, log, err := shop.open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := shop.open(context.Background())
	if err != nil || first != second {
		t.Fatalf("second call = %q, %v; want the same shop at %s", second, err, first)
	}
	if string(log) != string(demo.AccessLog) {
		t.Error("the shop does not come with the sample log")
	}
	resp, err := http.Get(first + "/browse")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /browse = %d, want 200", resp.StatusCode)
	}
	http.DefaultClient.CloseIdleConnections()
	shop.close()
	shop.close() // closing a closed shop is fine
	if _, err := http.Get(first + "/browse"); err == nil {
		t.Error("the shop still answers after close")
	}
	if again, _, err := shop.open(context.Background()); err != nil || again == "" {
		t.Errorf("open after close = %q, %v; want a new shop", again, err)
	}
	shop.close()
}

// TestKeepResults: results of `tmula run` are kept in the user's own folder, so that a
// console started later shows them.
func TestKeepResults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	sut := okServer(t)
	captureStdout(t, func() error {
		return runScenario([]string{"--target", sut, "--get", "/", "--users", "3"})
	})
	eng, err := localEngine(api.WithStore(ownFolder()))
	if err != nil {
		t.Fatal(err)
	}
	defer eng.stop()
	runs, err := eng.srv.Runs(10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %v, %v; want the one that was played by another engine", runs, err)
	}
	if runs[0].Name != "GET /" || runs[0].Target != sut {
		t.Errorf("run = %q on %q, want a name that says what was tested", runs[0].Name, runs[0].Target)
	}
}
