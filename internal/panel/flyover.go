package panel

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/wisborg/osmbase/perspective"
	osm "github.com/wisborg/osmbase/render"
	"github.com/wisborg/osmbase/slice"

	"github.com/wisborg/fitdash/internal/route"
	"github.com/wisborg/fitdash/internal/tilemap"
)

// The flyover's camera, past what Route3D says: how much video it takes to
// follow the activity's position and its turns, and to come down from the
// overview at the start and go back up at the end. See route.FlightOptions.
const (
	flyoverSteady = time.Second
	flyoverTurn   = 3 * time.Second
	flyoverSwoop  = 3 * time.Second
	// flyoverNamesSmooth is how much video either side each name's
	// strength is averaged over: long enough that no name changes faster
	// than the eye follows, short enough that one still arrives with its
	// place. See perspective.NamePlan.
	flyoverNamesSmooth = 300 * time.Millisecond
)

// Flyer is a basemap that can lay itself out for a camera flying over it;
// tilemap.Local is one.
type Flyer interface {
	Flight(ctx context.Context, region slice.Bounds, exaggeration float64) (tilemap.FlightMap, error)
}

// Flight is the camera for every frame of a flyover of the route whose GPS
// fixes are fixes, framed for a picture of the given aspect, with the
// ground's heights from ground (nil for none). The one place the flight is
// worked out, for the panel and for the command's offer of the map the
// flight will see: the two have to agree.
func (r Route3D) Flight(fixes, drawn []route.Point, tl Timeline, aspect float64, ground route.Ground) ([]perspective.Camera, error) {
	overview, err := r.Camera(drawn, aspect)
	if err != nil {
		return nil, err
	}
	lead, tail := tl.Holds()
	if ground == nil {
		ground = func(osm.Coord) (float64, bool) { return 0, false }
	}
	o := route.FlightOptions{
		Distance: r.Distance, SteadyDistance: r.SteadyDistance, Pitch: r.Pitch, FOV: r.FOV, FPS: tl.FPS(),
		Steady: flyoverSteady, Turn: flyoverTurn, Rise: r.Rise, Swoop: flyoverSwoop,
		Exaggeration: r.Exaggeration, Lead: lead, Tail: tail,
	}
	if alts, ok := r.altitudes(fixes); ok {
		o.Altitudes = &alts
	}
	cams := route.Flight(fixes, tl.Frames(), tl.At, overview, ground, o)
	if cams == nil {
		return nil, fmt.Errorf("the route has too few positions to fly over")
	}
	return cams, nil
}

// altitudes are the heights an activity in the air is drawn at, read from
// its fixes; false when it is not in the air (Aloft) or no fix has one,
// and it is drawn on the ground.
func (r Route3D) altitudes(fixes []route.Point) (route.Altitudes, bool) {
	if !r.Aloft {
		return route.Altitudes{}, false
	}
	return route.NewAltitudes(fixes, route.TrackerSteady)
}

// FlightGround is the ground every camera of a flight sees in a picture of
// the given aspect: what the map and elevation have to cover.
func FlightGround(cams []perspective.Camera, aspect float64) slice.Bounds {
	var b slice.Bounds
	for i, c := range cams {
		a := tilemap.DrapeArea(c, aspect)
		if i == 0 {
			b = a
			continue
		}
		b.West, b.South = math.Min(b.West, a.West), math.Min(b.South, a.South)
		b.East, b.North = math.Max(b.East, a.East), math.Max(b.North, a.North)
	}
	return b
}

