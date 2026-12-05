// Package render draws Excalidraw boards onto RGBA canvases and exports PNG images.
package render

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/caelaxie/rexboard/internal/board"
	"github.com/fogleman/gg"
	"golang.org/x/image/font"
)

var PaletteColors = [6]string{
	"#1e1e1e",
	"#e03131",
	"#2f9e44",
	"#1971c2",
	"#f08c00",
	"#9c36b5",
}

var PaletteFillColors = [6]string{
	"#dee2e6",
	"#ffc9c9",
	"#b2f2bb",
	"#a5d8ff",
	"#ffec99",
	"#eebefa",
}

func FillColorForStroke(stroke string) string {
	for i, sc := range PaletteColors {
		if strings.EqualFold(stroke, sc) {
			return PaletteFillColors[i]
		}
	}
	return stroke
}

type Theme struct {
	Paper    color.RGBA
	Ink      color.RGBA
	Accent   color.RGBA
	StatusFg color.RGBA
	StatusBg color.RGBA
	IsDark   bool
}

// LightTheme and DarkTheme mirror Rex's Merino Light and Merino Dark terminal
// themes so the board matches the panes around it.
func LightTheme() Theme {
	return Theme{
		Paper:    color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff},
		Ink:      color.RGBA{R: 0x1f, G: 0x23, B: 0x28, A: 0xff},
		Accent:   color.RGBA{R: 0x09, G: 0x69, B: 0xda, A: 0xff},
		StatusFg: color.RGBA{R: 0x1f, G: 0x23, B: 0x28, A: 0xff},
		StatusBg: color.RGBA{R: 0xf6, G: 0xf8, B: 0xfa, A: 0xff},
		IsDark:   false,
	}
}

func DarkTheme() Theme {
	return Theme{
		Paper:    color.RGBA{R: 0x0d, G: 0x11, B: 0x17, A: 0xff},
		Ink:      color.RGBA{R: 0xe6, G: 0xed, B: 0xf3, A: 0xff},
		Accent:   color.RGBA{R: 0x2f, G: 0x81, B: 0xf7, A: 0xff},
		StatusFg: color.RGBA{R: 0xe6, G: 0xed, B: 0xf3, A: 0xff},
		StatusBg: color.RGBA{R: 0x16, G: 0x1b, B: 0x22, A: 0xff},
		IsDark:   true,
	}
}

func ThemeFromBackground(r, g, b uint8) Theme {
	lum := (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)) / 255.0
	if lum < 0.5 {
		t := DarkTheme()
		t.Paper = color.RGBA{R: r, G: g, B: b, A: 0xff}
		return t
	}
	t := LightTheme()
	t.Paper = color.RGBA{R: r, G: g, B: b, A: 0xff}
	return t
}

func parseHexChannel(s string) (uint8, bool) {
	if len(s) == 0 || len(s) > 4 {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 16, 16)
	if err != nil {
		return 0, false
	}
	switch len(s) {
	case 1:
		return uint8(v * 17), true
	case 2:
		return uint8(v), true
	case 3:
		return uint8(v >> 4), true
	case 4:
		return uint8(v >> 8), true
	}
	return 0, false
}

func ParseHexColor(css string) (uint8, uint8, uint8, bool) {
	s := strings.TrimSpace(css)
	if !strings.HasPrefix(s, "#") {
		return 0, 0, 0, false
	}
	hexPart := s[1:]
	switch len(hexPart) {
	case 3, 4:
		r, okR := parseHexChannel(hexPart[0:1])
		g, okG := parseHexChannel(hexPart[1:2])
		b, okB := parseHexChannel(hexPart[2:3])
		return r, g, b, okR && okG && okB
	case 6, 8:
		r, okR := parseHexChannel(hexPart[0:2])
		g, okG := parseHexChannel(hexPart[2:4])
		b, okB := parseHexChannel(hexPart[4:6])
		return r, g, b, okR && okG && okB
	default:
		return 0, 0, 0, false
	}
}

