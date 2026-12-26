package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/domain"
)

// engine is what plays a run: a control plane in this process, or one that already
// runs elsewhere.
type engine struct {
	srv  *api.Server // nil when it runs elsewhere
	base string
	stop func()
	// tidying, if set, is told when stop has to wait for a run that is deleting its test
	// accounts.
	tidying func()
}

// remoteEngine talks to an engine that somebody else started, and will stop.
func remoteEngine(base string) *engine {
	return &engine{base: strings.TrimRight(base, "/"), stop: func() {}}
}

// notRunning says in plain words that nothing answers where the user expects an
// engine. Any other error stays what it is.
func notRunning(l lang, base string, err error) error {
	var op *net.OpError
	if !errors.As(err, &op) || op.Op != "dial" {
		return err
	}
	return l.fail(
		fmt.Sprintf("no tmula answers at %s. Start one there with: tmula serve", base),
		fmt.Sprintf("%s 주소에 떠 있는 tmula가 없어요. 그 컴퓨터에서 tmula serve로 켜 주세요", base))
}

// localEngine starts an engine for one run, on a port of its own that only this
// machine can reach.
func localEngine(opts ...api.Option) (*engine, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("start the engine: %w", err)
	}
	return serveEngine(ln, opts...), nil
}

// serveEngine answers on ln, with the console, until it is stopped.
func serveEngine(ln net.Listener, opts ...api.Option) *engine {
	srv, handler := newEngineServer(domain.RoleLocal, opts...)
	httpSrv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = httpSrv.Serve(ln) }()
	e := &engine{srv: srv, base: "http://" + ln.Addr().String()}
	e.stop = func() {
		runs, endRuns := context.WithTimeout(context.Background(), 5*time.Second)
		defer endRuns()
		_ = srv.Shutdown(runs, e.tidying)
		// Answers on their way get a moment to arrive. No longer: browsers open
		// connections in advance, and a polite end would wait five seconds for one
		// that was never used.
		web, endWeb := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer endWeb()
		if httpSrv.Shutdown(web) != nil {
			_ = httpSrv.Close()
		}
	}
	return e
}

// start hands a run to the engine and sets it off. In this process it goes through
// the Go API: the secret of a credential carries json:"-", so a request over HTTP
// would silently lose it.
func (e *engine) start(ctx context.Context, spec api.RunSpec) (runID string, err error) {
	if e.srv != nil {
		id, err := e.srv.CreateExperiment(spec)
		if err != nil {
			return "", err
		}
		run, err := e.srv.StartRun(id)
		return string(run), err
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := postJSON(ctx, e.base+"/api/experiments", spec, &created); err != nil {
		return "", fmt.Errorf("create experiment: %w", err)
	}
	var started struct {
		RunID string `json:"runId"`
	}
	if err := postJSON(ctx, e.base+"/api/experiments/"+created.ID+"/run", nil, &started); err != nil {
		return "", fmt.Errorf("start run: %w", err)
	}
	return started.RunID, nil
}

// stoppedByUser is the reason a run ends with when the user pressed Ctrl-C.
const stoppedByUser = "stopped with Ctrl-C"

const (
	// windDown is how long a run that was called off may take to work out what it has
	// seen.
	windDown = time.Minute
	// tidyUp is how long it may take to delete the accounts it signed up: a little more
	// than the engine allows itself.
	tidyUp = 11 * time.Minute
)

// follow waits for a run to end and returns its report. When stop or ctx is done first,
// the load is called off; the report then says what was learned up to there. No limit cuts
// off the deleting of test accounts, or they would stay on the server.
func (e *engine) follow(ctx, stop context.Context, runID string, show func(api.Live)) (cliReport, error) {
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		select {
		case <-stop.Done():
			e.kill(ctx, runID, stoppedByUser)
		case <-ended:
		}
	}()

	e.watch(ctx, runID, show)
	rep, err := e.report(ctx, runID)
	if ctx.Err() == nil {
		return rep, err
	}
	late, cancel := context.WithTimeout(context.Background(), tidyUp)
	defer cancel()
	e.kill(late, runID, context.Cause(ctx).Error())
	e.watch(late, runID, show) // until it is over, or says nothing any more
	last, end := context.WithTimeout(context.Background(), windDown)
	defer end()
	return e.report(last, runID)
}

func (e *engine) kill(ctx context.Context, runID, reason string) {
	_ = postJSON(ctx, e.base+"/api/runs/"+runID+"/kill?reason="+url.QueryEscape(reason), nil, nil)
}

// report waits for the report of a run that has ended.
func (e *engine) report(ctx context.Context, runID string) (cliReport, error) {
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for {
		var rep cliReport
		if err := getJSON(ctx, e.base+"/api/runs/"+runID+"/report", &rep); err != nil {
			return cliReport{}, err
		}
		switch rep.Run.Status {
		case "completed", "failed", "killed":
			if !rep.Going {
				return rep, nil
			}
		}
		select {
		case <-ctx.Done():
			return cliReport{}, ctx.Err()
		case <-tick.C:
		}
	}
}

// streamSilence is how long the progress stream may say nothing. A healthy one
// speaks four times a second.
const streamSilence = 10 * time.Second

// watch passes on the progress of a run until it ends. It is for the eyes only: an
// engine that cannot tell, or stops telling, costs nothing but the progress line.
func (e *engine) watch(ctx context.Context, runID string, show func(api.Live)) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	silence := time.AfterFunc(streamSilence, cancel)
	defer silence.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.base+"/api/runs/"+runID+"/stream", nil)
	if err != nil {
		return
	}
	resp, err := streamClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(nil, 4<<20) // a long journey makes a long line
	for lines.Scan() {
		data, ok := bytes.CutPrefix(lines.Bytes(), []byte("data: "))
		if !ok {
			continue
		}
		silence.Reset(streamSilence)
		var now struct {
			Live api.Live `json:"live"`
		}
		if json.Unmarshal(data, &now) == nil {
			show(now.Live)
		}
	}
}

// httpClient bounds every request on its own: without that, one connection that
// never answers would hold up the wait for a report until the run's time is up.
var httpClient = &http.Client{Timeout: 10 * time.Second}

// streamClient has no such bound, because a stream lasts as long as its run; watch
// notices when it falls silent.
var streamClient = &http.Client{}

func postJSON(ctx context.Context, url string, body, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return doJSON(req, out)
}

func getJSON(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	return doJSON(req, out)
}

func doJSON(req *http.Request, out any) error {
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		// Surface a truncated/partial read as the network error it is, rather than
		// letting a half-read body fall through into a confusing JSON decode error.
		return fmt.Errorf("read response from %s: %w", req.URL.Path, err)
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s: %s", req.Method, req.URL.Path, resp.Status, strings.TrimSpace(string(body)))
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decode response from %s: %w", req.URL.Path, err)
		}
	}
	return nil
}