// flyoverPainter is the route panel as a flyover: a camera following the
// activity over the map draped on the ground, a picture a frame.
//
// It is the one painter whose picture is drawn per frame, because its
// camera moves every frame. What can be worked out once is, in Prepare: the
// camera of every frame, and the map laid out as a pyramid of tiles over the
// ground the whole flight sees, each drawn once when first seen. Dynamic
// draws the frame's picture from them and places the route through its
// camera. The pyramid keeps the tiles it has drawn, which is the one thing
// that changes in it across frames: a cache, which changes no picture -- a
// tile is drawn the same whenever it is first wanted.
type flyoverPainter struct {
	box    Box
	inks   *RouteInks // ctx.RouteInks
	cams   []perspective.Camera
	flight tilemap.FlightMap
	air    perspective.Options
	pts    []route.Point // drawn
	// alts, for an activity in the air (Route3D.Aloft), are the altitudes
	// it is drawn at, and ptsH the height of each drawn point; nil for one
	// drawn on the ground.
	alts   *route.Altitudes
	ptsH   []float64
	all    []route.Point // every fix, for the position
	maxGap time.Duration // the track's gap tolerance, for the position
	marks  []routeMark

	outlineW, coveredW, dotR float64
	ends                     RouteEnds // see Context.RouteEnds
	tl                       Timeline  // the render's, for the direction an icon points; see travelHeading

	// card is the summary shown over the overview the timeline's holds
	// keep at either end; frames, lead, tail and fps place it. See
	// FlyoverLayout.
	card               SummaryCard
	frames, lead, tail int
	fps                float64

	icon                   RouteIcon // see Context.RouteIcon
	mapCredit              string
	creditPx, creditFitted float64
	mapNote                string
	suppressMap            bool
}