func shadeColor(css string, theme Theme, isFill bool, opacity float64) (color.RGBA, bool) {
	s := strings.TrimSpace(css)
	if s == "" || s == "transparent" {
		return color.RGBA{}, false
	}
	r, g, b, ok := ParseHexColor(s)
	if !ok {
		return withAlpha(theme.Ink, opacity), true
	}
	lum := (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)) / 255.0
	if lum < 0.18 {
		c := theme.Ink
		if isFill {
			return withAlpha(c, opacity*0.25), true
		}
		return withAlpha(c, opacity), true
	}
	if theme.IsDark {
		rf, gf, bf := float64(r)/255.0, float64(g)/255.0, float64(b)/255.0
		maxC := max(rf, max(gf, bf))
		minC := min(rf, min(gf, bf))
		l := (maxC + minC) / 2.0
		if isFill && l > 0.65 {
			scale := 0.42 / l
			r = uint8(min(255, math.Round(rf*scale*255)))
			g = uint8(min(255, math.Round(gf*scale*255)))
			b = uint8(min(255, math.Round(bf*scale*255)))
		} else if !isFill && l < 0.45 {
			boost := 0.62 / max(l, 0.05)
			r = uint8(min(255, math.Round(rf*boost*255)))
			g = uint8(min(255, math.Round(gf*boost*255)))
			b = uint8(min(255, math.Round(bf*boost*255)))
		}
	}
	return withAlpha(color.RGBA{R: r, G: g, B: b, A: 0xff}, opacity), true
}

func withAlpha(c color.RGBA, opacity float64) color.RGBA {
	a := min(max(opacity, 0.0), 1.0)
	return color.RGBA{
		R: c.R,
		G: c.G,
		B: c.B,
		A: uint8(math.Round(float64(c.A) * a)),
	}
}

type View struct {
	X    float64
	Y    float64
	Zoom float64
}

func DefaultView() View {
	return View{X: 0, Y: 0, Zoom: 1.0}
}

func (v View) ToScreen(p board.Point) board.Point {
	z := v.Zoom
	if z <= 0 {
		z = 1.0
	}
	return board.Point{
		X: (p.X - v.X) * z,
		Y: (p.Y - v.Y) * z,
	}
}

func (v View) ToWorld(px, py float64) board.Point {
	z := v.Zoom
	if z <= 0 {
		z = 1.0
	}
	return board.Point{
		X: v.X + px/z,
		Y: v.Y + py/z,
	}
}

func (v View) VisibleWorld(widthPx, heightPx int) board.Rect {
	tl := v.ToWorld(0, 0)
	br := v.ToWorld(float64(widthPx), float64(heightPx))
	return board.RectAround(tl, br)
}

type Handle int

const (
	HandleNone Handle = iota
	HandleNW
	HandleN
	HandleNE
	HandleE
	HandleSE
	HandleS
	HandleSW
	HandleW
)

func ResizeHandles(r board.Rect) [8]struct {
	Handle Handle
	Point  board.Point
} {
	cx, cy := (r.X0+r.X1)/2, (r.Y0+r.Y1)/2
	return [8]struct {
		Handle Handle
		Point  board.Point
	}{
		{HandleNW, board.Point{X: r.X0, Y: r.Y0}},
		{HandleN, board.Point{X: cx, Y: r.Y0}},
		{HandleNE, board.Point{X: r.X1, Y: r.Y0}},
		{HandleE, board.Point{X: r.X1, Y: cy}},
		{HandleSE, board.Point{X: r.X1, Y: r.Y1}},
		{HandleS, board.Point{X: cx, Y: r.Y1}},
		{HandleSW, board.Point{X: r.X0, Y: r.Y1}},
		{HandleW, board.Point{X: r.X0, Y: cy}},
	}
}

type Overlay struct {
	Selected         map[string]bool
	SingleSelectedID string
	Marquee          *board.Rect
	TypingTargetID   string
	TypingBuffer     string
	ShowHelp         bool
}

type CanvasRenderer struct {
	img *image.RGBA
	dc  *gg.Context
	w   int
	h   int
}

