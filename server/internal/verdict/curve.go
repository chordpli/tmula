package verdict

import (
	"math"
	"time"
)

// loadCurve reconstructs how much load the target was under at any moment of
// the crowd phase, from the requests themselves. Measuring it afterwards means
// the number is what really arrived, not what the plan asked for.
type loadCurve struct {
	t0, t1  time.Time
	seconds []loadSecond
	busiest float64 // requests/s in the busiest minute of the log, 0 = unknown
	perStep float64 // real people behind one step of the journey per second, 0 = unknown
	peak    Load
	// arrived is when the last visitor came, in seconds since the first. After that the
	// load only falls, so it is where the climb ended.
	arrived float64
	climb   float64 // for how many seconds the load was meant to rise
	atOnce  int     // see Load.AtOnce
	visits  int     // how many there were
	// followed is the share of the requests that only followed a redirect.
	followed float64
}

type loadSecond struct {
	started  float64 // requests started in this second, with those a redirect led to
	steps    float64 // how many of them were steps of the journey
	visitors float64 // average visitors on the site during it
}

// minBusiest is the slowest "busiest minute" in requests/s worth comparing with.
// "600 times your busiest minute" is true of a log with five requests a minute and
// tells nobody anything.
const minBusiest = 1

func newLoadCurve(in Input) *loadCurve {
	reqs := in.Requests
	c := &loadCurve{busiest: in.BusiestRPS, climb: in.CrowdSeconds}
	if c.busiest < minBusiest {
		c.busiest = 0
	}
	type span struct{ from, to time.Time }
	visits := make(map[string]*span)
	any := false
	for _, r := range reqs {
		if r.Phase != Crowd || r.NotSent {
			continue
		}
		s := r.start()
		if !any || s.Before(c.t0) {
			c.t0 = s
		}
		if !any || r.End.After(c.t1) {
			c.t1 = r.End
		}
		any = true
	}
	if !any {
		return c
	}
	n := int(c.t1.Sub(c.t0).Seconds()) + 1
	c.seconds = make([]loadSecond, n)
	addSpan := func(from, to float64) {
		for i := int(from); i <= int(to) && i < n; i++ {
			c.seconds[i].visitors += math.Min(to, float64(i+1)) - math.Max(from, float64(i))
		}
	}
	for _, r := range reqs {
		if r.Phase != Crowd || r.NotSent {
			continue
		}
		s := r.start()
		sec := &c.seconds[c.index(s)]
		sec.started += float64(1 + r.More)
		sec.steps++
		if r.Session == "" {
			// A run that does not identify its visitors (a distributed worker) still
			// knows how many requests were open at once.
			addSpan(s.Sub(c.t0).Seconds(), r.End.Sub(c.t0).Seconds())
			continue
		}
		v := visits[r.Session]
		if v == nil {
			visits[r.Session] = &span{s, r.End}
			continue
		}
		if s.Before(v.from) {
			v.from = s
		}
		if r.End.After(v.to) {
			v.to = r.End
		}
	}
	sent, steps := 0.0, 0.0
	for _, sec := range c.seconds {
		sent += sec.started
		steps += sec.steps
	}
	c.followed = 1 - steps/sent
	if len(visits) > 0 && in.VisitSeconds > 0 {
		// Little's law: people present = visits per second x how long each stays,
		// and visits per second = steps per second / steps per visit.
		c.perStep = in.VisitSeconds * float64(len(visits)) / steps
	}
	c.visits = len(visits)
	for _, v := range visits {
		from := v.from.Sub(c.t0).Seconds()
		addSpan(from, v.to.Sub(c.t0).Seconds())
		c.arrived = max(c.arrived, from)
	}
	switch {
	case len(visits) < 2:
		c.arrived = c.t1.Sub(c.t0).Seconds() // visitors are not told apart
		if in.CrowdSeconds == 0 {
			c.atOnce = len(visits) // unless there was only one
		}
	case c.arrived < oneMoment && in.CrowdSeconds == 0:
		c.atOnce = len(visits)
		if in.MostAtOnce > 0 {
			c.atOnce = min(c.atOnce, in.MostAtOnce)
		}
	}
	// When the load was held at the top for a while, the peak is what it was kept up at.
	// The best three seconds of that time would be a fluke, and a tenth more.
	width := loadWindow
	if in.CrowdSeconds > 0 {
		width = min(max(width, c.arrived-in.CrowdSeconds), maxPeakWindow)
	}
	for i := range c.seconds {
		if l := c.average(float64(i)+0.5, width); l.RPS > c.peak.RPS {
			c.peak = l
		}
	}
	return c
}