// prepareFlyover plans the flight and lays out the map for it; ok is false,
// with why, when it cannot, and the caller draws the 3d still or the flat
// route instead, saying so.
func prepareFlyover(ctx *Context, box Box) (_ *flyoverPainter, why string, ok bool) {
	f, ok := ctx.Basemap.(Flyer)
	if !ok {
		return nil, "a flyover needs a map drawn here, --basemap local", false
	}
	p := &flyoverPainter{box: box, inks: ctx.RouteInks, maxGap: ctx.Track.GapTolerance()}
	p.all = route.FromTrack(ctx.Track, len(ctx.Track.Samples)+1)
	p.pts = route.FromTrack(ctx.Track, route3DMaxPoints)
	if len(p.pts) < 2 {
		return nil, "the route has too few positions to fly over", false
	}
	aspect := box.W / box.H
	// The cameras without the ground's heights first: where they look does
	// not depend on them, and that is the ground to lay the map out over.
	cams, err := ctx.Route3D.Flight(p.all, p.pts, ctx.Timeline, aspect, nil)
	if err != nil {
		return nil, err.Error(), false
	}
	c, cancel := context.WithTimeout(context.Background(), basemapTimeout)
	defer cancel()
	p.flight, err = f.Flight(c, FlightGround(cams, aspect), ctx.Route3D.Exaggeration)
	if err != nil {
		return nil, "the map could not be laid out for a flyover: " + err.Error(), false
	}
	if p.cams, err = ctx.Route3D.Flight(p.all, p.pts, ctx.Timeline, aspect, p.flight.Ground); err != nil {
		return nil, err.Error(), false
	}
	if alts, ok := ctx.Route3D.altitudes(p.all); ok {
		p.alts = &alts
		p.ptsH = make([]float64, len(p.pts))
		for i, pt := range p.pts {
			p.ptsH[i] = p.height(pt)
		}
	}
	air := ctx.Route3D.Air
	p.air = perspective.Options{Width: int(math.Ceil(box.W)), Height: int(math.Ceil(box.H)), Sky: air, Horizon: air, Haze: air}

	// The countries, named where the route crosses into and out of each,
	// before any tile is drawn; see tilemap.FlightMap.NameCountries.
	along := make([]osm.Coord, len(p.pts))
	for i, pt := range p.pts {
		along[i] = osm.Coord{Lat: pt.Lat, Lon: pt.Lon}
	}
	countriesNamed, outlines := p.flight.NameCountries(along)

	// The names, planned over the whole flight before any frame is drawn,
	// so none flickers. Without a plan each picture works out its own, as
	// it can, and the note says so.
	smooth := int(math.Round(flyoverNamesSmooth.Seconds() * ctx.Timeline.FPS()))
	var progress func(done, total int)
	if ctx.PrepareProgress != nil {
		progress = func(done, total int) { ctx.PrepareProgress("planning names", done, total) }
	}
	namesErr := p.flight.PlanNames(context.Background(), p.cams, p.air, smooth, progress)

	unit := math.Min(box.W, box.H)
	p.outlineW = maxf(1.5, unit*0.008)
	p.coveredW = maxf(2.5, unit*0.014)
	p.dotR = maxf(3, unit*routeDotFraction)
	p.ends, p.icon, p.tl = ctx.RouteEnds, ctx.RouteIcon, ctx.Timeline
	p.card, p.frames, p.fps = ctx.Summary, ctx.Timeline.Frames(), ctx.Timeline.FPS()
	p.lead, p.tail = ctx.Timeline.Holds()
	// Sized to the panel, but no larger than a dashboard's would be: the
	// full-frame flyover's panel is the whole frame, and a twentieth of it
	// put a credit 54 pixels tall across the bottom of a 1080p picture.
	p.creditPx = maxf(9, min(unit*0.05, 0.022*min(float64(ctx.Width), float64(ctx.Height))))
	p.mapCredit = p.flight.Attribution()

	// The distance followed from past the swoops: one, or the range of
	// them when each frame chose its own.
	swoop := min(int(math.Round(flyoverSwoop.Seconds()*ctx.Timeline.FPS())), len(p.cams)/3)
	near, far := math.Inf(1), 0.0
	for _, c := range p.cams[swoop : len(p.cams)-swoop] {
		near, far = math.Min(near, c.Distance), math.Max(far, c.Distance)
	}
	follow := "from " + formatFollow(near)
	if far > near*1.05 {
		follow = "from " + formatFollow(near) + " to " + formatFollow(far)
	}
	p.mapNote = fmt.Sprintf("flown over in 3d, following %s, %g° down", follow, ctx.Route3D.Pitch)
	high := ""
	if p.alts != nil {
		high = ", and far enough back to keep the aircraft in the picture"
	}
	switch {
	case ctx.Route3D.Distance > 0:
	case ctx.Route3D.SteadyDistance:
		p.mapNote += " (one distance, chosen for how fast the ground moves" + high + ")"
	default:
		p.mapNote += " (the distance chosen in each frame for how fast the ground moves there" + high + ")"
	}
	if ctx.Route3D.Rise > 0 {
		p.mapNote += fmt.Sprintf(", gliding over the ground's rises over %s", ctx.Route3D.Rise)
	}
	if ctx.Route3D.Exaggeration != 1 {
		p.mapNote += fmt.Sprintf(", hills %g times their height", ctx.Route3D.Exaggeration)
	}
	if p.alts != nil {
		p.mapNote += ", the aircraft at the altitude it reported"
		if above := p.aboveThePicture(*ctx.Route3D, ctx.Timeline); above > 0 {
			p.mapNote += fmt.Sprintf(" -- above the picture in %.0f%% of the frames, followed from %s; a greater --route-distance, or auto, keeps it in", 100*above, formatFollow(ctx.Route3D.Distance))
		}
	}
	if p.flight.Leveled() {
		p.mapNote += "; the ground is drawn level: there is no elevation for it"
	}
	if !outlines {
		p.mapNote += "; the store holds no country outlines, so countries are named only where the map names them and no state's border is drawn apart -- \"osmbase boundaries\" fetches them"
	} else if countriesNamed > 0 {
		p.mapNote += fmt.Sprintf("; countries named at %d places beside the route", countriesNamed)
	}
	if namesErr != nil {
		p.mapNote += "; the names could not be planned, and may flicker: " + namesErr.Error()
	}
	if len(ctx.Highlights) > 0 {
		start := ctx.Timeline.Start()
		p.marks = make([]routeMark, len(ctx.Highlights))
		zoomed := false
		for i, hl := range ctx.Highlights {
			i0, i1, ok := route.SpanIndices(p.pts, start.Add(hl.From), start.Add(hl.To))
			p.marks[i] = routeMark{ok: ok, i0: i0, i1: i1}
			zoomed = zoomed || hl.Zoom
		}
		if zoomed {
			p.mapNote += "; a highlight's zoom is not drawn in a flyover, whose camera follows the activity already"
		}
	}
	return p, "", true
}