func (r *CanvasRenderer) Render(b board.Board, view View, theme Theme, widthPx, heightPx int, overlay Overlay) *image.RGBA {
	if widthPx < 1 {
		widthPx = 1
	}
	if heightPx < 1 {
		heightPx = 1
	}
	if r.img == nil || r.w != widthPx || r.h != heightPx {
		r.img = image.NewRGBA(image.Rect(0, 0, widthPx, heightPx))
		r.dc = gg.NewContextForRGBA(r.img)
		r.w = widthPx
		r.h = heightPx
	}

	fillRGBA(r.img, theme.Paper)

	zoom := view.Zoom
	if zoom <= 0 {
		zoom = 1.0
	}
	visible := view.VisibleWorld(widthPx, heightPx).Grow(64.0 / zoom)

	typedContainerRendered := false
	for i := range b.Elements {
		el := &b.Elements[i]
		if el.IsDeleted {
			continue
		}
		if el.Type == "text" && el.ContainerID != "" {
			if overlay.TypingTargetID != "" && (overlay.TypingTargetID == el.ID || overlay.TypingTargetID == el.ContainerID) {
				continue
			}
		}
		if !el.Bounds().Grow(32.0).Intersects(visible) {
			continue
		}
		r.drawElement(b, el, view, theme, overlay)
		if overlay.TypingTargetID != "" && overlay.TypingTargetID == el.ID && el.IsAttachableShape() {
			r.drawCenteredTextInShape(el, overlay.TypingBuffer+"|", board.DefaultFontSize, el.StrokeColor, view, theme)
			typedContainerRendered = true
		}
	}

	if overlay.TypingTargetID != "" && !typedContainerRendered {
		if idx := b.FindIndex(overlay.TypingTargetID); idx >= 0 {
			target := &b.Elements[idx]
			if target.Type == "text" {
				if target.ContainerID != "" {
					if cIdx := b.FindIndex(target.ContainerID); cIdx >= 0 {
						r.drawCenteredTextInShape(&b.Elements[cIdx], overlay.TypingBuffer+"|", target.FontSize, target.StrokeColor, view, theme)
					}
				}
			}
		}
	}

	r.drawOverlay(b, view, theme, overlay)
	if overlay.ShowHelp {
		r.drawHelpCard(theme, widthPx, heightPx)
	}
	return r.img
}

