package load

import (
	"context"
	"errors"
	"net"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"
)

// errDropped is the error of a request that the server took and hung up on.
var errDropped = errors.New("the server closed the connection without an answer")

// line is a connection that knows how many answers it has brought.
type line struct {
	net.Conn
	answers atomic.Int64
}

func lineOf(c net.Conn) *line {
	if secure, ok := c.(interface{ NetConn() net.Conn }); ok {
		c = secure.NetConn()
	}
	l, _ := c.(*line)
	return l
}

// freshFor is how long a connection may have been idle for us to blame the server when it
// is gone. Every server closes one that nobody uses, some after two seconds, and the
// request that meets this moment has to be sent again.
const freshFor = time.Second

// watcher sees what net/http keeps to itself. When a server hangs up without an answer,
// net/http sends a GET once more on another connection. To a visitor that may be as good
// as an answer, but a server that crashes under load would pass for a healthy one.
type watcher struct {
	mu      sync.Mutex
	line    *line // what the request went out on, nil before that
	idle    time.Duration
	written bool
	sent    bool // a request went out in full, whatever came of it
	dropped bool

	again func(context.Context) error // see RenderedRequest.Again; may be nil
	// moves is how many redirects were followed, and waited how long our own cap held them
	// up. Only the goroutine that sends the request touches them.
	moves  int
	waited time.Duration
}

func (w *watcher) watch(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(c httptrace.GotConnInfo) {
			w.mu.Lock()
			again := w.line != nil
			if again {
				// A server that closes every connection after one answer, and doesn't say so,
				// has done nothing wrong.
				w.dropped = w.dropped || w.written && w.idle < freshFor && w.line.answers.Load() > 1
			}
			w.line, w.idle, w.written = lineOf(c.Conn), c.IdleTime, false
			w.mu.Unlock()
			if again {
				_ = w.more(ctx) // when the run has been stopped, ctx ends the request as well
			}
		},
		WroteRequest: func(i httptrace.WroteRequestInfo) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.written = i.Err == nil
			w.sent = w.sent || w.written
		},
		GotFirstResponseByte: func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.line != nil {
				w.line.answers.Add(1)
			}
		},
	})
}

// moved is called when the server sends the visitor on to another address.
func (w *watcher) moved(ctx context.Context) error {
	w.mu.Lock()
	w.line = nil
	w.mu.Unlock()
	w.moves++
	return w.more(ctx)
}

// more is called before another request goes out for the same one.
func (w *watcher) more(ctx context.Context) error {
	if w.again == nil {
		return nil
	}
	start := time.Now()
	defer func() { w.waited += time.Since(start) }()
	return w.again(ctx)
}

func (w *watcher) hungUp() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dropped
}

func (w *watcher) wentOut() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sent
}