// Static fits the map's credit to the box, once; everything else is drawn
// per frame, over the box.
func (p *flyoverPainter) Static(c *Canvas) {
	drawMapCredit(c, p.box, p.mapCredit, p.creditPx, &p.creditFitted)
}

// Dynamic draws the frame's picture, the route over it through the frame's
// camera -- the whole of it dim, the part covered bright, each highlight's
// stretch -- the current position, and the credit.
func (p *flyoverPainter) Dynamic(c *Canvas, f Frame) {
	if p.suppressMap || f.Index < 0 || f.Index >= len(p.cams) {
		return
	}
	pic, err := p.flight.Picture(context.Background(), f.Index, p.cams[f.Index], p.air)
	if err != nil {
		// A frame whose map could not be drawn is not drawn as something
		// else: the box keeps the background, and the route is still
		// placed -- through nothing, so it is not. The summary's coverage
		// says the map was short.
		return
	}
	img := pic.Image
	c.Image(img, Box{X: p.box.X, Y: p.box.Y, W: float64(img.Bounds().Dx()), H: float64(img.Bounds().Dy())}, 1)

	n := len(p.pts)
	xs, ys := make([]float64, n), make([]float64, n)
	in, seen := make([]bool, n), make([]bool, n)
	for i, pt := range p.pts {
		if p.ptsH != nil {
			xs[i], ys[i], in[i], seen[i] = p.placeAt(pic, pt, p.ptsH[i])
			continue
		}
		xs[i], ys[i], in[i], seen[i] = p.place(pic, pt)
	}
	edges := make([]routeEdge, n)
	for i := 0; i+1 < n; i++ {
		if in[i] != in[i+1] {
			edges[i] = p.edge(pic, i)
		}
	}
	s := route3DPainter{xs: xs, ys: ys, in: in, seen: seen, edges: edges}
	s.stroke(c, 0, n-1, p.outlineW, routeInks(p.inks, true, c.Theme).Dim, 1)
	pos, havePos := p.position(f.At)
	if drawn := route.IndexAt(p.pts, f.At); drawn >= 0 {
		ink := routeInks(p.inks, true, c.Theme).Foreground
		if drawn >= 1 {
			s.stroke(c, 0, drawn, p.coveredW, ink, 1)
		}
		// On from the last drawn point to the position, so the line
		// covered reaches the dot rather than stopping short of it by up
		// to a thinned stretch.
		if havePos {
			x, y, posIn, posSeen := p.place(pic, pos)
			tail := route3DPainter{xs: []float64{xs[drawn], x}, ys: []float64{ys[drawn], y}, in: []bool{in[drawn], posIn}, seen: []bool{seen[drawn], posSeen}}
			tail.stroke(c, 0, 1, p.coveredW, ink, 1)
		}
	}
	for i, m := range p.marks {
		if !m.ok {
			continue
		}
		alpha := highlightRestAlpha
		if i == f.Interval {
			alpha = restAlpha(f.IntervalWeight)
		}
		s.stroke(c, m.i0, m.i1, p.coveredW, routeInks(p.inks, true, c.Theme).Highlight, alpha)
	}
	// The ends stand where their places are seen; see route3DPainter.
	endMarks(c, p.box, p.ends, p.all[0], p.all[len(p.all)-1], p.dotR, func(pt route.Point) (float64, float64, bool) {
		x, y, in, seen := p.place(pic, pt)
		return x, y, in && seen
	})
	if havePos {
		if x, y, in, seen := p.place(pic, pos); in {
			p.plumb(c, pic, pos, x, y)
			alpha := 1.0
			if !seen {
				alpha = hiddenAlpha
			}
			heading, ok := travelHeading(f, p.tl, p.all, p.maxGap, pos, func(pt route.Point) (float64, float64, bool) {
				x, y, in, _ := p.place(pic, pt)
				return x, y, in
			})
			positionMark(c, p.box, p.icon, x, y, p.dotR, routeInks(p.inks, true, c.Theme).Accent, alpha, heading, ok)
		}
	}
	drawCard(c, p.box, cardAt(p.card, f.Index, p.frames), cardWeight(f.Index, p.frames, p.lead, p.tail, p.fps))
	fitted := p.creditFitted
	drawMapCredit(c, p.box, p.mapCredit, p.creditPx, &fitted)
}

