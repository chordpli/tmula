package api

import (
	"context"
	"sync"
	"time"

	"github.com/chordpli/tmula/server/internal/verdict"
)

const (
	// stallTick is how often the watch looks, stallLeast how late a look may come before
	// it counts. A few milliseconds are what any computer does.
	stallTick  = 10 * time.Millisecond
	stallLeast = 50 * time.Millisecond
)

// stallWatch notes when this computer stands still during a run: its own timer comes
// late. Everything that is under way then looks slow, and it is not the target's doing.
type stallWatch struct {
	mu     sync.Mutex
	stalls []verdict.Stall
}

// run watches until ctx ends. It sleeps nearly all of the time.
func (w *stallWatch) run(ctx context.Context) {
	for due := time.Now().Add(stallTick); ctx.Err() == nil; {
		time.Sleep(time.Until(due))
		now := time.Now()
		w.woke(due, now)
		due = now.Add(stallTick)
	}
}

// woke takes a timer that was due at one time and went off at another.
func (w *stallWatch) woke(due, now time.Time) {
	if late := now.Sub(due); late >= stallLeast {
		w.mu.Lock()
		w.stalls = append(w.stalls, verdict.Stall{From: due, For: late})
		w.mu.Unlock()
	}
}

func (w *stallWatch) seen() []verdict.Stall {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]verdict.Stall(nil), w.stalls...)
}
