package panel

import (
	"context"
	"errors"
	"image"
	"image/color"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/wisborg/osmbase/perspective"
	osm "github.com/wisborg/osmbase/render"
	"github.com/wisborg/osmbase/slice"

	"github.com/wisborg/fitdash/internal/route"
	"github.com/wisborg/fitdash/internal/tilemap"
)

// flatFlyer is a basemap that can fly: a pyramid of tiles of one colour
// over level ground -- the real pictures and the real cameras, without a
// store.
type flatFlyer struct{ ground color.RGBA }

func (flatFlyer) Image(context.Context, tilemap.View) (image.Image, error) {
	return nil, errors.New("flatFlyer draws only in perspective")
}
func (flatFlyer) Attribution() string { return "© Test map" }
func (flatFlyer) Name() string        { return "flyer/test" }

func (f flatFlyer) Flight(context.Context, slice.Bounds, float64) (tilemap.FlightMap, error) {
	tiles, err := perspective.NewTiles(func(context.Context, uint8, uint32, uint32) (*perspective.Tile, error) {
		img := image.NewRGBA(image.Rect(0, 0, perspective.TileSize, perspective.TileSize))
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = f.ground.R, f.ground.G, f.ground.B, 0xff
		}
		return &perspective.Tile{Image: img}, nil
	}, 10, 16, 0)
	return &flatFlight{tiles: tiles}, err
}

type flatFlight struct{ tiles *perspective.Tiles }

func (*flatFlight) PlanNames(context.Context, []perspective.Camera, perspective.Options, int, func(int, int)) error {
	return nil
}

func (f *flatFlight) Picture(ctx context.Context, _ int, cam perspective.Camera, o perspective.Options) (*perspective.Picture, error) {
	v := cam.MapView(cam.MapBounds(float64(o.Width)/float64(o.Height)), o.Height, 512)
	return perspective.RenderContext(ctx, perspective.Scene{Tiles: f.tiles, View: v, Heights: perspective.Level}, cam, o)
}
func (*flatFlight) Ground(osm.Coord) (float64, bool)      { return 0, false }
func (*flatFlight) Leveled() bool                         { return true }
func (*flatFlight) Attribution() string                   { return "© Test map | Test elevation" }
func (*flatFlight) NameCountries([]osm.Coord) (int, bool) { return 0, false }

func flyoverContext(t *testing.T, base time.Time, basemap tilemap.Provider) *Context {
	t.Helper()
	ctx := route3DContext(t, base, basemap)
	ctx.Route3D.Flyover, ctx.Route3D.Distance = true, 300
	// The 400 s square in 20 s of video.
	tl, err := NewTimeline(base, 400*time.Second, 30, 20)
	if err != nil {
		t.Fatal(err)
	}
	ctx.Timeline = tl
	return ctx
}

