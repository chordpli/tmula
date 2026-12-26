// Command tmula is the tmula entrypoint. The same binary runs as a
// self-contained local engine or as a master/worker in distributed mode,
// serving the control-plane API and the embedded web UI.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"google.golang.org/grpc"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/cluster"
	"github.com/chordpli/tmula/server/internal/cluster/clusterpb"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/importer"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/store"
	"github.com/chordpli/tmula/server/internal/web"
)

// version is set at build time by releases and `make build`: -ldflags "-X main.version=…".
var version string

func init() {
	if version == "" {
		version = moduleVersion()
	}
}

// moduleVersion is what Go wrote into the binary, so that a tmula from `go install` knows
// its version as well.
func moduleVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func main() {
	args := os.Args[1:]
	os.Exit(exitCode(run(args), langOf(args)))
}

// exitCode says on stderr what went wrong, unless the screen already does, and turns
// it into the code the command ends with. The gates have codes of their own, so that
// a pipeline can tell "something was found" from "this change broke something new".
func exitCode(err error, l lang) int {
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errSaid):
		return 1
	case errors.Is(err, errFindings):
		fmt.Fprintln(os.Stderr, err)
		return 2
	case errors.Is(err, errNewFindings):
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	fmt.Fprintln(os.Stderr, l.say("error: ", "오류: ")+l.words(err))
	return 1
}

// packageRE finds the names of our packages in front of an error or a part of one.
// They mean nothing to the user, unlike the "store" in "GET /store: refused".
var packageRE = regexp.MustCompile(`(^|: )(?:(?:api|auth|cluster|importer|load|safety|scenariofile|store|workload): )+`)

// run carries out one command. Without one, tmula opens its console.
func run(args []string) error {
	if len(args) == 0 {
		return serve(args, true)
	}
	word := args[0]
	switch word {
	case "-h", "-help", "--help":
		return help(args[1:])
	case "-v":
		word = "version"
	}
	c := commandNamed(word)
	if c == nil && isFile(word) {
		// `tmula access.log` is short for `tmula run access.log`.
		c = commandNamed("run")
		c.run = func([]string) error { return playRun(args, untilInterrupted) }
	}
	if c != nil {
		if c.quiet {
			// What the engine logs is for the people who operate it as a server.
			slog.SetDefault(slog.New(slog.DiscardHandler))
		}
		err := c.run(args[1:])
		if errors.Is(err, flag.ErrHelp) {
			page := []string{c.name, "--lang", string(langOf(args))}
			if errors.Is(err, errHelpAll) {
				page = append(page, "--all")
			}
			return help(page)
		}
		return err
	}
	if strings.HasPrefix(word, "-") {
		err := serve(args, true)
		if errors.Is(err, flag.ErrHelp) {
			return help([]string{"--lang", string(langOf(args))})
		}
		return err
	}
	return unknownCommand(word, langOf(args))
}

func isFile(name string) bool {
	info, err := os.Stat(name)
	return err == nil && !info.IsDir()
}

// unknownCommand never starts anything: a typo that opens a server is the last thing
// anybody expects.
func unknownCommand(word string, l lang) error {
	if strings.Contains(word, "://") {
		line := commandLine([]string{"access.log", "--target", word})
		return l.fail("to test "+word+", give tmula the access log of its visitors: "+line,
			word+" 서버를 시험하려면 그곳의 액세스 로그가 필요해요: "+line)
	}
	if strings.ContainsAny(word, "./") {
		_, err := readSource(word, importer.AccessLogOptions{}, l) // says what is wrong with it: it isn't there, or a folder
		return err
	}
	var known []string
	for _, c := range commands() {
		known = append(known, c.name)
	}
	if hit := nearest(word, known); hit != "" {
		return l.fail(
			fmt.Sprintf("unknown command %q. Did you mean %q?", word, hit),
			fmt.Sprintf("%q 명령은 없어요. 혹시 %q인가요?", word, hit))
	}
	return l.fail(
		fmt.Sprintf("unknown command %q. All commands: tmula help", word),
		fmt.Sprintf("%q 명령은 없어요. 쓸 수 있는 명령은 tmula help로 볼 수 있어요", word))
}

// serveRole starts a member of a cluster: the control plane with its console for a
// master, the gRPC service for a worker. Operators start these from scripts and read
// their log, so nothing here talks to a person at a terminal.
func serveRole(o *serveOptions, l lang) error {
	addr := cmp.Or(o.addr, ":8080")
	role, err := domain.ParseRole(o.role)
	if err != nil {
		return err
	}
	slog.Info("starting tmula", "role", role, "addr", addr, "version", version)

	// A worker serves the gRPC cluster service (master/local serve the HTTP
	// control plane + UI below).
	if role == domain.RoleWorker {
		return runWorker(addr)
	}

	// A --workers list (if any) becomes the default worker pool for experiments
	// that do not specify their own.
	defaultWorkers := splitCSV(o.workers)
	if len(defaultWorkers) > 0 {
		slog.Info("default worker pool configured", "workers", defaultWorkers)
	}

	persistStore, closeStore, err := setupStore(role, o.store, resolveDSN(o.dbDSN), l)
	if err != nil {
		return err
	}
	defer closeStore()

	shop := &demoShop{}
	defer shop.close()
	apiSrv, handler := newEngineServer(role,
		api.WithDefaultWorkers(defaultWorkers),
		api.WithStore(persistStore),
		api.WithAllowExec(o.allowExec),
		api.WithAllowedHosts(o.allowHosts),
		api.WithDemo(shop.open),
	)

	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := untilInterrupted()
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		// Each shutdown gets its own 5s budget: a shared context would let a slow
		// in-flight-run drain consume the whole deadline, leaving srv.Shutdown no
		// time and leaking the HTTP listener.
		apiCtx, apiCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer apiCancel()
		_ = apiSrv.Shutdown(apiCtx, func() { // cancel and drain in-flight runs first
			slog.Warn("deleting the test accounts of a run before the end; another signal quits at once and leaves them on the server")
		})
		srvCtx, srvCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer srvCancel()
		return srv.Shutdown(srvCtx)
	case err := <-errCh:
		return err
	}
}