func (r *CanvasRenderer) drawElement(b board.Board, el *board.Element, view View, theme Theme, overlay Overlay) {
	dc := r.dc
	dc.SetDash()
	dc.SetLineCapRound()
	dc.SetLineJoinRound()

	rng := newWobble(el.Seed)
	rough := el.Roughness()
	opacity := el.Opacity()
	zoom := max(view.Zoom, 0.05)
	lineW := max(1.0, el.StrokeWidth*zoom)

	switch el.Type {
	case "rectangle", "diamond", "ellipse":
		poly := shapeWorldOutline(el, &rng, rough)
		r.fillPolygon(poly, el, view, theme, opacity, lineW, &rng, rough)
		strokeCol, ok := shadeColor(el.StrokeColor, theme, false, opacity)
		if ok {
			dc.SetRGBA255(int(strokeCol.R), int(strokeCol.G), int(strokeCol.B), int(strokeCol.A))
			dc.SetLineWidth(lineW)
			applyDash(dc, el.StrokeStyle, lineW)
			addWobblyPath(dc, poly, view, &rng, rough, el.Type != "ellipse")
			dc.Stroke()
			dc.SetDash()
		}

	case "line", "arrow":
		pts := el.WorldPoints()
		if len(pts) < 2 {
			return
		}
		strokeCol, ok := shadeColor(el.StrokeColor, theme, false, opacity)
		if !ok {
			return
		}
		dc.SetRGBA255(int(strokeCol.R), int(strokeCol.G), int(strokeCol.B), int(strokeCol.A))
		dc.SetLineWidth(lineW)
		applyDash(dc, el.StrokeStyle, lineW)
		addWobblyPath(dc, pts, view, &rng, rough, true)
		dc.Stroke()
		dc.SetDash()

		r.drawArrowheads(el, pts, strokeCol, lineW, view, &rng, rough)

	case "freedraw":
		pts := el.WorldPoints()
		if len(pts) == 0 {
			return
		}
		strokeCol, ok := shadeColor(el.StrokeColor, theme, false, opacity)
		if !ok {
			return
		}
		dc.SetRGBA255(int(strokeCol.R), int(strokeCol.G), int(strokeCol.B), int(strokeCol.A))
		dc.SetLineWidth(lineW)
		applyDash(dc, el.StrokeStyle, lineW)
		if len(pts) == 1 {
			sp := view.ToScreen(pts[0])
			dc.DrawCircle(sp.X, sp.Y, max(1.5, lineW*0.6))
			dc.Fill()
		} else {
			sp0 := view.ToScreen(pts[0])
			dc.MoveTo(sp0.X, sp0.Y)
			for i := 1; i+1 < len(pts); i++ {
				a := view.ToScreen(pts[i])
				pt := view.ToScreen(pts[i+1])
				dc.QuadraticTo(a.X, a.Y, (a.X+pt.X)/2, (a.Y+pt.Y)/2)
			}
			last := view.ToScreen(pts[len(pts)-1])
			dc.LineTo(last.X, last.Y)
			dc.Stroke()
		}
		dc.SetDash()

	case "text":
		text := el.Text
		if overlay.TypingTargetID == el.ID {
			text = overlay.TypingBuffer + "|"
		}
		if strings.TrimSpace(text) == "" && overlay.TypingTargetID != el.ID {
			return
		}
		if el.ContainerID != "" {
			if cIdx := b.FindIndex(el.ContainerID); cIdx >= 0 {
				r.drawCenteredTextInShape(&b.Elements[cIdx], text, el.FontSize, el.StrokeColor, view, theme)
				return
			}
		}
		r.drawStandaloneText(el, text, view, theme)

	default:
		poly := el.WorldPolygon()
		strokeCol, ok := shadeColor(el.StrokeColor, theme, false, opacity)
		if !ok {
			strokeCol = theme.Ink
		}
		dc.SetRGBA255(int(strokeCol.R), int(strokeCol.G), int(strokeCol.B), int(strokeCol.A))
		dc.SetLineWidth(max(1.0, 1.5*zoom))
		dc.SetDash(max(4.0, 6.0*zoom), max(3.0, 5.0*zoom))
		for i, p := range poly {
			sp := view.ToScreen(p)
			if i == 0 {
				dc.MoveTo(sp.X, sp.Y)
			} else {
				dc.LineTo(sp.X, sp.Y)
			}
		}
		dc.Stroke()
		dc.SetDash()
	}
}

func shapeWorldOutline(el *board.Element, rng *wobbleRNG, rough float64) []board.Point {
	if el.Type == "ellipse" {
		f := el.Frame()
		rx, ry := f.Width()/2, f.Height()/2
		cx, cy := f.X0+rx, f.Y0+ry
		const steps = 48
		pts := make([]board.Point, steps+1)
		amp := min(max(rx, ry)*0.018, 2.2) * rough
		p1 := rng.next() * math.Pi
		p2 := rng.next() * math.Pi
		p3 := rng.next() * math.Pi
		a1 := rng.next() * amp
		a2 := rng.next() * amp * 0.65
		a3 := rng.next() * amp * 0.35
		c := el.Center()
		for i := 0; i < steps; i++ {
			a := float64(i) / steps * 2 * math.Pi
			dr := a1*math.Cos(a+p1) + a2*math.Cos(2*a+p2) + a3*math.Cos(3*a+p3)
			p := board.Point{
				X: cx + (rx+dr)*math.Cos(a),
				Y: cy + (ry+dr)*math.Sin(a),
			}
			if el.Angle != 0 {
				p = p.Rotate(c, el.Angle)
			}
			pts[i] = p
		}
		pts[steps] = pts[0]
		return pts
	}
	return el.WorldPolygon()
}

