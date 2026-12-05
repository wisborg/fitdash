package route

import (
	"sort"
	"time"
)

// TrackerSteady is how much of an activity either side of a moment an
// aircraft's position and altitude are averaged over when it is drawn: a
// few of a flight tracker's reports. Flightradar24 stamps each report to
// the second, and reports a couple of seconds apart arrive two and three
// seconds apart in turn; drawn on the straight line between them, the
// aircraft went at two-thirds of its speed over one gap and its full
// speed over the next, and a video slow enough to show each gap -- the
// climb away and the descent in, eased to the airports' pace -- showed it
// surging along its track against a camera that does not. Averaged over
// the reports either side, the surges cancel; at a few hundred kilometres
// an hour, the corner a turn is cut by is a few metres.
const TrackerSteady = 5 * time.Second

// SteadyPositionAt is PositionAt averaged over w either side of at: the
// mean of the route's position across the window, as PositionAt has it --
// on the line between fixes no more than maxGap apart, held at the one
// before across a longer gap, at the first and the last beyond them. ok is
// false before the first fix, as PositionAt's; w of 0 is PositionAt.
func SteadyPositionAt(fixes []Point, at time.Time, maxGap, w time.Duration) (Point, bool) {
	if w <= 0 {
		return PositionAt(fixes, at, maxGap)
	}
	if IndexAt(fixes, at) < 0 {
		return Point{}, false
	}
	ts := make([]time.Time, len(fixes))
	for i, f := range fixes {
		ts[i] = f.Time
	}
	lat, lon := windowMean(ts, func(i int) (float64, float64) { return fixes[i].Lat, fixes[i].Lon }, at.Add(-w), at.Add(w), maxGap)
	return Point{Lat: lat, Lon: lon, Time: at}, true
}

// windowMean is the mean over [t0, t1] of the two values at times ts: on
// the straight line between those either side, held at the one before
// across a span longer than maxGap (0 for no limit), and at the first or
// the last beyond them all. Worked out exactly, a stretch between two
// times at a time, so that it moves smoothly as the window does.
func windowMean(ts []time.Time, v func(i int) (float64, float64), t0, t1 time.Time, maxGap time.Duration) (a, b float64) {
	n := len(ts)
	span := t1.Sub(t0).Seconds()
	if n == 0 || !(span > 0) {
		return 0, 0
	}
	var sa, sb float64
	// add is the stretch from s to e of the line from (x0, y0) at u0 to
	// (x1, y1) at u1, or of a value held when u0 == u1.
	add := func(s, e, u0, u1 time.Time, x0, y0, x1, y1 float64) {
		if !s.Before(e) {
			return
		}
		at := func(t time.Time) (float64, float64) {
			d := u1.Sub(u0).Seconds()
			if !(d > 0) {
				return x0, y0
			}
			f := t.Sub(u0).Seconds() / d
			return x0 + (x1-x0)*f, y0 + (y1-y0)*f
		}
		xs, ys := at(s)
		xe, ye := at(e)
		d := e.Sub(s).Seconds()
		sa += (xs + xe) / 2 * d
		sb += (ys + ye) / 2 * d
	}
	clamp := func(t time.Time) time.Time {
		if t.Before(t0) {
			return t0
		}
		if t.After(t1) {
			return t1
		}
		return t
	}
	x, y := v(0)
	add(t0, clamp(ts[0]), ts[0], ts[0], x, y, x, y)
	i := max(0, sort.Search(n, func(i int) bool { return ts[i].After(t0) })-1)
	for ; i+1 < n && ts[i].Before(t1); i++ {
		x0, y0 := v(i)
		x1, y1 := v(i + 1)
		if d := ts[i+1].Sub(ts[i]); maxGap > 0 && d > maxGap {
			x1, y1 = x0, y0
		}
		add(clamp(ts[i]), clamp(ts[i+1]), ts[i], ts[i+1], x0, y0, x1, y1)
	}
	x, y = v(n - 1)
	add(clamp(ts[n-1]), t1, ts[n-1], ts[n-1], x, y, x, y)
	return sa / span, sb / span
}