// newEngineServer assembles the engine's HTTP surface shared by all commands that
// have one: /healthz, the control plane under /api, and the
// embedded web console under everything else. The scenario importer is wired
// here — stats-aware, so POST /api/import always carries the import coverage
// report in production (a regression once slipped in when each server listed
// its own importer option). Extra options extend the API server (worker pool,
// store) without the callers re-listing the shared wiring.
func newEngineServer(role domain.Role, opts ...api.Option) (*api.Server, http.Handler) {
	// Let the UI prefill an experiment from an uploaded OpenAPI spec, HAR
	// capture, or access log. The conversion lives in cmd/tmula (which already
	// depends on importer + scenariofile) and is injected so the api package
	// avoids the cycle.
	opts = append(opts, api.WithImporter(importRunSpecWithStats))
	apiSrv := api.NewServer(load.NewRESTAdapter(30*time.Second), opts...)

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"status":"ok","role":%q,"version":%q}`, role, version)
	})
	mux.Handle("/api/", http.StripPrefix("/api", apiSrv.Handler()))
	mux.Handle("/", web.Handler())
	return apiSrv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// In a frame of theirs, other web sites could have the user click in here unknowingly.
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

// runWorker serves the gRPC cluster service: a master distributes shards of a
// run to workers, which execute them and stream results back.
func runWorker(addr string) error {
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("worker: listen on %s: %w", addr, err)
	}
	gs := grpc.NewServer()
	clusterpb.RegisterClusterServiceServer(gs, cluster.NewWorkerServer())
	slog.Info("worker serving gRPC cluster service", "addr", addr)

	ctx, stop := untilInterrupted()
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		// GracefulStop makes Serve return grpc.ErrServerStopped; that is the normal
		// shutdown path, not a failure, so don't surface it as a serve error.
		if err := gs.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		gs.GracefulStop()
		return nil
	case err := <-errCh:
		return fmt.Errorf("worker: serve: %w", err)
	}
}

// splitCSV parses a comma-separated flag value into trimmed, non-empty entries.
// A blank value yields nil, which the control plane treats as "run locally".
func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// resolveDSN returns the Postgres DSN: the --db-dsn flag when set, else the
// TMULA_DB_DSN environment variable. The flag wins so an explicit value can
// override an inherited environment.
func resolveDSN(flagDSN string) string {
	if strings.TrimSpace(flagDSN) != "" {
		return flagDSN
	}
	return strings.TrimSpace(os.Getenv("TMULA_DB_DSN"))
}

// setupStore opens the place where results are kept, and returns with it what has to run
// when tmula stops. That is never nil.
//
//   - A master with a DSN uses Postgres. If the database can't be reached, it does not
//     start: whoever asked for a database must not find the results gone.
//   - A dataPath is a file with all results in it. It is read now, unless it is not there
//     yet, and written at the end. If it can't be read, tmula does not start either: it
//     would end with an empty file in its place.
//   - "none" keeps nothing, and without any wish the results go to tmula's own folder.
func setupStore(role domain.Role, dataPath, dataDSN string, l lang) (store.Store, func(), error) {
	noop := func() {}

	switch {
	case role == domain.RoleMaster && dataDSN != "":
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		pg, err := store.NewPostgresStore(ctx, dataDSN)
		if err != nil {
			return nil, noop, fmt.Errorf("setup store: %w", err)
		}
		if err := pg.Migrate(ctx); err != nil {
			pg.Close()
			return nil, noop, fmt.Errorf("setup store: migrate: %w", err)
		}
		slog.Info("using postgres store")
		return pg, pg.Close, nil
	case dataPath == "none":
		return store.NewMemStore(), noop, nil
	case dataPath == "":
		return ownFolder(), noop, nil
	}

	mem := store.NewMemStore()
	switch err := mem.LoadFromFile(dataPath); {
	case errors.Is(err, os.ErrNotExist):
		slog.Info("no existing store snapshot; starting empty", "path", dataPath)
	case err != nil:
		why := errors.Unwrap(err)
		if file := (*fs.PathError)(nil); errors.As(err, &file) {
			why = file.Err // the path is in the sentence already
		}
		return nil, noop, l.fail(
			fmt.Sprintf("the results in %q can't be read: %v. Move it away or choose another file with --store", dataPath, why),
			fmt.Sprintf("%q에 있는 결과를 읽을 수 없어요: %v. 그것을 다른 곳으로 옮기거나 --store로 다른 파일을 고르세요", dataPath, why))
	default:
		slog.Info("loaded store snapshot", "path", dataPath)
	}
	closer := func() {
		if err := mem.SaveToFile(dataPath); err != nil {
			slog.Error("could not write store snapshot", "path", dataPath, "err", err)
			return
		}
		slog.Info("wrote store snapshot", "path", dataPath)
	}
	return mem, closer, nil
}