func (r *CanvasRenderer) fillPolygon(poly []board.Point, el *board.Element, view View, theme Theme, opacity, lineW float64, rng *wobbleRNG, rough float64) {
	if len(poly) < 3 {
		return
	}
	fillCol, hasFill := shadeColor(el.BackgroundColor, theme, true, opacity)
	if !hasFill {
		return
	}
	dc := r.dc
	dc.SetRGBA255(int(fillCol.R), int(fillCol.G), int(fillCol.B), int(fillCol.A))

	switch el.FillStyle {
	case "solid":
		for i, p := range poly {
			sp := view.ToScreen(p)
			if i == 0 {
				dc.MoveTo(sp.X, sp.Y)
			} else {
				dc.LineTo(sp.X, sp.Y)
			}
		}
		dc.ClosePath()
		dc.Fill()

	default:
		gap := max(7.0, el.StrokeWidth*4.0)
		dc.SetLineWidth(max(1.0, lineW*0.65))
		dc.SetDash()
		addHachureSegments(dc, poly, -0.72, gap, view, rng, rough)
		if el.FillStyle == "cross-hatch" {
			addHachureSegments(dc, poly, 0.72, gap, view, rng, rough)
		}
		dc.Stroke()
	}
}

func addHachureSegments(dc *gg.Context, poly []board.Point, angle, gap float64, view View, rng *wobbleRNG, rough float64) {
	if len(poly) < 3 || gap <= 0 {
		return
	}
	origin := poly[0]
	rot := make([]board.Point, len(poly))
	minY, maxY := math.MaxFloat64, -math.MaxFloat64
	for i, p := range poly {
		rp := p.Rotate(origin, angle)
		rot[i] = rp
		if rp.Y < minY {
			minY = rp.Y
		}
		if rp.Y > maxY {
			maxY = rp.Y
		}
	}
	if maxY-minY <= 0 {
		return
	}
	if (maxY-minY)/gap > 160 {
		gap = (maxY - minY) / 160.0
	}

	var xs []float64
	for y := minY + gap*0.5; y < maxY; y += gap {
		xs = xs[:0]
		for i := 0; i+1 < len(rot); i++ {
			a, b := rot[i], rot[i+1]
			if (a.Y <= y && b.Y > y) || (b.Y <= y && a.Y > y) {
				t := (y - a.Y) / (b.Y - a.Y)
				xs = append(xs, a.X+t*(b.X-a.X))
			}
		}
		sort.Float64s(xs)
		for j := 0; j+1 < len(xs); j += 2 {
			p0 := board.Point{X: xs[j], Y: y}.Rotate(origin, -angle)
			p1 := board.Point{X: xs[j+1], Y: y}.Rotate(origin, -angle)
			addBowedSegment(dc, p0, p1, view, rng, rough*0.7)
		}
	}
}

func addWobblyPath(dc *gg.Context, pts []board.Point, view View, rng *wobbleRNG, rough float64, bowedSegments bool) {
	if len(pts) < 2 {
		return
	}
	if !bowedSegments || rough <= 0 {
		sp0 := view.ToScreen(pts[0])
		dc.MoveTo(sp0.X, sp0.Y)
		for _, p := range pts[1:] {
			sp := view.ToScreen(p)
			dc.LineTo(sp.X, sp.Y)
		}
		return
	}
	for i := 0; i+1 < len(pts); i++ {
		addBowedSegment(dc, pts[i], pts[i+1], view, rng, rough)
	}
}

func addBowedSegment(dc *gg.Context, a, b board.Point, view View, rng *wobbleRNG, rough float64) {
	length := a.Distance(b)
	if length < 1e-6 {
		return
	}
	jitter := min(rough*0.75, length*0.08)
	ja := board.Point{X: a.X + rng.next()*jitter, Y: a.Y + rng.next()*jitter}
	jb := board.Point{X: b.X + rng.next()*jitter, Y: b.Y + rng.next()*jitter}
	bow := rough * min(0.6+length*0.012, 3.0)
	nx, ny := (a.Y-b.Y)/length, (b.X-a.X)/length
	off := rng.next() * bow
	ctrl := board.Point{
		X: (a.X+b.X)/2 + nx*off,
		Y: (a.Y+b.Y)/2 + ny*off,
	}
	sa := view.ToScreen(ja)
	sc := view.ToScreen(ctrl)
	sb := view.ToScreen(jb)
	dc.MoveTo(sa.X, sa.Y)
	dc.QuadraticTo(sc.X, sc.Y, sb.X, sb.Y)
}

