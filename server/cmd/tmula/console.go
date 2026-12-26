package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/store"
)

// serveOptions are the flags of `tmula` and `tmula serve`.
type serveOptions struct {
	addr       string
	noBrowser  bool
	allowHosts []string
	store      string
	allowExec  bool

	// The flags below make it part of a cluster; see serveRole.
	role, workers, dbDSN string

	version bool

	interrupted func() (context.Context, context.CancelFunc)
}

func serveFlags(l lang) (*flag.FlagSet, *serveOptions) {
	fs, o := newFlags("tmula serve", l), &serveOptions{interrupted: untilInterrupted}
	fs.StringVar(&o.addr, "addr", "", addrUsage(l))
	fs.BoolVar(&o.noBrowser, "no-browser", false, noBrowserUsage(l))
	fs.Func("allow-host", l.say(
		"`name` the console is opened under besides localhost, e.g. behind a proxy; repeat it for more",
		"localhost 말고 콘솔을 열 때 쓰는 `이름`. 프록시 뒤에 둘 때 필요하고, 여러 번 쓸 수 있어요"),
		func(v string) error { o.allowHosts = append(o.allowHosts, v); return nil })
	fs.StringVar(&o.store, "store", "", l.say(
		"keep the results in this `file` instead of tmula's own folder; none keeps nothing",
		"결과를 tmula 폴더 대신 이 `파일`에 남겨요. none을 쓰면 남기지 않아요"))
	fs.BoolVar(&o.allowExec, "allow-exec", false, l.say(
		"allow scenarios to get tokens from a command on this machine; only if you trust everyone who can open the console",
		"시나리오가 이 컴퓨터의 명령으로 토큰을 받아 오게 허용해요. 콘솔을 열 수 있는 사람을 모두 믿을 때만 쓰세요"))
	fs.StringVar(&o.role, "role", "local", l.say(
		"`part` this one plays: local, master or worker. Without --addr it is then open to the network, on port 8080",
		"이 tmula가 맡을 `역할`. local, master, worker. --addr이 없으면 네트워크에 열린 8080 포트를 써요"))
	fs.StringVar(&o.workers, "workers", "", l.say(
		"`addresses` of the workers, separated by commas",
		"워커들의 `주소`. 쉼표로 구분해요"))
	fs.StringVar(&o.dbDSN, "db-dsn", "", l.say(
		"`address` of the Postgres database a master keeps the results in (default: $TMULA_DB_DSN)",
		"master가 결과를 남길 Postgres `주소`(기본값: $TMULA_DB_DSN)"))
	fs.BoolVar(&o.version, "version", false, l.say("print the version", "버전을 출력해요"))
	return fs, o
}

func addrUsage(l lang) string {
	return l.say(
		"`address` of the console (default: 127.0.0.1:8080, or the next free port)",
		"콘솔 `주소`(기본값: 127.0.0.1:8080, 쓰는 중이면 다음 빈 포트)")
}

func noBrowserUsage(l lang) string {
	return l.say("don't open the browser", "브라우저를 열지 않아요")
}

// serve starts the console, or a member of a cluster when --role or --workers say so.
func serve(args []string, browser bool) error {
	l := langOf(args)
	fs, o := serveFlags(l)
	rest, err := parseFlags(fs, args, l)
	switch {
	case err != nil:
		return err
	case o.version:
		fmt.Println(version)
		return nil
	case len(rest) > 0 && commandNamed(rest[0]) != nil:
		// "tmula --lang ko demo"
		right := commandLine(first(rest[0], args))
		return l.fail("the command comes first: "+right, "명령을 맨 앞에 쓰세요: "+right)
	case len(rest) > 0 && isFile(rest[0]):
		// "tmula --lang ko access.log"
		right := commandLine(first(rest[0], args))
		return l.fail("the file comes first: "+right, "파일을 맨 앞에 쓰세요: "+right)
	case len(rest) > 0:
		return unexpected(l, fs, rest[0])
	}
	if set := given(fs); set["role"] || set["workers"] {
		return serveRole(o, l)
	}
	// People at a terminal need to hear about trouble, not about every request.
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	return serveConsole(o, l, browser && !o.noBrowser)
}

// first puts a word in front of the others.
func first(word string, args []string) []string {
	others := slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == word })
	return append([]string{word}, others...)
}

func serveConsole(o *serveOptions, l lang, browser bool) error {
	ln, moved, err := listenConsole(o.addr, l)
	if err != nil {
		return err
	}
	st, closeStore, err := setupStore(domain.RoleLocal, o.store, "", l)
	if err != nil {
		return err
	}
	defer closeStore()
	shop := &demoShop{}
	defer shop.close()
	eng := serveEngine(ln, api.WithStore(st), api.WithDemo(shop.open), api.WithAllowExec(o.allowExec), api.WithAllowedHosts(o.allowHosts))
	eng.tidying = func() {
		fmt.Fprintln(os.Stderr, l.say(
			"Deleting the test accounts of the last run first. Ctrl-C again quits at once and leaves them on the server.",
			"마지막 실행의 시험용 계정을 먼저 지우고 있어요. 한 번 더 누르면 계정을 서버에 남긴 채 바로 끝나요."))
	}
	defer eng.stop()

	announce(os.Stdout, l, ln.Addr(), moved)
	stop, release := o.interrupted()
	defer release()
	if browser {
		if _, tty := terminalSize(os.Stdout); tty {
			// The address is on the screen, so a machine without a browser loses nothing.
			_ = openBrowser(consoleURL(ln.Addr().String()))
		}
	}
	<-stop.Done()
	return nil
}