// place is where pt is drawn in the frame through pic's camera, whether it
// is in the picture at all, and whether it is seen there: on the ground, or
// at its height for an activity in the air.
func (p *flyoverPainter) place(pic *perspective.Picture, pt route.Point) (x, y float64, in, seen bool) {
	if p.alts != nil {
		return p.placeAt(pic, pt, p.height(pt))
	}
	co := osm.Coord{Lat: pt.Lat, Lon: pt.Lon}
	x, y, in = pic.Project(co)
	if !in {
		return 0, 0, false, false
	}
	_, _, seen = pic.Locate(co)
	return x + p.box.X, y + p.box.Y, true, seen
}

// plumbAlpha is how strongly the line from an aircraft down to the ground
// under it is drawn: enough to be read, not so much as to be taken for
// the route.
const plumbAlpha = 0.6

// plumb draws, for an activity in the air drawn at (x, y), a line straight
// down from it to the ground under it at pos, so that it is seen to be
// above the ground rather than further along it: in a picture looking
// down at the ground, something high over a place and something on the
// ground beyond it are drawn at the same point. Under the position mark,
// which covers its top.
func (p *flyoverPainter) plumb(c *Canvas, pic *perspective.Picture, pos route.Point, x, y float64) {
	if p.alts == nil {
		return
	}
	gx, gy, in := pic.Project(osm.Coord{Lat: pos.Lat, Lon: pos.Lon})
	if !in {
		return
	}
	gx, gy = gx+p.box.X, gy+p.box.Y
	if math.Hypot(gx-x, gy-y) < p.dotR {
		return
	}
	c.Polyline([]float64{x, gx}, []float64{y, gy}, p.outlineW, Fade(routeInks(p.inks, true, c.Theme).Foreground, plumbAlpha))
}

// edgeSteps is how many times edge halves a segment: a twelfth halving
// of a segment the height of a picture is under a pixel of it.
const edgeSteps = 12

// edge is where drawn segment i, one end in the picture and the other not,
// leaves the picture: found by halving it, each point between placed as
// the ends are -- on the ground, or at the height between theirs. The
// points are thinned for the outline, and near the camera one segment can
// span half the picture; drawn only between points in it, the line
// stopped in mid-picture, well short of the edge it runs out over.
func (p *flyoverPainter) edge(pic *perspective.Picture, i int) routeEdge {
	a, b := p.pts[i], p.pts[i+1]
	ha, hb := 0.0, 0.0
	if p.ptsH != nil {
		ha, hb = p.ptsH[i], p.ptsH[i+1]
	}
	at := func(f float64) (x, y float64, in bool) {
		pt := route.Point{Lat: a.Lat + (b.Lat-a.Lat)*f, Lon: a.Lon + (b.Lon-a.Lon)*f}
		if p.ptsH != nil {
			x, y, in, _ = p.placeAt(pic, pt, ha+(hb-ha)*f)
			return x, y, in
		}
		co := osm.Coord{Lat: pt.Lat, Lon: pt.Lon}
		if x, y, in = pic.Project(co); in {
			x, y = x+p.box.X, y+p.box.Y
		}
		return x, y, in
	}
	// lo is in the picture, hi not; from b's end when it is b that is in.
	lo, hi := 0.0, 1.0
	if _, _, in := at(0); !in {
		lo, hi = 1, 0
	}
	var e routeEdge
	for range edgeSteps {
		mid := (lo + hi) / 2
		if x, y, in := at(mid); in {
			lo, e = mid, routeEdge{x: x, y: y, ok: true}
		} else {
			hi = mid
		}
	}
	return e
}