// The flyover draws a picture each frame, the route fills in over it, and
// the camera follows the activity: mid-flight its position is near the
// middle of the box. A frame drawn twice is drawn the same; the credit is
// the flight's own, elevation and all.
func TestFlyover_FollowsTheActivityAndTheRouteFillsIn(t *testing.T) {
	base := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	ground := color.RGBA{R: 0x50, G: 0x80, B: 0x50, A: 0xff}
	ctx := flyoverContext(t, base, flatFlyer{ground: ground})
	box := Box{W: 600, H: 400}
	p := RoutePanel{}.Prepare(ctx, box)
	pf, ok := p.(*flyoverPainter)
	if !ok {
		t.Fatalf("Prepare returned a %T, not the flyover; note: %q", p, p.(BasemapReporter).BasemapNote())
	}
	if note := pf.BasemapNote(); !strings.Contains(note, "flown over in 3d") || !strings.Contains(note, "drawn level") {
		t.Errorf("note %q", note)
	}
	if pf.mapCredit != "© Test map | Test elevation" {
		t.Errorf("the credit is %q, want the flight's own", pf.mapCredit)
	}

	img := image.NewRGBA(image.Rect(0, 0, 600, 400))
	faces, _ := NewFaceCache()
	c, err := NewCanvas(img, 20, DefaultTheme(), faces)
	if err != nil {
		t.Fatal(err)
	}
	p.Static(c)
	frame := func(i int) *image.RGBA {
		c.Fill(c.Theme.Background)
		p.Dynamic(c, Frame{Index: i, At: ctx.Timeline.At(i)})
		return cloneRGBA(img)
	}
	n := ctx.Timeline.Frames()
	mid := frame(n / 2)
	if got := countNear(mid, ground, 40); got < 600*400/4 {
		t.Errorf("only %d pixels of the map's colour; the picture is not filling the box", got)
	}
	// The dot, near the middle: the camera looks at where the activity is.
	var sx, sy, k float64
	for y := 0; y < 400; y++ {
		for x := 0; x < 600; x++ {
			if countNearInBox(mid, Box{X: float64(x), Y: float64(y), W: 1, H: 1}, c.Theme.Accent, 12) == 1 {
				sx, sy, k = sx+float64(x), sy+float64(y), k+1
			}
		}
	}
	if k == 0 {
		t.Fatal("no position dot mid-flight")
	}
	if dx, dy := sx/k-300, sy/k-200; math.Hypot(dx, dy) > 60 {
		t.Errorf("mid-flight the dot is at (%.0f, %.0f), not near the middle (300, 200)", sx/k, sy/k)
	}
	if again := frame(n / 2); countDifferingPixels(mid, again) != 0 {
		t.Error("the same frame drawn twice came out different")
	}
	early, late := countNear(frame(n/4), c.Theme.Foreground, 12), countNear(frame(3*n/4), c.Theme.Foreground, 12)
	if early == 0 || late == 0 {
		t.Errorf("covered route pixels %d at a quarter, %d at three quarters; want some of each", early, late)
	}
}

// A basemap that cannot fly draws the flat route, and says why.
func TestFlyover_FallsBackToFlatSayingWhy(t *testing.T) {
	base := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	p := RoutePanel{}.Prepare(flyoverContext(t, base, &patternedBasemap{}), Box{W: 600, H: 400})
	flat, ok := p.(*routePainter)
	if !ok {
		t.Fatalf("Prepare returned a %T, not the flat painter", p)
	}
	if note := flat.BasemapNote(); !strings.HasPrefix(note, "drawn flat: a flyover needs") {
		t.Errorf("note %q", note)
	}
}

// Suppressed, the flyover draws nothing: its whole box is map, which the
// pause notice's placement does not count as content.
func TestFlyover_SuppressedDrawsNothing(t *testing.T) {
	base := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	ctx := flyoverContext(t, base, flatFlyer{ground: color.RGBA{R: 0x50, G: 0x80, B: 0x50, A: 0xff}})
	p := RoutePanel{}.Prepare(ctx, Box{W: 600, H: 400})
	s, ok := p.(BasemapSuppressor)
	if !ok {
		t.Fatalf("the flyover cannot be suppressed")
	}
	img := image.NewRGBA(image.Rect(0, 0, 600, 400))
	faces, _ := NewFaceCache()
	c, err := NewCanvas(img, 20, DefaultTheme(), faces)
	if err != nil {
		t.Fatal(err)
	}
	c.Fill(c.Theme.Background)
	blank := cloneRGBA(img)
	s.SuppressBasemap(true)
	p.Dynamic(c, Frame{Index: ctx.Timeline.Frames() / 2, At: ctx.Timeline.At(ctx.Timeline.Frames() / 2)})
	if d := countDifferingPixels(blank, img); d != 0 {
		t.Errorf("suppressed, the flyover drew %d pixels", d)
	}
}

// aloftContext is the flyover of the square track flown at alt metres, an
// activity in the air.
func aloftContext(t *testing.T, base time.Time, alt float64) *Context {
	t.Helper()
	ctx := flyoverContext(t, base, flatFlyer{ground: color.RGBA{R: 0x50, G: 0x80, B: 0x50, A: 0xff}})
	for i := range ctx.Track.Samples {
		ctx.Track.Samples[i].Elevation, ctx.Track.Samples[i].HasElevation = alt, true
	}
	ctx.Route3D.Aloft = true
	return ctx
}

