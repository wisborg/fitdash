package route

import (
	"math"
	"testing"
	"time"
)

// stamped is an aircraft going east at 100 m/s, reporting every 2.3 s with
// each report stamped to the second, as a flight tracker's are -- gaps of
// two and three seconds in turn -- climbing 10 m/s by the same reports.
func stamped(n int) []Point {
	var pts []Point
	for k := range n {
		t := 2.3 * float64(k)
		p := fixAt(100*t, 0, int(math.Floor(t)))
		p.Elevation, p.HasElevation = 10*t, true
		pts = append(pts, p)
	}
	return pts
}

// stepSpread is the largest and smallest of how far f moves the position
// in each step of 0.25 s from 20 s to 60 s, in metres.
func stepSpread(f func(at time.Time) (Point, bool)) (lo, hi float64) {
	lo = math.Inf(1)
	var prev Point
	for k := 0; k <= 160; k++ {
		p, ok := f(flightStart.Add(20*time.Second + time.Duration(k)*250*time.Millisecond))
		if !ok {
			panic("no position")
		}
		if k > 0 {
			d := MetresBetween(prev.Lat, prev.Lon, p.Lat, p.Lon)
			lo, hi = math.Min(lo, d), math.Max(hi, d)
		}
		prev = p
	}
	return lo, hi
}

// Between reports stamped to the second the aircraft surges: two-thirds of
// its speed over one gap, its full speed over the next. Averaged over
// TrackerSteady either side it goes at its steady 25 m a quarter second,
// give or take a tenth: a window's edge still passes a report now and then,
// but not the third of its speed it was surging by.
func TestSteadyPositionEvensOutReportsStampedToTheSecond(t *testing.T) {
	pts := stamped(40)
	lo, hi := stepSpread(func(at time.Time) (Point, bool) { return PositionAt(pts, at, time.Minute) })
	if hi/lo < 1.3 {
		t.Fatalf("between the reports the steps run from %.1f to %.1f m; the test's reports do not surge", lo, hi)
	}
	lo, hi = stepSpread(func(at time.Time) (Point, bool) { return SteadyPositionAt(pts, at, time.Minute, TrackerSteady) })
	if lo < 22.5 || hi > 27.5 {
		t.Errorf("averaged, the steps run from %.1f to %.1f m, want 25 give or take a tenth", lo, hi)
	}
	a, _ := NewAltitudes(pts, TrackerSteady)
	exact, _ := NewAltitudes(pts, 0)
	var spread, exactSpread [2]float64
	spread[0], exactSpread[0] = math.Inf(1), math.Inf(1)
	for k := 1; k <= 160; k++ {
		at := flightStart.Add(20*time.Second + time.Duration(k)*250*time.Millisecond)
		before := at.Add(-250 * time.Millisecond)
		d, e := a.At(at)-a.At(before), exact.At(at)-exact.At(before)
		spread = [2]float64{math.Min(spread[0], d), math.Max(spread[1], d)}
		exactSpread = [2]float64{math.Min(exactSpread[0], e), math.Max(exactSpread[1], e)}
	}
	if exactSpread[1]/exactSpread[0] < 1.3 || spread[0] < 2.25 || spread[1] > 2.75 {
		t.Errorf("climbing 2.5 m a quarter second: averaged %.2f to %.2f, between the reports %.2f to %.2f", spread[0], spread[1], exactSpread[0], exactSpread[1])
	}
}

// On a steady line the average is the line: the position at the moment,
// whatever the window. Before the first fix there is none; past the last
// it holds there; across a gap longer than maxGap it holds at the fix
// before, as PositionAt does; a window of 0 is PositionAt.
func TestSteadyPositionKeepsPositionAtsRules(t *testing.T) {
	pts := []Point{fixAt(0, 0, 0), fixAt(100, 0, 10), fixAt(200, 0, 20), fixAt(200, 0, 100), fixAt(300, 0, 110)}
	near := func(p, q Point) float64 { return MetresBetween(p.Lat, p.Lon, q.Lat, q.Lon) }
	at := func(s float64) time.Time { return flightStart.Add(time.Duration(s * float64(time.Second))) }
	if p, _ := SteadyPositionAt(pts, at(10), time.Minute, 4*time.Second); near(p, fixAt(100, 0, 10)) > 0.01 {
		t.Errorf("on a steady line, %.2f m from the line", near(p, fixAt(100, 0, 10)))
	}
	if _, ok := SteadyPositionAt(pts, at(-1), time.Minute, 4*time.Second); ok {
		t.Error("a position before the first fix")
	}
	if p, _ := SteadyPositionAt(pts, at(200), time.Minute, 4*time.Second); near(p, fixAt(300, 0, 110)) > 0.01 {
		t.Errorf("past the last fix, %.2f m from it", near(p, fixAt(300, 0, 110)))
	}
	// 20 s to 100 s is a gap over a minute: held at 200 m east, not drawn
	// across toward 300.
	if p, _ := SteadyPositionAt(pts, at(60), time.Minute, 4*time.Second); near(p, fixAt(200, 0, 20)) > 0.01 {
		t.Errorf("across a gap, %.2f m from the fix before it", near(p, fixAt(200, 0, 20)))
	}
	for _, s := range []float64{3, 12.5, 60, 105} {
		p, _ := SteadyPositionAt(pts, at(s), time.Minute, 0)
		q, _ := PositionAt(pts, at(s), time.Minute)
		if near(p, q) > 1e-9 {
			t.Errorf("at %g s with no window, %.3f m from PositionAt", s, near(p, q))
		}
	}
}