// announce says where the console is, who else can open it and how to stop it.
func announce(w io.Writer, l lang, addr net.Addr, moved string) {
	fmt.Fprintln(w, l.say("tmula is ready: ", "tmula를 열었어요: ")+consoleURL(addr.String())+moved)
	if exposed(addr) {
		fmt.Fprintln(w, l.say(
			"Careful: anyone on your network can open this address and start runs from this machine.",
			"주의하세요. 같은 네트워크에 있는 사람은 누구나 이 주소를 열고 이 컴퓨터에서 실행을 시작할 수 있어요."))
	}
	fmt.Fprintln(w, l.say("Press Ctrl-C to stop it.", "멈추려면 Ctrl-C를 누르세요."))
}

// keptRuns is how many results stay on this machine. At a few hundred kilobytes each
// that is little, and nobody scrolls further back.
const keptRuns = 200

// ownFolder keeps what runs find in the user's own folder: a run from the terminal is
// then also in the console, and both survive a restart. Where there is no such folder
// (some CI machines), results last as long as the process.
func ownFolder() store.Store {
	dir, err := store.DefaultHistoryDir()
	if err != nil {
		return store.NewMemStore()
	}
	h, err := store.OpenHistory(dir, keptRuns)
	if err != nil {
		slog.Warn("results are not kept", "err", err)
		return store.NewMemStore()
	}
	return h
}

// The console's own ports, tried one after the other.
const (
	firstPort = 8080
	lastPort  = 8099
)

// listenConsole opens addr or, when the user has no wish, the first port that nobody
// uses. moved says which one was taken, for the line that announces the address.
func listenConsole(addr string, l lang) (ln net.Listener, moved string, err error) {
	if addr != "" {
		if _, err := strconv.Atoi(addr); err == nil {
			addr = net.JoinHostPort("127.0.0.1", addr) // just a port
		}
		ln, err := listen(addr)
		if errors.Is(err, errPortTaken) {
			return nil, "", l.fail(
				fmt.Sprintf("something else already uses %s. Choose another address with --addr, e.g. --addr 127.0.0.1:8081", addr),
				fmt.Sprintf("%s 주소는 다른 프로그램이 쓰고 있어요. --addr로 다른 주소를 고르세요. 예: --addr 127.0.0.1:8081", addr))
		}
		return ln, "", err
	}
	return firstFree(firstPort, lastPort, l)
}

func firstFree(from, to int, l lang) (net.Listener, string, error) {
	for port := from; port <= to; port++ {
		ln, err := listen(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if errors.Is(err, errPortTaken) {
			continue
		}
		moved := ""
		if port != from {
			moved = l.say(fmt.Sprintf(" (port %d is taken)", from), fmt.Sprintf(" (%d번 포트는 쓰는 중이에요)", from))
		}
		return ln, moved, err
	}
	return nil, "", l.fail(
		fmt.Sprintf("the ports %d to %d are all taken. Choose another one with --addr", from, to),
		fmt.Sprintf("%d번부터 %d번까지 포트를 모두 쓰고 있어요. --addr로 다른 포트를 고르세요", from, to))
}

var errPortTaken = errors.New("the port is taken")

// listen is net.Listen that also notices a server on the same port of another
// address. macOS would let us have 127.0.0.1:8080 next to one on *:8080, and from
// then on that server's own users would get our pages.
func listen(addr string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if port != "0" {
		ip := net.ParseIP(host)
		hosts := []string{host}
		if host == "" || host == "localhost" || (ip != nil && (ip.IsUnspecified() || ip.IsLoopback())) {
			hosts = []string{"127.0.0.1", "::1"}
		}
		for _, h := range hosts {
			if c, err := net.DialTimeout("tcp", net.JoinHostPort(h, port), 300*time.Millisecond); err == nil {
				c.Close()
				return nil, errPortTaken
			}
		}
	}
	ln, err := net.Listen("tcp", addr)
	if errors.Is(err, syscall.EADDRINUSE) {
		return nil, errPortTaken
	}
	return ln, err
}

// exposed reports whether other machines can reach an address.
func exposed(addr net.Addr) bool {
	tcp, ok := addr.(*net.TCPAddr)
	return ok && !tcp.IP.IsLoopback()
}

// consoleURL turns the address of a listener into one for a browser. One that listens
// everywhere is opened as localhost.
func consoleURL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err == nil && (host == "" || ip != nil && ip.IsUnspecified()) {
		addr = net.JoinHostPort("localhost", port)
	}
	return "http://" + addr
}