// position is where the activity is drawn at at: where it was, and for an
// activity in the air, averaged over the reports either side, as its
// altitude is (see route.TrackerSteady).
func (p *flyoverPainter) position(at time.Time) (route.Point, bool) {
	if p.alts != nil {
		return route.SteadyPositionAt(p.all, at, p.maxGap, route.TrackerSteady)
	}
	return route.PositionAt(p.all, at, p.maxGap)
}

// placeAt is place for pt h metres above sea level.
func (p *flyoverPainter) placeAt(pic *perspective.Picture, pt route.Point, h float64) (x, y float64, in, seen bool) {
	co := osm.Coord{Lat: pt.Lat, Lon: pt.Lon}
	x, y, in = pic.ProjectAt(co, h)
	if !in {
		return 0, 0, false, false
	}
	_, _, seen = pic.LocateAt(co, h)
	return x + p.box.X, y + p.box.Y, true, seen
}

// aboveThePicture is the share of the frames following the activity in
// the air in which it is too high above the point followed to be in the
// picture: none when the distance is chosen, which keeps it in. A distance
// given is kept, and this says what it cost.
func (p *flyoverPainter) aboveThePicture(r Route3D, tl Timeline) float64 {
	if r.Distance <= 0 || len(p.cams) == 0 {
		return 0
	}
	ex := r.Exaggeration
	if ex == 0 {
		ex = 1
	}
	out := 0
	for i, c := range p.cams {
		h := p.alts.At(tl.At(i))
		if c.HasTargetHeight {
			h -= c.TargetHeight
		}
		if route.AboveThePicture(h*ex, c) {
			out++
		}
	}
	return float64(out) / float64(len(p.cams))
}

// height is how high an activity in the air is drawn at pt: its altitude
// then, and never below the ground there. A flight tracker reports an
// aircraft on the ground at 0 wherever the airport is, and its altitude
// is the barometer's, which can read a little low on the way down; the
// ground is the floor of both.
func (p *flyoverPainter) height(pt route.Point) float64 {
	h := p.alts.At(pt.Time)
	if g, ok := p.flight.Ground(osm.Coord{Lat: pt.Lat, Lon: pt.Lon}); ok && g > h {
		h = g
	}
	return h
}

// formatFollow is a distance followed from: metres under a kilometre, a
// tenth of one under a hundred, whole ones above.
func formatFollow(m float64) string {
	switch {
	case m < 1000:
		return fmt.Sprintf("%.0f m", m)
	case m < 100_000:
		return fmt.Sprintf("%.1f km", m/1000)
	}
	return fmt.Sprintf("%.0f km", m/1000)
}

// BasemapNote says how the route was flown over, and anything declined.
func (p *flyoverPainter) BasemapNote() string { return p.mapNote }

// BasemapDrew is true: a flyover exists only once its map was laid out.
func (p *flyoverPainter) BasemapDrew() bool { return true }

// SuppressBasemap leaves the flyover out of the next draws, or puts it
// back; see BasemapSuppressor. The whole box is the map, and the route on
// it is placed through the picture, so suppressed the panel draws nothing
// -- which also spares the pictures of the frames sampled.
func (p *flyoverPainter) SuppressBasemap(v bool) { p.suppressMap = v }