// maxPeakWindow is over how many seconds the peak is averaged at the most.
const maxPeakWindow = 10.0

func (c *loadCurve) index(t time.Time) int {
	i := int(t.Sub(c.t0).Seconds())
	return min(max(i, 0), len(c.seconds)-1)
}

// window averages the load over loadWindow seconds centered on sec. A single
// second is too noisy to quote: arrivals are random on purpose.
func (c *loadCurve) window(sec float64) Load { return c.average(sec, loadWindow) }

func (c *loadCurve) average(sec, width float64) Load {
	if len(c.seconds) == 0 {
		return Load{}
	}
	end := c.t1.Sub(c.t0).Seconds()
	from, to := math.Max(0, sec-width/2), math.Min(end, sec+width/2)
	if to-from < 1 {
		from, to = math.Max(0, to-1), math.Min(end, math.Max(0, to-1)+1)
	}
	var started, steps, visitors, length float64
	for i := int(from); i < len(c.seconds) && float64(i) < to; i++ {
		// The last second of the run is usually partial; weigh it by its real length.
		whole := math.Min(1, end-float64(i))
		overlap := math.Min(to, float64(i+1)) - math.Max(from, float64(i))
		if whole <= 0 || overlap <= 0 {
			continue
		}
		part := math.Min(1, overlap/whole)
		started += c.seconds[i].started * part
		steps += c.seconds[i].steps * part
		visitors += c.seconds[i].visitors * part
		length += whole * part
	}
	if length == 0 { // everything happened within an instant
		at := c.seconds[0]
		started, steps, visitors, length = at.started, at.steps, at.visitors, 1
	}
	// A hundred requests within a hundredth of a second are a hundred requests in that
	// second, not ten thousand.
	span := math.Max(1, length)
	l := Load{RPS: started / span, Visitors: visitors / length, Second: math.Max(0, sec), AtOnce: c.atOnce}
	// How many people that is goes by the steps they take. The busiest minute counts nothing
	// else, and whoever is sent on by a redirect is still the same person.
	if c.busiest > 0 {
		l.Multiple = steps / span / c.busiest
	}
	l.People = steps / span * c.perStep
	return l
}

// usual is the load while visitors kept coming.
func (c *loadCurve) usual() Load { return c.average(c.arrived/2, math.Max(c.arrived, loadWindow)) }

func (c *loadCurve) at(t time.Time) Load { return c.window(t.Sub(c.t0).Seconds()) }

// loadLevels is into how many levels the climb is cut: enough to see where it went
// wrong, few enough to be drawn next to every step.
const loadLevels = 10

// levels gives the load in the middle of each stretch of a climb of the given
// length in seconds.
func (c *loadCurve) levels(climb float64) []Load {
	if len(c.seconds) == 0 || climb <= 0 {
		return nil
	}
	sent := c.t1.Sub(c.t0).Seconds()
	out := make([]Load, loadLevels)
	for i := range out {
		if from := float64(i) * climb / loadLevels; from < sent {
			mid := min(from+climb/loadLevels/2, sent)
			out[i] = c.window(mid)
		}
	}
	return out
}

// levels tells how the step did in each stretch of the climb. Visits that were still
// going on when the climb was over count to its last stretch.
func (w *stepWork) levels(c *loadCurve, climb float64) []Level {
	if len(c.seconds) == 0 || climb <= 0 {
		return nil
	}
	out := make([]Level, loadLevels)
	ms := make([][]float64, loadLevels)
	for _, r := range w.crowd {
		i := min(int(r.start().Sub(c.t0).Seconds()/climb*loadLevels), loadLevels-1)
		out[i].Calls++
		if r.Failed {
			out[i].Failed++
		} else if w.slow(r) {
			out[i].Slow++
		}
		ms[i] = append(ms[i], r.LatencyMs)
	}
	for i := range out {
		out[i].P95 = quantile(ms[i], 0.95)
	}
	return out
}