func (r *CanvasRenderer) drawArrowheads(el *board.Element, pts []board.Point, col color.RGBA, lineW float64, view View, rng *wobbleRNG, rough float64) {
	dc := r.dc
	dc.SetRGBA255(int(col.R), int(col.G), int(col.B), int(col.A))
	dc.SetLineWidth(lineW)

	drawHead := func(kind string, tip, from board.Point) {
		if kind == "" || kind == "none" {
			return
		}
		segLen := tip.Distance(from)
		if segLen < 1e-3 {
			return
		}
		angle := math.Atan2(tip.Y-from.Y, tip.X-from.X)
		back := angle + math.Pi
		size := min(12.0+el.StrokeWidth*3.0, max(8.0, segLen*0.55))
		along := func(a, d float64) board.Point {
			return board.Point{X: tip.X + d*math.Cos(a), Y: tip.Y + d*math.Sin(a)}
		}
		switch kind {
		case "triangle", "triangle_outline":
			p1 := along(back+0.42, size)
			p2 := along(back-0.42, size)
			st, s1, s2 := view.ToScreen(tip), view.ToScreen(p1), view.ToScreen(p2)
			dc.MoveTo(st.X, st.Y)
			dc.LineTo(s1.X, s1.Y)
			dc.LineTo(s2.X, s2.Y)
			dc.ClosePath()
			if kind == "triangle" {
				dc.Fill()
			} else {
				dc.Stroke()
			}
		case "dot", "circle", "circle_outline":
			rad := size * 0.28
			c := view.ToScreen(along(back, rad))
			dc.DrawCircle(c.X, c.Y, max(2.0, rad*view.Zoom))
			if kind == "circle_outline" {
				dc.Stroke()
			} else {
				dc.Fill()
			}
		case "bar":
			p1 := along(angle+math.Pi/2, size*0.5)
			p2 := along(angle-math.Pi/2, size*0.5)
			addBowedSegment(dc, p1, p2, view, rng, rough)
			dc.Stroke()
		default:
			p1 := along(back+0.46, size)
			p2 := along(back-0.46, size)
			addBowedSegment(dc, p1, tip, view, rng, rough)
			addBowedSegment(dc, p2, tip, view, rng, rough)
			dc.Stroke()
		}
	}

	if sh := el.StartArrowhead(); sh != "" && len(pts) >= 2 {
		drawHead(sh, pts[0], pts[1])
	}
	if eh := el.EndArrowhead(); eh != "" && len(pts) >= 2 {
		drawHead(eh, pts[len(pts)-1], pts[len(pts)-2])
	}
}

func (r *CanvasRenderer) drawStandaloneText(el *board.Element, text string, view View, theme Theme) {
	fs := el.FontSize
	if fs <= 0 {
		fs = board.DefaultFontSize
	}
	col, ok := shadeColor(el.StrokeColor, theme, false, el.Opacity())
	if !ok {
		col = theme.Ink
	}
	screenFS := fs * max(view.Zoom, 0.1)
	if screenFS < 4 {
		return
	}
	pos := view.ToScreen(board.Point{X: el.X, Y: el.Y})
	c := view.ToScreen(el.Center())
	r.drawLines(strings.Split(text, "\n"), pos.X, pos.Y, screenFS, col, false, c, el.Angle)
}

