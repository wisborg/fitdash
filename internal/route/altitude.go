package route

import (
	"math"
	"sort"
	"time"

	"github.com/wisborg/osmbase/perspective"
)

// Altitudes are the heights an activity in the air was recorded at, read
// by time: an aircraft's, between its fixes. A fix without one is passed
// over rather than read as sea level -- an aircraft dropping to the ground
// and back for one report is a hole in the data, not a landing -- so the
// altitude across it is on the line between the fixes either side that
// have one.
type Altitudes struct {
	t []time.Time
	h []float64
	w time.Duration
}

// NewAltitudes reads the altitudes of fixes, in time order, to be averaged
// over w either side of the moment read (0 for none; see TrackerSteady);
// false when none of them has one.
func NewAltitudes(fixes []Point, w time.Duration) (Altitudes, bool) {
	a := Altitudes{w: w}
	for _, f := range fixes {
		if f.HasElevation {
			a.t, a.h = append(a.t, f.Time), append(a.h, f.Elevation)
		}
	}
	return a, len(a.h) > 0
}

// At is the altitude at t: on the straight line between the fixes with
// one either side of it, the first's before them all and the last's after,
// averaged over the window either side.
func (a Altitudes) At(t time.Time) float64 {
	if a.w > 0 {
		h, _ := windowMean(a.t, func(i int) (float64, float64) { return a.h[i], 0 }, t.Add(-a.w), t.Add(a.w), 0)
		return h
	}
	i := sort.Search(len(a.t), func(i int) bool { return a.t[i].After(t) })
	switch {
	case i == 0:
		return a.h[0]
	case i == len(a.t):
		return a.h[len(a.h)-1]
	}
	t0, t1 := a.t[i-1], a.t[i]
	span := t1.Sub(t0)
	if span <= 0 {
		return a.h[i-1]
	}
	f := float64(t.Sub(t0)) / float64(span)
	return a.h[i-1] + (a.h[i]-a.h[i-1])*f
}

// aloftRoom is how far above the middle of the picture an activity in the
// air may be drawn, as a fraction of the way to its top edge: far enough
// that its height shows, with room above it for the icon.
const aloftRoom = 0.7

// AloftDistance is the least distance a camera can follow from, in metres,
// and keep in the picture something h metres above the point it looks at,
// at pitch degrees below the horizontal through a lens of fov degrees
// (0 for perspective.DefaultFOV): no higher than aloftRoom of the way from
// the middle to the top. Looking straight down it is always in the middle,
// and the camera is kept at least twice as high. Nothing above the point,
// or below it, needs no distance: 0.
func AloftDistance(h, pitch, fov float64) float64 {
	return math.Max(distanceFor(h, pitch, fov, aloftRoom), 2*h)
}

// AboveThePicture is whether something h metres above the point c looks at
// is past the top of its picture, or behind the camera.
func AboveThePicture(h float64, c perspective.Camera) bool {
	return h > 0 && c.Distance < math.Max(distanceFor(h, c.Pitch, c.FOV, 1), h)
}

// distanceFor is the distance at which something h metres above the point
// looked at is room of the way from the middle of the picture to its top:
// it is h·cos(pitch) above the line of sight and h·sin(pitch) nearer along
// it, and the top of the picture is tan(fov/2) of the way along.
func distanceFor(h, pitch, fov, room float64) float64 {
	if !(h > 0) {
		return 0
	}
	if fov == 0 {
		fov = perspective.DefaultFOV
	}
	p := pitch * math.Pi / 180
	k := room * math.Tan(fov*math.Pi/360)
	return h * (math.Cos(p) + k*math.Sin(p)) / k
}
