package api

import (
	"strconv"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

// nextID returns an id no earlier run has, not even one from before a restart or
// from another process writing to the same history: the clock in milliseconds,
// moved on when two are asked for at once. In base 36 it is short enough to read
// out, and ids sort by age.
func (s *Server) nextID(prefix string) domain.ID {
	for {
		last := s.seq.Load()
		next := max(last+1, time.Now().UnixMilli())
		if s.seq.CompareAndSwap(last, next) {
			return domain.ID(prefix + "-" + strconv.FormatInt(next, 36))
		}
	}
}

// registerRunLocked records a run in the registry and its insertion order. The
// caller must hold s.mu.
func (s *Server) registerRunLocked(id domain.ID, rs *runState) {
	s.runs[id] = rs
	s.runOrder = append(s.runOrder, id)
}

// enforceRunCapLocked forgets the oldest runs that are over, until there are no more than
// limit, and the plans that only they had: there may be passwords in those. A run that is
// still going on is never forgotten, not even while it only deletes its accounts. The
// caller holds s.mu.
func (s *Server) enforceRunCapLocked(limit int) {
	if limit <= 0 || len(s.runs) <= limit {
		return
	}
	kept := make([]domain.ID, 0, len(s.runOrder))
	plans := map[domain.ID]bool{} // of the runs that go, and whether one that stays has it too
	for _, id := range s.runOrder {
		plan := s.runs[id].plan()
		if len(s.runs) > limit && !s.runs[id].going() {
			delete(s.runs, id)
			plans[plan] = false
			continue
		}
		kept = append(kept, id)
		plans[plan] = true
	}
	s.runOrder = kept
	for plan, used := range plans {
		if !used {
			delete(s.specs, plan)
		}
	}
}