// dotCentre is the middle of the frame's position dot, false when there is
// none.
func dotCentre(img *image.RGBA, accent color.Color) (x, y float64, ok bool) {
	b := img.Bounds()
	var sx, sy, k float64
	for py := b.Min.Y; py < b.Max.Y; py++ {
		for px := b.Min.X; px < b.Max.X; px++ {
			if countNearInBox(img, Box{X: float64(px), Y: float64(py), W: 1, H: 1}, accent, 12) == 1 {
				sx, sy, k = sx+float64(px), sy+float64(py), k+1
			}
		}
	}
	if k == 0 {
		return 0, 0, false
	}
	return sx / k, sy / k, true
}

// An activity in the air is drawn at its altitude: the camera looks at the
// ground under it, and 50 m up from 300 m away at 35° down it stands about
// two-fifths of the way from the middle of the picture to the top above
// where it stood on the ground. The note says so.
func TestFlyover_DrawsAnAircraftAtItsAltitude(t *testing.T) {
	base := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	box := Box{W: 600, H: 400}
	mid := func(ctx *Context) (x, y float64, note string) {
		t.Helper()
		p := RoutePanel{}.Prepare(ctx, box)
		pf, ok := p.(*flyoverPainter)
		if !ok {
			t.Fatalf("Prepare returned a %T, not the flyover", p)
		}
		img := image.NewRGBA(image.Rect(0, 0, 600, 400))
		faces, _ := NewFaceCache()
		c, err := NewCanvas(img, 20, DefaultTheme(), faces)
		if err != nil {
			t.Fatal(err)
		}
		c.Fill(c.Theme.Background)
		n := ctx.Timeline.Frames()
		p.Dynamic(c, Frame{Index: n / 2, At: ctx.Timeline.At(n / 2)})
		x, y, ok = dotCentre(img, c.Theme.Accent)
		if !ok {
			t.Fatal("no position dot mid-flight")
		}
		return x, y, pf.BasemapNote()
	}

	groundX, groundY, groundNote := mid(aloftContext(t, base, 0))
	if math.Abs(groundY-200) > 20 {
		t.Fatalf("at the ground's height the dot is at y %.0f, not near the middle", groundY)
	}
	x, y, note := mid(aloftContext(t, base, 50))
	// 50 m up is 41 m above the line of sight and 29 m nearer along it:
	// 41/((300-29)·tan 20°) of the 200 pixels to the top, 83 of them. The
	// camera, steadied, is not quite on the dot, so the lift is measured
	// from where the dot is on the ground, and roughly.
	p := 35 * math.Pi / 180
	want := 200 * 50 * math.Cos(p) / ((300 - 50*math.Sin(p)) * math.Tan(20*math.Pi/180))
	if lift := groundY - y; math.Abs(lift-want) > want/5 || math.Abs(x-groundX) > 15 {
		t.Errorf("50 m up the dot is at (%.0f, %.0f), on the ground at (%.0f, %.0f): lifted %.0f pixels, want about %.0f straight up", x, y, groundX, groundY, lift, want)
	}
	if !strings.Contains(note, "the aircraft at the altitude it reported") || strings.Contains(note, "above the picture") {
		t.Errorf("note %q", note)
	}
	if !strings.Contains(groundNote, "the aircraft at the altitude it reported") {
		t.Errorf("note %q", groundNote)
	}

	// Not in the air, the same altitudes are the ground's: on it, as ever.
	ctx := aloftContext(t, base, 50)
	ctx.Route3D.Aloft = false
	if _, y, note := mid(ctx); math.Abs(y-200) > 20 || strings.Contains(note, "aircraft") {
		t.Errorf("not in the air the dot is at y %.0f, note %q", y, note)
	}
}

// Followed from a distance given, an aircraft too high for it is above the
// picture, and the note says in how much of the flight.
func TestFlyover_SaysWhenTheDistanceGivenLosesTheAircraft(t *testing.T) {
	base := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	p := RoutePanel{}.Prepare(aloftContext(t, base, 2000), Box{W: 600, H: 400})
	if note := p.(BasemapReporter).BasemapNote(); !strings.Contains(note, "above the picture in 100% of the frames, followed from 300 m") {
		t.Errorf("note %q", note)
	}
}