func (r *CanvasRenderer) drawCenteredTextInShape(shape *board.Element, text string, fontSize float64, strokeColor string, view View, theme Theme) {
	if strings.TrimSpace(text) == "" {
		return
	}
	fs := fontSize
	if fs <= 0 {
		fs = board.DefaultFontSize
	}
	col, ok := shadeColor(strokeColor, theme, false, shape.Opacity())
	if !ok {
		col = theme.Ink
	}
	screenFS := fs * max(view.Zoom, 0.1)
	if screenFS < 4 {
		return
	}
	c := view.ToScreen(shape.Center())
	r.drawLines(strings.Split(text, "\n"), c.X, c.Y, screenFS, col, true, c, shape.Angle)
}

func (r *CanvasRenderer) drawLines(lines []string, x, y, screenFontSize float64, col color.RGBA, centered bool, rotCenter board.Point, angle float64) {
	sz := max(6, min(256, int(math.Round(screenFontSize))))
	board.WithFontFace(sz, func(face font.Face) {
		dc := r.dc
		dc.Push()
		if angle != 0 {
			dc.RotateAbout(angle, rotCenter.X, rotCenter.Y)
		}
		dc.SetFontFace(face)
		dc.SetRGBA255(int(col.R), int(col.G), int(col.B), int(col.A))

		lineStep := float64(sz) * board.LineLeading
		if centered {
			totalH := float64(len(lines)) * lineStep
			startY := y - totalH/2 + float64(sz)*0.82
			for i, line := range lines {
				dc.DrawStringAnchored(line, x, startY+float64(i)*lineStep, 0.5, 0)
			}
		} else {
			baseY := y + float64(sz)*0.88
			for i, line := range lines {
				dc.DrawString(line, x, baseY+float64(i)*lineStep)
			}
		}
		dc.Pop()
	})
}

func (r *CanvasRenderer) drawOverlay(b board.Board, view View, theme Theme, overlay Overlay) {
	dc := r.dc
	acc := theme.Accent

	for id := range overlay.Selected {
		idx := b.FindIndex(id)
		if idx < 0 {
			continue
		}
		el := &b.Elements[idx]
		if el.ContainerID != "" {
			continue
		}
		bounds := el.Bounds().Grow(4.0 / max(view.Zoom, 0.1))
		tl := view.ToScreen(board.Point{X: bounds.X0, Y: bounds.Y0})
		br := view.ToScreen(board.Point{X: bounds.X1, Y: bounds.Y1})
		dc.SetRGBA255(int(acc.R), int(acc.G), int(acc.B), 210)
		dc.SetLineWidth(1.5)
		dc.SetDash(5, 4)
		dc.DrawRectangle(tl.X, tl.Y, br.X-tl.X, br.Y-tl.Y)
		dc.Stroke()
		dc.SetDash()
	}

	if overlay.SingleSelectedID != "" {
		if idx := b.FindIndex(overlay.SingleSelectedID); idx >= 0 {
			el := &b.Elements[idx]
			bounds := el.Bounds()
			for _, h := range ResizeHandles(bounds) {
				sp := view.ToScreen(h.Point)
				const hs = 7.0
				dc.SetRGBA255(int(theme.Paper.R), int(theme.Paper.G), int(theme.Paper.B), 255)
				dc.DrawRectangle(sp.X-hs/2, sp.Y-hs/2, hs, hs)
				dc.Fill()
				dc.SetRGBA255(int(acc.R), int(acc.G), int(acc.B), 255)
				dc.SetLineWidth(1.5)
				dc.DrawRectangle(sp.X-hs/2, sp.Y-hs/2, hs, hs)
				dc.Stroke()
			}
		}
	}

	if overlay.Marquee != nil {
		tl := view.ToScreen(board.Point{X: overlay.Marquee.X0, Y: overlay.Marquee.Y0})
		br := view.ToScreen(board.Point{X: overlay.Marquee.X1, Y: overlay.Marquee.Y1})
		w, h := br.X-tl.X, br.Y-tl.Y
		dc.SetRGBA255(int(acc.R), int(acc.G), int(acc.B), 38)
		dc.DrawRectangle(tl.X, tl.Y, w, h)
		dc.Fill()
		dc.SetRGBA255(int(acc.R), int(acc.G), int(acc.B), 200)
		dc.SetLineWidth(1.2)
		dc.DrawRectangle(tl.X, tl.Y, w, h)
		dc.Stroke()
	}
}

