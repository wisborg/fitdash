package route

import (
	"math"
	"testing"
	"time"

	"github.com/wisborg/osmbase/perspective"
	osm "github.com/wisborg/osmbase/render"
)

// at is a fix at t seconds with the given altitude, or none.
func at(t int, alt float64, has bool) Point {
	p := fixAt(0, 0, t)
	p.Elevation, p.HasElevation = alt, has
	return p
}

// The altitude between fixes is on the line between them; a fix without
// one is passed over, not read as sea level; before the first and after
// the last it holds.
func TestAltitudesReadBetweenTheFixesThatHaveOne(t *testing.T) {
	a, ok := NewAltitudes([]Point{at(0, 1000, true), at(10, 0, false), at(20, 3000, true)}, 0)
	if !ok {
		t.Fatal("no altitudes from fixes that have them")
	}
	for _, c := range []struct {
		t    int
		want float64
	}{{-5, 1000}, {0, 1000}, {10, 2000}, {15, 2500}, {20, 3000}, {30, 3000}} {
		if got := a.At(flightStart.Add(time.Duration(c.t) * time.Second)); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("at %d s: %g, want %g", c.t, got, c.want)
		}
	}
	if _, ok := NewAltitudes([]Point{at(0, 0, false), at(10, 0, false)}, 0); ok {
		t.Error("altitudes from fixes that have none")
	}
}

// From AloftDistance, something that high above the point looked at is
// aloftRoom of the way from the middle of the picture to the top, as the
// lens puts it; from any nearer it is further up, and from a third as far
// it is past the top. Straight down the camera is kept above it.
func TestAloftDistanceKeepsItInThePicture(t *testing.T) {
	const h, pitch = 10_000.0, 35.0
	d := AloftDistance(h, pitch, 0)
	p, tv := pitch*math.Pi/180, math.Tan(perspective.DefaultFOV*math.Pi/360)
	lift := h * math.Cos(p) / ((d - h*math.Sin(p)) * tv)
	if math.Abs(lift-aloftRoom) > 1e-9 {
		t.Errorf("from %.0f m, %g m up is %.3f of the way to the top, want %g", d, h, lift, aloftRoom)
	}
	cam := perspective.Camera{Distance: d, Pitch: pitch}
	if AboveThePicture(h, cam) {
		t.Error("kept in the picture, yet above it")
	}
	cam.Distance = d / 3
	if !AboveThePicture(h, cam) {
		t.Errorf("from %.0f m, %g m up is %.2f of the way to the top, and not above the picture", cam.Distance, h, h*math.Cos(p)/((cam.Distance-h*math.Sin(p))*tv))
	}
	if d := AloftDistance(h, 90, 0); d < 2*h {
		t.Errorf("straight down, following from %.0f m: not above %g m", d, h)
	}
	if d := AloftDistance(-5, pitch, 0); d != 0 {
		t.Errorf("below the point looked at needs a distance of %g", d)
	}
}

// aloftRoute is lRoute flown at alt metres over the flat ground's 50.
func aloftRoute(alt float64) ([]Point, *Altitudes) {
	pts := lRoute()
	for i := range pts {
		pts[i].Elevation, pts[i].HasElevation = alt, true
	}
	a, _ := NewAltitudes(pts, 0)
	return pts, &a
}

// A distance chosen for the ground's speed alone follows so close that an
// aircraft high above the ground is out of the picture; in the air it
// follows from far enough back to keep it in -- each frame or, steady, the
// whole flight -- and a distance given is kept.
func TestFlightFollowsAnAircraftFromFarEnoughBack(t *testing.T) {
	pts, alts := aloftRoute(2050) // 2 km over the ground
	want := AloftDistance(2000, 35, 0)
	o := flightOpts()
	o.Distance = 0
	ground := Flight(pts, flightFrames, atFrame, overviewCam, flatGround, o)
	if d := ground[600].Distance; d >= want {
		t.Fatalf("on the ground the camera follows from %.0f m, already far enough back for %.0f; the test shows nothing", d, want)
	}
	o.Altitudes = alts
	if d := Flight(pts, flightFrames, atFrame, overviewCam, flatGround, o)[600].Distance; math.Abs(d-want) > 1 {
		t.Errorf("in the air the camera follows from %.0f m, want %.0f", d, want)
	}
	o.Exaggeration = 2
	if d := Flight(pts, flightFrames, atFrame, overviewCam, flatGround, o)[600].Distance; math.Abs(d-2*want) > 1 {
		t.Errorf("heights doubled, the camera follows from %.0f m, want %.0f", d, 2*want)
	}
	o.Exaggeration, o.SteadyDistance = 0, true
	if d := Flight(pts, flightFrames, atFrame, overviewCam, flatGround, o)[600].Distance; math.Abs(d-want) > 1 {
		t.Errorf("steady, the camera follows from %.0f m, want %.0f", d, want)
	}
	o.SteadyDistance, o.Distance = false, 800
	if d := Flight(pts, flightFrames, atFrame, overviewCam, flatGround, o)[600].Distance; d != 800 {
		t.Errorf("given 800 m, the camera follows from %.0f m", d)
	}
}

// Without the ground's heights the camera's distance is worked out from the
// altitude over sea level: further back than with them, never nearer, so
// the map laid out from it covers what the flight then sees.
func TestFlightWithoutTheGroundFollowsFromNoNearer(t *testing.T) {
	pts, alts := aloftRoute(2050)
	o := flightOpts()
	o.Distance, o.Altitudes = 0, alts
	none := func(osm.Coord) (float64, bool) { return 0, false }
	without := Flight(pts, flightFrames, atFrame, overviewCam, none, o)
	with := Flight(pts, flightFrames, atFrame, overviewCam, flatGround, o)
	for i := range with {
		if without[i].Distance < with[i].Distance-1e-6 {
			t.Fatalf("frame %d: %.0f m without the ground, nearer than %.0f with it", i, without[i].Distance, with[i].Distance)
		}
	}
}
