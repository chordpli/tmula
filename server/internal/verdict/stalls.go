package verdict

import (
	"slices"
	"sort"
	"time"

	"github.com/chordpli/tmula/server/internal/obs"
)

// Stall is a time during which the computer this runs on stood still: a timer of our
// own that was due came late. Whatever was under way then took longer than the target
// needed for it.
type Stall struct {
	From time.Time
	For  time.Duration
}

// Stood says how often the computer this runs on stood still during a run, and for how
// long in all.
type Stood struct {
	Times   int     `json:"times"`
	Seconds float64 `json:"seconds"`
}

// noticeableStall is how long that may be, in seconds and all in all, before it can
// change a result. A computer that is up to the job has none at all; one that is busy
// with other things had 11 seconds and more in 40.
const noticeableStall = 1

// untimedShare is how much of a run it may stand still for until nothing it timed can be
// trusted, however short the run is. The standstills our timer notices are only the worst of it then: whatever runs
// on this computer, often the target as well, is slow in between, too. With a tenth of the
// time lost healthy servers were all found healthy, with a third and more they were not.
const untimedShare = 0.2

func stood(stalls []Stall) Stood {
	s := Stood{Times: len(stalls)}
	for _, x := range stalls {
		s.Seconds += x.For.Seconds()
	}
	return s
}

// withoutStalls is the run as it would look had our own computer never stood still:
// that time is taken off every request that was under way. This is generous to the
// target, which may have been busy with the request all the same. So whatever still
// goes wrong did go wrong, and whatever does not may have been our own doing.
//
// Once too much of the run is lost, see untimedShare, only errors are left to go by: no
// answer is slow, and a crowd that got none in time may have been ours to keep waiting. What
// it would have been nobody knows, so that request says as little as one that was never sent,
// but for one thing: whoever sent it has been there.
func (in Input) withoutStalls() Input {
	stalls := slices.Clone(in.Stalls)
	sort.Slice(stalls, func(i, j int) bool { return stalls[i].From.Before(stalls[j].From) })
	longest := time.Duration(0)
	for _, s := range stalls {
		longest = max(longest, s.For)
	}
	in.untimed = stood(stalls).Seconds >= untimedShare*in.seconds()
	in.Stalls = nil
	in.Requests = slices.Clone(in.Requests)
	for i := range in.Requests {
		r := &in.Requests[i]
		if in.untimed && r.Phase == Crowd && r.Class == obs.TimeoutClass {
			r.NotSent = true
		}
		if r.Failed {
			continue // an error is one however long it took
		}
		from, lost := r.start(), time.Duration(0)
		first := sort.Search(len(stalls), func(i int) bool { return !stalls[i].From.Add(longest).Before(from) })
		for _, s := range stalls[first:] {
			if !s.From.Before(r.End) {
				break
			}
			began, ended := s.From, s.From.Add(s.For)
			if began.Before(from) {
				began = from
			}
			if ended.After(r.End) {
				ended = r.End
			}
			lost += max(0, ended.Sub(began))
		}
		if lost > 0 {
			took := max(r.End.Sub(from)-lost, 0)
			r.LatencyMs, r.End = float64(took)/float64(time.Millisecond), from.Add(took)
		}
	}
	return in
}

// seconds is how long the run took, from its first request to its last answer.
func (in Input) seconds() float64 {
	var from, to time.Time
	for i, r := range in.Requests {
		if began := r.start(); i == 0 || began.Before(from) {
			from = began
		}
		if r.End.After(to) {
			to = r.End
		}
	}
	return to.Sub(from).Seconds()
}

// maybeOurs takes a step that looked bad as it was measured, and is fine without the
// time our own computer stood still. Nobody can tell which it was, so it is neither
// blamed nor cleared.
func maybeOurs(measured, without Step) Step {
	fine := without.State == StateOK || without.State == StateThin
	if !fine || (measured.State != StateBroken && measured.State != StateFailing) {
		return without
	}
	measured.State, measured.Cause, measured.TriesLeft = StateFailing, CauseUnclear, 0
	measured.BrokeAt, measured.FromStart, measured.others = nil, false, nil
	measured.Stalled = true
	return measured
}