func (r *CanvasRenderer) drawHelpCard(theme Theme, widthPx, heightPx int) {
	helpLines := []string{
		"rexboard controls",
		"",
		"v select   h hand     r rect     o ellipse   d diamond",
		"a arrow    l line     p pen      t text      e eraser",
		"1-6 color  b fill     Enter edit shape label / double-click text",
		"Del/Bksp delete       u / Ctrl+Z undo        U / Ctrl+Y redo",
		"f fit view            Wheel pan              Ctrl/Alt+Wheel zoom",
		"@ ask coding agent    ? toggle help          q / Ctrl+C quit",
	}
	cardW := min(float64(widthPx)-24, 540.0)
	cardH := min(float64(heightPx)-24, 230.0)
	if cardW < 120 || cardH < 80 {
		return
	}
	x0 := (float64(widthPx) - cardW) / 2
	y0 := (float64(heightPx) - cardH) / 2

	dc := r.dc
	dc.SetRGBA255(int(theme.Paper.R), int(theme.Paper.G), int(theme.Paper.B), 242)
	dc.DrawRoundedRectangle(x0, y0, cardW, cardH, 8)
	dc.Fill()
	dc.SetRGBA255(int(theme.Accent.R), int(theme.Accent.G), int(theme.Accent.B), 230)
	dc.SetLineWidth(2)
	dc.DrawRoundedRectangle(x0, y0, cardW, cardH, 8)
	dc.Stroke()

	r.drawLines(helpLines, x0+18, y0+14, 14, theme.Ink, false, board.Point{}, 0)
}

func applyDash(dc *gg.Context, style string, lineW float64) {
	switch style {
	case "dashed":
		dc.SetDash(max(6, lineW*4.5), max(4, lineW*3.0))
	case "dotted":
		dc.SetDash(max(2, lineW*1.2), max(4, lineW*2.8))
	default:
		dc.SetDash()
	}
}

type wobbleRNG struct {
	state uint64
}

func newWobble(seed int64) wobbleRNG {
	u := (uint64(seed) * 0x9e3779b97f4a7c15) | 1
	return wobbleRNG{state: u}
}

func (w *wobbleRNG) next() float64 {
	x := w.state
	x ^= x << 13
	x ^= x >> 7
	x ^= x << 17
	w.state = x
	return float64(x%20001)/10000.0 - 1.0
}

func fillRGBA(img *image.RGBA, c color.RGBA) {
	pix := img.Pix
	if len(pix) < 4 {
		return
	}
	pix[0], pix[1], pix[2], pix[3] = c.R, c.G, c.B, c.A
	for filled := 4; filled < len(pix); filled *= 2 {
		copy(pix[filled:], pix[:filled])
	}
}

func RenderExportImage(b board.Board) *image.RGBA {
	bounds, ok := b.Bounds()
	const margin = 40.0
	var renderer CanvasRenderer
	if !ok {
		return renderer.Render(b, DefaultView(), LightTheme(), 640, 400, Overlay{})
	}
	worldW := max(bounds.Width()+margin*2, 120.0)
	worldH := max(bounds.Height()+margin*2, 80.0)
	zoom := 1.0
	const maxDim = 4096.0
	if worldW > maxDim || worldH > maxDim {
		zoom = min(maxDim/worldW, maxDim/worldH)
	}
	w := max(1, int(math.Ceil(worldW*zoom)))
	h := max(1, int(math.Ceil(worldH*zoom)))
	view := View{
		X:    bounds.X0 - margin,
		Y:    bounds.Y0 - margin,
		Zoom: zoom,
	}
	return renderer.Render(b, view, LightTheme(), w, h, Overlay{})
}

func ExportPNG(b board.Board, outPath string) error {
	img := RenderExportImage(b)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return fmt.Errorf("encode png: %w", err)
	}
	dir := filepath.Dir(outPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+filepath.Base(outPath)+".rexboard-export")
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, outPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