// A route whose fixes are far apart runs on out of the bottom of the
// picture, behind the camera following it, rather than stopping at the
// last fix still in the picture: one segment near the camera spans much of
// the picture, and drawn only between points in it the line stopped short.
func TestFlyover_TheRouteRunsToTheEdgeOfThePicture(t *testing.T) {
	base := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, aloft := range []bool{false, true} {
		ctx := aloftContext(t, base, 50)
		ctx.Route3D.Aloft = aloft
		for i := range ctx.Track.Samples {
			if i%25 != 0 && i != len(ctx.Track.Samples)-1 {
				ctx.Track.Samples[i].HasGPS = false // a fix every 25 s, up to 280 m apart
			}
		}
		p := RoutePanel{}.Prepare(ctx, Box{W: 600, H: 400})
		img := image.NewRGBA(image.Rect(0, 0, 600, 400))
		faces, _ := NewFaceCache()
		c, err := NewCanvas(img, 20, DefaultTheme(), faces)
		if err != nil {
			t.Fatal(err)
		}
		c.Fill(c.Theme.Background)
		// Halfway up the east side, going north: the route covered runs
		// back south, toward the camera and out of the bottom.
		i := 3 * ctx.Timeline.Frames() / 8
		p.Dynamic(c, Frame{Index: i, At: ctx.Timeline.At(i)})
		ink := routeInks(ctx.RouteInks, true, c.Theme).Foreground
		if n := countNearInBox(img, Box{Y: 396, W: 600, H: 4}, ink, 12); n == 0 {
			t.Errorf("in the air %v: the route covered does not reach the bottom of the picture", aloft)
		}
	}
}

// Over the ground, a line runs from an aircraft straight down to the
// ground under it; one on the ground has none.
func TestFlyover_APlumbLineUnderAnAircraft(t *testing.T) {
	base := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, alt := range []float64{0, 50} {
		ctx := aloftContext(t, base, alt)
		p := RoutePanel{}.Prepare(ctx, Box{W: 600, H: 400}).(*flyoverPainter)
		i := ctx.Timeline.Frames() / 2
		pic, err := p.flight.Picture(context.Background(), i, p.cams[i], p.air)
		if err != nil {
			t.Fatal(err)
		}
		pos, ok := route.PositionAt(p.all, ctx.Timeline.At(i), p.maxGap)
		if !ok {
			t.Fatal("no position mid-flight")
		}
		x, y, in, _ := p.place(pic, pos)
		gx, gy, gin := pic.Project(osm.Coord{Lat: pos.Lat, Lon: pos.Lon})
		if !in || !gin {
			t.Fatal("the aircraft, or the ground under it, is not in the picture")
		}
		img := image.NewRGBA(image.Rect(0, 0, 600, 400))
		faces, _ := NewFaceCache()
		c, err := NewCanvas(img, 20, DefaultTheme(), faces)
		if err != nil {
			t.Fatal(err)
		}
		c.Fill(c.Theme.Background)
		blank := cloneRGBA(img)
		p.plumb(c, pic, pos, x, y)
		drawn := countDifferingPixels(img, blank)
		midway := 0
		for py := int((y+gy)/2) - 3; py <= int((y+gy)/2)+3; py++ {
			for px := int((x+gx)/2) - 3; px <= int((x+gx)/2)+3; px++ {
				if img.RGBAAt(px, py) != blank.RGBAAt(px, py) {
					midway++
				}
			}
		}
		switch {
		case alt == 0 && drawn != 0:
			t.Errorf("on the ground: a plumb line of %d pixels", drawn)
		case alt > 0 && (drawn == 0 || midway == 0):
			t.Errorf("%g m up: %d pixels drawn, none midway between the aircraft at (%.0f, %.0f) and the ground at (%.0f, %.0f)", alt, drawn, x, y, gx, gy)
		}
	}
}
