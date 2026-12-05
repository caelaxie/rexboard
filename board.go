// Excalidraw board model, JSON persistence with unknown-field preservation, geometry, and bindings.
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
)

const (
	DefaultInk      = "#1e1e1e"
	DefaultFontSize = 20.0
	LineLeading     = 1.25
	DefaultBindGap  = 4.0
)

var ErrEmptyFile = errors.New("board file is empty")

type Point struct {
	X float64
	Y float64
}

func (p Point) Add(o Point) Point { return Point{X: p.X + o.X, Y: p.Y + o.Y} }
func (p Point) Sub(o Point) Point { return Point{X: p.X - o.X, Y: p.Y - o.Y} }

func (p Point) Distance(o Point) float64 {
	return math.Hypot(p.X-o.X, p.Y-o.Y)
}

func (p Point) Rotate(center Point, angle float64) Point {
	if angle == 0 {
		return p
	}
	sin, cos := math.Sin(angle), math.Cos(angle)
	dx, dy := p.X-center.X, p.Y-center.Y
	return Point{
		X: center.X + dx*cos - dy*sin,
		Y: center.Y + dx*sin + dy*cos,
	}
}

func (p Point) MarshalJSON() ([]byte, error) {
	return json.Marshal([2]float64{p.X, p.Y})
}

func (p *Point) UnmarshalJSON(data []byte) error {
	var arr []float64
	if err := json.Unmarshal(data, &arr); err != nil {
		return err
	}
	if len(arr) < 2 {
		return fmt.Errorf("point requires at least 2 coordinates")
	}
	p.X = arr[0]
	p.Y = arr[1]
	return nil
}

type Rect struct {
	X0 float64
	Y0 float64
	X1 float64
	Y1 float64
}

func RectAround(a, b Point) Rect {
	return Rect{
		X0: min(a.X, b.X),
		Y0: min(a.Y, b.Y),
		X1: max(a.X, b.X),
		Y1: max(a.Y, b.Y),
	}
}

func (r Rect) Width() float64  { return r.X1 - r.X0 }
func (r Rect) Height() float64 { return r.Y1 - r.Y0 }

func (r Rect) Center() Point {
	return Point{X: (r.X0 + r.X1) / 2, Y: (r.Y0 + r.Y1) / 2}
}

func (r Rect) Grow(by float64) Rect {
	return Rect{X0: r.X0 - by, Y0: r.Y0 - by, X1: r.X1 + by, Y1: r.Y1 + by}
}

func (r Rect) Union(o Rect) Rect {
	return Rect{
		X0: min(r.X0, o.X0),
		Y0: min(r.Y0, o.Y0),
		X1: max(r.X1, o.X1),
		Y1: max(r.Y1, o.Y1),
	}
}

func (r Rect) ContainsPoint(p Point) bool {
	return p.X >= r.X0 && p.X <= r.X1 && p.Y >= r.Y0 && p.Y <= r.Y1
}

func (r Rect) Intersects(o Rect) bool {
	return r.X0 <= o.X1 && r.X1 >= o.X0 && r.Y0 <= o.Y1 && r.Y1 >= o.Y0
}

func (r Rect) MapPoint(p Point, to Rect) Point {
	mapAxis := func(v, a0, aw, b0, bw float64) float64 {
		if math.Abs(aw) < 1e-9 {
			return v - a0 + b0
		}
		return b0 + (v-a0)/aw*bw
	}
	return Point{
		X: mapAxis(p.X, r.X0, r.Width(), to.X0, to.Width()),
		Y: mapAxis(p.Y, r.Y0, r.Height(), to.Y0, to.Height()),
	}
}

type Binding struct {
	ElementID string  `json:"elementId"`
	Focus     float64 `json:"focus"`
	Gap       float64 `json:"gap"`
}

type BoundElement struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

type Element struct {
	ID              string
	Type            string
	X               float64
	Y               float64
	Width           float64
	Height          float64
	Angle           float64
	StrokeColor     string
	BackgroundColor string
	FillStyle       string
	StrokeWidth     float64
	StrokeStyle     string
	Seed            int64
	Points          []Point
	Text            string
	FontSize        float64
	ContainerID     string
	StartBinding    *Binding
	EndBinding      *Binding
	BoundElements   []BoundElement
	GroupIDs        []string
	IsDeleted       bool

	raw map[string]json.RawMessage
}

func NewElement(elemType string, x, y float64, strokeColor string) Element {
	if strokeColor == "" {
		strokeColor = DefaultInk
	}
	el := Element{
		ID:              newID(),
		Type:            elemType,
		X:               x,
		Y:               y,
		StrokeColor:     strokeColor,
		BackgroundColor: "transparent",
		FillStyle:       "solid",
		StrokeWidth:     2,
		StrokeStyle:     "solid",
		Seed:            randomSeed(),
		GroupIDs:        []string{},
		raw:             map[string]json.RawMessage{},
	}
	if elemType == "text" {
		el.FontSize = DefaultFontSize
	}
	if elemType == "arrow" || elemType == "line" || elemType == "freedraw" {
		el.Points = []Point{{X: 0, Y: 0}}
	}
	return el
}

func (e Element) Clone() Element {
	out := e
	if e.Points != nil {
		out.Points = append([]Point(nil), e.Points...)
	}
	if e.StartBinding != nil {
		b := *e.StartBinding
		out.StartBinding = &b
	}
	if e.EndBinding != nil {
		b := *e.EndBinding
		out.EndBinding = &b
	}
	if e.BoundElements != nil {
		out.BoundElements = append([]BoundElement(nil), e.BoundElements...)
	}
	if e.GroupIDs != nil {
		out.GroupIDs = append([]string(nil), e.GroupIDs...)
	}
	if e.raw != nil {
		out.raw = make(map[string]json.RawMessage, len(e.raw))
		for k, v := range e.raw {
			out.raw[k] = append(json.RawMessage(nil), v...)
		}
	}
	return out
}

func (e Element) IsAttachableShape() bool {
	return e.Type == "rectangle" || e.Type == "ellipse" || e.Type == "diamond"
}

func (e Element) IsLinear() bool {
	return e.Type == "arrow" || e.Type == "line" || e.Type == "freedraw"
}

func (e Element) Roughness() float64 {
	if v, ok := e.rawFloat("roughness"); ok {
		return v
	}
	return 1.0
}

func (e Element) Opacity() float64 {
	if v, ok := e.rawFloat("opacity"); ok {
		return min(max(v/100.0, 0.0), 1.0)
	}
	return 1.0
}

func (e Element) StartArrowhead() string {
	return e.rawString("startArrowhead")
}

func (e Element) EndArrowhead() string {
	if raw, ok := e.raw["endArrowhead"]; ok {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return ""
		}
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
	}
	if e.Type == "arrow" {
		return "arrow"
	}
	return ""
}

func (e Element) rawFloat(key string) (float64, bool) {
	raw, ok := e.raw[key]
	if !ok {
		return 0, false
	}
	var v float64
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, false
	}
	return v, true
}

func (e Element) rawString(key string) string {
	raw, ok := e.raw[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

func (e *Element) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == nil {
		return errors.New("element must be a JSON object")
	}

	var isDeleted bool
	if v, ok := raw["isDeleted"]; ok {
		_ = json.Unmarshal(v, &isDeleted)
	}

	var elemType string
	if v, ok := raw["type"]; ok {
		if err := json.Unmarshal(v, &elemType); err != nil || elemType == "" {
			if !isDeleted {
				return errors.New("element \"type\" must be a non-empty string")
			}
		}
	} else if !isDeleted {
		return errors.New("element missing \"type\"")
	}

	el := Element{
		Type:            elemType,
		StrokeColor:     DefaultInk,
		BackgroundColor: "transparent",
		FillStyle:       "solid",
		StrokeWidth:     2,
		StrokeStyle:     "solid",
		Seed:            1,
		GroupIDs:        []string{},
		IsDeleted:       isDeleted,
		raw:             raw,
	}

	if v, ok := raw["id"]; ok {
		_ = json.Unmarshal(v, &el.ID)
	}
	if el.ID == "" {
		el.ID = newID()
	}
	if v, ok := raw["x"]; ok {
		_ = json.Unmarshal(v, &el.X)
	}
	if v, ok := raw["y"]; ok {
		_ = json.Unmarshal(v, &el.Y)
	}
	if v, ok := raw["width"]; ok {
		_ = json.Unmarshal(v, &el.Width)
	}
	if v, ok := raw["height"]; ok {
		_ = json.Unmarshal(v, &el.Height)
	}
	if v, ok := raw["angle"]; ok {
		_ = json.Unmarshal(v, &el.Angle)
	}
	if v, ok := raw["strokeColor"]; ok {
		var s string
		if json.Unmarshal(v, &s) == nil && s != "" {
			el.StrokeColor = s
		}
	}
	if v, ok := raw["backgroundColor"]; ok {
		var s string
		if json.Unmarshal(v, &s) == nil && s != "" {
			el.BackgroundColor = s
		}
	}
	if v, ok := raw["fillStyle"]; ok {
		var s string
		if json.Unmarshal(v, &s) == nil && s != "" {
			el.FillStyle = s
		}
	}
	if v, ok := raw["strokeWidth"]; ok {
		var w float64
		if json.Unmarshal(v, &w) == nil && w > 0 {
			el.StrokeWidth = w
		}
	}
	if v, ok := raw["strokeStyle"]; ok {
		var s string
		if json.Unmarshal(v, &s) == nil && s != "" {
			el.StrokeStyle = s
		}
	}
	if v, ok := raw["seed"]; ok {
		var s int64
		if json.Unmarshal(v, &s) == nil && s != 0 {
			el.Seed = s
		}
	}
	if v, ok := raw["points"]; ok && !isJSONNull(v) {
		var pts []Point
		if err := json.Unmarshal(v, &pts); err != nil && !isDeleted {
			return fmt.Errorf("element %s invalid points: %w", el.ID, err)
		}
		el.Points = pts
	}
	if v, ok := raw["text"]; ok && !isJSONNull(v) {
		_ = json.Unmarshal(v, &el.Text)
	}
	if v, ok := raw["fontSize"]; ok && !isJSONNull(v) {
		_ = json.Unmarshal(v, &el.FontSize)
	}
	if el.Type == "text" && el.FontSize <= 0 {
		el.FontSize = DefaultFontSize
	}
	if v, ok := raw["containerId"]; ok && !isJSONNull(v) {
		_ = json.Unmarshal(v, &el.ContainerID)
	}
	if v, ok := raw["startBinding"]; ok && !isJSONNull(v) {
		var b Binding
		if json.Unmarshal(v, &b) == nil && b.ElementID != "" {
			el.StartBinding = &b
		}
	}
	if v, ok := raw["endBinding"]; ok && !isJSONNull(v) {
		var b Binding
		if json.Unmarshal(v, &b) == nil && b.ElementID != "" {
			el.EndBinding = &b
		}
	}
	if v, ok := raw["boundElements"]; ok && !isJSONNull(v) {
		_ = json.Unmarshal(v, &el.BoundElements)
	}
	if v, ok := raw["groupIds"]; ok && !isJSONNull(v) {
		var g []string
		if json.Unmarshal(v, &g) == nil && g != nil {
			el.GroupIDs = g
		}
	}

	*e = el
	return nil
}

func (e Element) MarshalJSON() ([]byte, error) {
	out := make(map[string]json.RawMessage, len(e.raw)+24)
	for k, v := range e.raw {
		out[k] = v
	}

	setDefault := func(k string, v any) {
		if _, exists := out[k]; !exists {
			b, _ := json.Marshal(v)
			out[k] = b
		}
	}
	set := func(k string, v any) {
		b, _ := json.Marshal(v)
		out[k] = b
	}

	seed := e.Seed
	if seed == 0 {
		seed = 1
	}
	id := e.ID
	if id == "" {
		id = newID()
	}
	strokeColor := e.StrokeColor
	if strokeColor == "" {
		strokeColor = DefaultInk
	}
	bgColor := e.BackgroundColor
	if bgColor == "" {
		bgColor = "transparent"
	}
	fillStyle := e.FillStyle
	if fillStyle == "" {
		fillStyle = "solid"
	}
	strokeWidth := e.StrokeWidth
	if strokeWidth <= 0 {
		strokeWidth = 2
	}
	strokeStyle := e.StrokeStyle
	if strokeStyle == "" {
		strokeStyle = "solid"
	}
	groups := e.GroupIDs
	if groups == nil {
		groups = []string{}
	}

	setDefault("roughness", 1)
	setDefault("opacity", 100)
	setDefault("frameId", nil)
	setDefault("roundness", nil)
	setDefault("version", 1)
	setDefault("versionNonce", randomSeed())
	setDefault("updated", time.Now().UnixMilli())
	setDefault("link", nil)
	setDefault("locked", false)

	width, height := e.Width, e.Height
	if e.IsLinear() && len(e.Points) > 0 {
		ext := pointsExtent(e.Points)
		width = ext.Width()
		height = ext.Height()
	} else if e.Type == "text" && (width <= 0 || height <= 0) {
		fontSize := e.FontSize
		if fontSize <= 0 {
			fontSize = DefaultFontSize
		}
		width, height = MeasureText(e.Text, fontSize)
	}

	set("id", id)
	set("type", e.Type)
	set("x", e.X)
	set("y", e.Y)
	set("width", width)
	set("height", height)
	set("angle", e.Angle)
	set("strokeColor", strokeColor)
	set("backgroundColor", bgColor)
	set("fillStyle", fillStyle)
	set("strokeWidth", strokeWidth)
	set("strokeStyle", strokeStyle)
	set("seed", seed)
	set("groupIds", groups)
	set("isDeleted", e.IsDeleted)

	if len(e.BoundElements) > 0 {
		set("boundElements", e.BoundElements)
	} else {
		set("boundElements", nil)
	}

	if e.IsLinear() || len(e.Points) > 0 {
		pts := e.Points
		if pts == nil {
			pts = []Point{}
		}
		set("points", pts)
	}
	if e.Type == "arrow" || e.Type == "line" {
		setDefault("lastCommittedPoint", nil)
		setDefault("startArrowhead", nil)
		if e.Type == "arrow" {
			setDefault("endArrowhead", "arrow")
		} else {
			setDefault("endArrowhead", nil)
		}
		set("startBinding", e.StartBinding)
		set("endBinding", e.EndBinding)
	} else {
		if e.StartBinding != nil {
			set("startBinding", e.StartBinding)
		}
		if e.EndBinding != nil {
			set("endBinding", e.EndBinding)
		}
	}
	if e.Type == "freedraw" {
		setDefault("pressures", []float64{})
		setDefault("simulatePressure", true)
	}
	if e.Type == "text" {
		fontSize := e.FontSize
		if fontSize <= 0 {
			fontSize = DefaultFontSize
		}
		set("text", e.Text)
		set("originalText", e.Text)
		set("fontSize", fontSize)
		if e.ContainerID != "" {
			set("containerId", e.ContainerID)
			setDefault("textAlign", "center")
			setDefault("verticalAlign", "middle")
		} else {
			set("containerId", nil)
			setDefault("textAlign", "left")
			setDefault("verticalAlign", "top")
		}
		setDefault("fontFamily", 1)
		setDefault("lineHeight", LineLeading)
		setDefault("autoResize", true)
	} else if e.ContainerID != "" {
		set("containerId", e.ContainerID)
	}

	return json.Marshal(out)
}

func (e Element) Frame() Rect {
	if e.IsLinear() {
		if len(e.Points) == 0 {
			return Rect{X0: e.X, Y0: e.Y, X1: e.X, Y1: e.Y}
		}
		ext := pointsExtent(e.Points)
		return Rect{
			X0: e.X + ext.X0,
			Y0: e.Y + ext.Y0,
			X1: e.X + ext.X1,
			Y1: e.Y + ext.Y1,
		}
	}
	if e.Type == "text" {
		w, h := e.Width, e.Height
		if w <= 0 || h <= 0 {
			fs := e.FontSize
			if fs <= 0 {
				fs = DefaultFontSize
			}
			w, h = MeasureText(e.Text, fs)
		}
		return RectAround(Point{X: e.X, Y: e.Y}, Point{X: e.X + w, Y: e.Y + h})
	}
	return RectAround(Point{X: e.X, Y: e.Y}, Point{X: e.X + e.Width, Y: e.Y + e.Height})
}

func (e Element) Center() Point {
	return e.Frame().Center()
}

func (e Element) Bounds() Rect {
	f := e.Frame()
	if e.Angle == 0 {
		return f
	}
	c := f.Center()
	corners := [4]Point{
		Point{X: f.X0, Y: f.Y0}.Rotate(c, e.Angle),
		Point{X: f.X1, Y: f.Y0}.Rotate(c, e.Angle),
		Point{X: f.X1, Y: f.Y1}.Rotate(c, e.Angle),
		Point{X: f.X0, Y: f.Y1}.Rotate(c, e.Angle),
	}
	return pointsExtent(corners[:])
}

func (e Element) LocalPolygon() []Point {
	f := e.Frame()
	w, h := f.Width(), f.Height()
	switch e.Type {
	case "diamond":
		return []Point{
			{X: f.X0 + w/2, Y: f.Y0},
			{X: f.X1, Y: f.Y0 + h/2},
			{X: f.X0 + w/2, Y: f.Y1},
			{X: f.X0, Y: f.Y0 + h/2},
			{X: f.X0 + w/2, Y: f.Y0},
		}
	case "ellipse":
		const steps = 40
		rx, ry := w/2, h/2
		cx, cy := f.X0+rx, f.Y0+ry
		pts := make([]Point, steps+1)
		for i := 0; i <= steps; i++ {
			a := float64(i) / steps * 2 * math.Pi
			pts[i] = Point{X: cx + rx*math.Cos(a), Y: cy + ry*math.Sin(a)}
		}
		return pts
	default:
		return []Point{
			{X: f.X0, Y: f.Y0},
			{X: f.X1, Y: f.Y0},
			{X: f.X1, Y: f.Y1},
			{X: f.X0, Y: f.Y1},
			{X: f.X0, Y: f.Y0},
		}
	}
}

func (e Element) WorldPolygon() []Point {
	poly := e.LocalPolygon()
	if e.Angle == 0 {
		return poly
	}
	c := e.Center()
	for i := range poly {
		poly[i] = poly[i].Rotate(c, e.Angle)
	}
	return poly
}

func (e Element) WorldPoints() []Point {
	pts := make([]Point, len(e.Points))
	c := e.Center()
	for i, p := range e.Points {
		wp := Point{X: e.X + p.X, Y: e.Y + p.Y}
		if e.Angle != 0 {
			wp = wp.Rotate(c, e.Angle)
		}
		pts[i] = wp
	}
	return pts
}

func (e *Element) SetWorldPoints(world []Point) {
	if len(world) == 0 {
		return
	}
	first := world[0]
	e.X = first.X
	e.Y = first.Y
	e.Points = make([]Point, len(world))
	for i, p := range world {
		e.Points[i] = p.Sub(first)
	}
	ext := pointsExtent(e.Points)
	e.Width = ext.Width()
	e.Height = ext.Height()
	e.Angle = 0
}

func (e Element) Hit(p Point, slack float64) bool {
	if e.IsDeleted {
		return false
	}
	local := p.Rotate(e.Center(), -e.Angle)
	if e.IsLinear() {
		if len(e.Points) == 0 {
			return local.Distance(Point{X: e.X, Y: e.Y}) <= slack
		}
		if len(e.Points) == 1 {
			only := Point{X: e.X + e.Points[0].X, Y: e.Y + e.Points[0].Y}
			return local.Distance(only) <= slack
		}
		for i := 0; i+1 < len(e.Points); i++ {
			a := Point{X: e.X + e.Points[i].X, Y: e.Y + e.Points[i].Y}
			b := Point{X: e.X + e.Points[i+1].X, Y: e.Y + e.Points[i+1].Y}
			if DistanceToSegment(local, a, b) <= slack {
				return true
			}
		}
		return false
	}

	switch e.Type {
	case "diamond", "ellipse":
		poly := e.LocalPolygon()
		if pointInPolygon(local, poly) {
			return true
		}
		for i := 0; i+1 < len(poly); i++ {
			if DistanceToSegment(local, poly[i], poly[i+1]) <= slack {
				return true
			}
		}
		return false
	default:
		return e.Frame().Grow(slack).ContainsPoint(local)
	}
}

func (e Element) EdgePointToward(from Point, gap float64) Point {
	to := e.Center()
	if from.Distance(to) < 1e-9 {
		f := e.Bounds()
		return Point{X: f.X1 + gap, Y: to.Y}
	}
	poly := e.WorldPolygon()
	var best Point
	bestDist := math.MaxFloat64
	found := false
	for i := 0; i+1 < len(poly); i++ {
		if hit, ok := segmentIntersection(from, to, poly[i], poly[i+1]); ok {
			d := from.Distance(hit)
			if d < bestDist {
				bestDist = d
				best = hit
				found = true
			}
		}
	}
	if !found {
		return to
	}
	dir := from.Sub(to)
	dirLen := math.Hypot(dir.X, dir.Y)
	if dirLen < 1e-9 {
		return best
	}
	return Point{
		X: best.X + dir.X/dirLen*gap,
		Y: best.Y + dir.Y/dirLen*gap,
	}
}

func (e *Element) Stretch(from, to Rect) {
	origin := from.MapPoint(Point{X: e.X, Y: e.Y}, to)
	sx := 1.0
	if from.Width() > 1e-9 {
		sx = to.Width() / from.Width()
	}
	sy := 1.0
	if from.Height() > 1e-9 {
		sy = to.Height() / from.Height()
	}
	e.X = origin.X
	e.Y = origin.Y
	if e.IsLinear() {
		for i := range e.Points {
			e.Points[i].X *= sx
			e.Points[i].Y *= sy
		}
		ext := pointsExtent(e.Points)
		e.Width = ext.Width()
		e.Height = ext.Height()
		return
	}
	if e.Type == "text" {
		fs := e.FontSize
		if fs <= 0 {
			fs = DefaultFontSize
		}
		e.FontSize = max(8.0, fs*sy)
		e.Width, e.Height = MeasureText(e.Text, e.FontSize)
		return
	}
	e.Width = math.Abs(e.Width * sx)
	e.Height = math.Abs(e.Height * sy)
}

type Board struct {
	Elements []Element
	raw      map[string]json.RawMessage
}

func NewBoard() Board {
	return Board{
		Elements: []Element{},
		raw:      map[string]json.RawMessage{},
	}
}

func (b Board) Clone() Board {
	out := Board{
		Elements: make([]Element, len(b.Elements)),
		raw:      make(map[string]json.RawMessage, len(b.raw)),
	}
	for i, e := range b.Elements {
		out.Elements[i] = e.Clone()
	}
	for k, v := range b.raw {
		out.raw[k] = append(json.RawMessage(nil), v...)
	}
	return out
}

func ParseBoard(data []byte) (Board, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return Board{}, ErrEmptyFile
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return Board{}, err
	}
	if raw == nil {
		return Board{}, errors.New("board top-level value must be a JSON object")
	}

	rawType, hasType := raw["type"]
	_, hasElements := raw["elements"]
	if hasType {
		var kind string
		if err := json.Unmarshal(rawType, &kind); err != nil {
			return Board{}, fmt.Errorf("invalid board \"type\": %w", err)
		}
		if kind != "excalidraw" && kind != "excalidraw/clipboard" {
			return Board{}, fmt.Errorf("unsupported board type %q", kind)
		}
	} else if !hasElements {
		return Board{}, errors.New("board JSON has neither \"type\": \"excalidraw\" nor \"elements\"")
	}

	var elements []Element
	if elemBytes, ok := raw["elements"]; ok {
		if isJSONNull(elemBytes) {
			elements = []Element{}
		} else if err := json.Unmarshal(elemBytes, &elements); err != nil {
			return Board{}, fmt.Errorf("invalid \"elements\": %w", err)
		}
	} else {
		elements = []Element{}
	}
	delete(raw, "elements")

	return Board{
		Elements: elements,
		raw:      raw,
	}, nil
}

func LoadBoard(path string) (Board, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return NewBoard(), nil
		}
		return Board{}, err
	}
	board, err := ParseBoard(data)
	if errors.Is(err, ErrEmptyFile) {
		return NewBoard(), nil
	}
	return board, err
}

func (b Board) MarshalJSON() ([]byte, error) {
	out := make(map[string]json.RawMessage, len(b.raw)+6)
	out["type"], _ = json.Marshal("excalidraw")
	out["version"], _ = json.Marshal(2)
	out["source"], _ = json.Marshal("rexboard")
	for k, v := range b.raw {
		out[k] = v
	}
	elems := b.Elements
	if elems == nil {
		elems = []Element{}
	}
	elemBytes, err := json.Marshal(elems)
	if err != nil {
		return nil, err
	}
	out["elements"] = elemBytes
	if _, ok := out["appState"]; !ok {
		out["appState"], _ = json.Marshal(map[string]any{
			"viewBackgroundColor": "#ffffff",
			"gridSize":            nil,
		})
	}
	if _, ok := out["files"]; !ok {
		out["files"] = json.RawMessage(`{}`)
	}
	return json.MarshalIndent(out, "", "  ")
}

func (b Board) Save(path string) error {
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	perm := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}

	staging := filepath.Join(dir, "."+filepath.Base(path)+".rexboard-saving")
	f, err := os.OpenFile(staging, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(staging)
		return err
	}
	if err := f.Chmod(perm); err != nil {
		f.Close()
		_ = os.Remove(staging)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(staging)
		return err
	}
	if err := os.Rename(staging, path); err != nil {
		_ = os.Remove(staging)
		return err
	}
	return nil
}

func BoardsEqual(a, b Board) bool {
	aj, errA := json.Marshal(a)
	bj, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	var ac, bc bytes.Buffer
	if json.Compact(&ac, aj) != nil || json.Compact(&bc, bj) != nil {
		return bytes.Equal(aj, bj)
	}
	return bytes.Equal(ac.Bytes(), bc.Bytes())
}

func (b Board) FindIndex(id string) int {
	for i := range b.Elements {
		if !b.Elements[i].IsDeleted && b.Elements[i].ID == id {
			return i
		}
	}
	return -1
}

func (b Board) LabelIndex(shapeID string) int {
	for i := range b.Elements {
		e := &b.Elements[i]
		if !e.IsDeleted && e.Type == "text" && e.ContainerID == shapeID {
			return i
		}
	}
	return -1
}

func (b Board) ActiveCount() int {
	n := 0
	for i := range b.Elements {
		if !b.Elements[i].IsDeleted {
			n++
		}
	}
	return n
}

func (b Board) Bounds() (Rect, bool) {
	var r Rect
	has := false
	for i := range b.Elements {
		if b.Elements[i].IsDeleted {
			continue
		}
		eb := b.Elements[i].Bounds()
		if !has {
			r = eb
			has = true
		} else {
			r = r.Union(eb)
		}
	}
	return r, has
}

func (b Board) Hit(p Point, slack float64) int {
	for i := len(b.Elements) - 1; i >= 0; i-- {
		if b.Elements[i].IsDeleted {
			continue
		}
		if b.Elements[i].Hit(p, slack) {
			if cid := b.Elements[i].ContainerID; cid != "" {
				if cIdx := b.FindIndex(cid); cIdx >= 0 {
					return cIdx
				}
			}
			return i
		}
	}
	return -1
}

func (b Board) HitAttachableShape(p Point, slack float64, excludeID string) int {
	for i := len(b.Elements) - 1; i >= 0; i-- {
		e := &b.Elements[i]
		if e.IsDeleted || e.ID == excludeID || !e.IsAttachableShape() {
			continue
		}
		if e.Hit(p, slack) {
			return i
		}
	}
	return -1
}

func (b *Board) AttachArrowEnds(arrowIdx int, slack float64) {
	if arrowIdx < 0 || arrowIdx >= len(b.Elements) {
		return
	}
	el := &b.Elements[arrowIdx]
	if el.Type != "arrow" && el.Type != "line" {
		return
	}
	world := el.WorldPoints()
	if len(world) < 2 {
		return
	}

	el.StartBinding = nil
	el.EndBinding = nil
	if sIdx := b.HitAttachableShape(world[0], slack, el.ID); sIdx >= 0 {
		el.StartBinding = &Binding{
			ElementID: b.Elements[sIdx].ID,
			Focus:     0,
			Gap:       DefaultBindGap,
		}
	}
	if eIdx := b.HitAttachableShape(world[len(world)-1], slack, el.ID); eIdx >= 0 {
		if el.StartBinding == nil || el.StartBinding.ElementID != b.Elements[eIdx].ID {
			el.EndBinding = &Binding{
				ElementID: b.Elements[eIdx].ID,
				Focus:     0,
				Gap:       DefaultBindGap,
			}
		}
	}
	b.snapArrowToBindings(arrowIdx)
	b.Relink()
}

func (b *Board) snapArrowToBindings(arrowIdx int) {
	el := &b.Elements[arrowIdx]
	world := el.WorldPoints()
	if len(world) < 2 {
		return
	}
	var startShape, endShape *Element
	if el.StartBinding != nil {
		if idx := b.FindIndex(el.StartBinding.ElementID); idx >= 0 {
			startShape = &b.Elements[idx]
		}
	}
	if el.EndBinding != nil {
		if idx := b.FindIndex(el.EndBinding.ElementID); idx >= 0 {
			endShape = &b.Elements[idx]
		}
	}
	if startShape != nil {
		target := world[1]
		if len(world) == 2 && endShape != nil {
			target = endShape.Center()
		}
		gap := el.StartBinding.Gap
		if gap <= 0 {
			gap = DefaultBindGap
		}
		world[0] = startShape.EdgePointToward(target, gap)
	}
	if endShape != nil {
		target := world[len(world)-2]
		if len(world) == 2 && startShape != nil {
			target = startShape.Center()
		}
		gap := el.EndBinding.Gap
		if gap <= 0 {
			gap = DefaultBindGap
		}
		world[len(world)-1] = endShape.EdgePointToward(target, gap)
	}
	el.SetWorldPoints(world)
}

func (b *Board) FollowBoundArrows(movedShapeIDs map[string]bool) {
	for i := range b.Elements {
		el := &b.Elements[i]
		if el.IsDeleted || (el.Type != "arrow" && el.Type != "line") {
			continue
		}
		startMoved := el.StartBinding != nil && movedShapeIDs[el.StartBinding.ElementID]
		endMoved := el.EndBinding != nil && movedShapeIDs[el.EndBinding.ElementID]
		if !startMoved && !endMoved {
			continue
		}
		// If both the arrow itself and every bound shape moved together, simple translation already kept it aligned unless only one end moved.
		if movedShapeIDs[el.ID] {
			bothBoundAndMoved := (el.StartBinding == nil || startMoved) && (el.EndBinding == nil || endMoved)
			if bothBoundAndMoved {
				continue
			}
		}
		b.snapArrowToBindings(i)
	}
}

func (b *Board) RecenterLabel(shapeID string) {
	sIdx := b.FindIndex(shapeID)
	lIdx := b.LabelIndex(shapeID)
	if sIdx < 0 || lIdx < 0 {
		return
	}
	shape := &b.Elements[sIdx]
	label := &b.Elements[lIdx]
	fs := label.FontSize
	if fs <= 0 {
		fs = DefaultFontSize
		label.FontSize = fs
	}
	w, h := MeasureText(label.Text, fs)
	label.Width = w
	label.Height = h
	c := shape.Center()
	label.X = c.X - w/2
	label.Y = c.Y - h/2
	label.Angle = shape.Angle
}

func (b *Board) Relink() {
	active := make(map[string]bool, len(b.Elements))
	for i := range b.Elements {
		if !b.Elements[i].IsDeleted {
			active[b.Elements[i].ID] = true
		}
	}

	boundByTarget := make(map[string][]BoundElement)
	addBound := func(targetID string, be BoundElement) {
		list := boundByTarget[targetID]
		for _, existing := range list {
			if existing.ID == be.ID {
				return
			}
		}
		boundByTarget[targetID] = append(list, be)
	}

	for i := range b.Elements {
		el := &b.Elements[i]
		if el.IsDeleted {
			continue
		}
		if el.StartBinding != nil {
			if active[el.StartBinding.ElementID] {
				addBound(el.StartBinding.ElementID, BoundElement{ID: el.ID, Type: el.Type})
			} else {
				el.StartBinding = nil
			}
		}
		if el.EndBinding != nil {
			if active[el.EndBinding.ElementID] {
				addBound(el.EndBinding.ElementID, BoundElement{ID: el.ID, Type: el.Type})
			} else {
				el.EndBinding = nil
			}
		}
		if el.ContainerID != "" {
			if active[el.ContainerID] {
				addBound(el.ContainerID, BoundElement{ID: el.ID, Type: "text"})
			} else {
				el.ContainerID = ""
			}
		}
	}

	for i := range b.Elements {
		el := &b.Elements[i]
		if el.IsDeleted {
			continue
		}
		el.BoundElements = boundByTarget[el.ID]
	}
}

func (e Element) Describe(board Board) string {
	b := e.Bounds()
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s %s at (%.0f, %.0f) %.0fx%.0f", e.Type, e.ID, b.X0, b.Y0, b.Width(), b.Height())
	if e.StrokeColor != "" && e.StrokeColor != DefaultInk {
		fmt.Fprintf(&sb, " stroke=%s", e.StrokeColor)
	}
	if e.BackgroundColor != "" && e.BackgroundColor != "transparent" {
		fmt.Fprintf(&sb, " fill=%s(%s)", e.BackgroundColor, e.FillStyle)
	}
	if e.Type == "text" {
		fmt.Fprintf(&sb, " text=%q", e.Text)
	} else if lIdx := board.LabelIndex(e.ID); lIdx >= 0 {
		fmt.Fprintf(&sb, " label=%q", board.Elements[lIdx].Text)
	}
	if e.StartBinding != nil {
		fmt.Fprintf(&sb, " from=%s", e.StartBinding.ElementID)
	}
	if e.EndBinding != nil {
		fmt.Fprintf(&sb, " to=%s", e.EndBinding.ElementID)
	}
	return sb.String()
}

func DistanceToSegment(p, a, b Point) float64 {
	dx, dy := b.X-a.X, b.Y-a.Y
	lenSq := dx*dx + dy*dy
	if lenSq == 0 {
		return p.Distance(a)
	}
	t := ((p.X-a.X)*dx + (p.Y-a.Y)*dy) / lenSq
	t = min(max(t, 0.0), 1.0)
	return p.Distance(Point{X: a.X + t*dx, Y: a.Y + t*dy})
}

func segmentIntersection(a, b, c, d Point) (Point, bool) {
	r := b.Sub(a)
	s := d.Sub(c)
	denom := r.X*s.Y - r.Y*s.X
	if math.Abs(denom) < 1e-9 {
		return Point{}, false
	}
	ac := c.Sub(a)
	t := (ac.X*s.Y - ac.Y*s.X) / denom
	u := (ac.X*r.Y - ac.Y*r.X) / denom
	if t >= 0 && t <= 1 && u >= 0 && u <= 1 {
		return Point{X: a.X + t*r.X, Y: a.Y + t*r.Y}, true
	}
	return Point{}, false
}

func pointInPolygon(p Point, poly []Point) bool {
	if len(poly) < 3 {
		return false
	}
	inside := false
	j := len(poly) - 1
	for i := 0; i < len(poly); i++ {
		a, b := poly[i], poly[j]
		if (a.Y > p.Y) != (b.Y > p.Y) && p.X < (b.X-a.X)*(p.Y-a.Y)/(b.Y-a.Y)+a.X {
			inside = !inside
		}
		j = i
	}
	return inside
}

func pointsExtent(pts []Point) Rect {
	if len(pts) == 0 {
		return Rect{}
	}
	r := Rect{X0: pts[0].X, Y0: pts[0].Y, X1: pts[0].X, Y1: pts[0].Y}
	for _, p := range pts[1:] {
		r.X0 = min(r.X0, p.X)
		r.Y0 = min(r.Y0, p.Y)
		r.X1 = max(r.X1, p.X)
		r.Y1 = max(r.Y1, p.Y)
	}
	return r
}

func isJSONNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func randomSeed() int64 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	v := int64(binary.LittleEndian.Uint32(b[:]) & 0x7fffffff)
	if v == 0 {
		return 1
	}
	return v
}

var (
	parsedGoFontOnce sync.Once
	parsedGoFont     *opentype.Font
	fontFaceMu       sync.Mutex
	fontFaceCache    = map[int]font.Face{}
)

func getFontFace(pxSize float64) font.Face {
	sz := max(6, min(256, int(math.Round(pxSize))))
	fontFaceMu.Lock()
	defer fontFaceMu.Unlock()
	if face, ok := fontFaceCache[sz]; ok {
		return face
	}
	parsedGoFontOnce.Do(func() {
		parsedGoFont, _ = opentype.Parse(goregular.TTF)
	})
	if parsedGoFont == nil {
		return nil
	}
	face, err := opentype.NewFace(parsedGoFont, &opentype.FaceOptions{
		Size:    float64(sz),
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		return nil
	}
	fontFaceCache[sz] = face
	return face
}

func MeasureText(text string, fontSize float64) (float64, float64) {
	if fontSize <= 0 {
		fontSize = DefaultFontSize
	}
	lines := strings.Split(text, "\n")
	if len(lines) == 0 {
		lines = []string{""}
	}
	fontFaceMu.Lock()
	defer fontFaceMu.Unlock()

	parsedGoFontOnce.Do(func() {
		parsedGoFont, _ = opentype.Parse(goregular.TTF)
	})
	sz := max(6, min(256, int(math.Round(fontSize))))
	face, ok := fontFaceCache[sz]
	if !ok && parsedGoFont != nil {
		if f, err := opentype.NewFace(parsedGoFont, &opentype.FaceOptions{
			Size:    float64(sz),
			DPI:     72,
			Hinting: font.HintingFull,
		}); err == nil {
			face = f
			fontFaceCache[sz] = f
		}
	}

	scale := fontSize / float64(sz)
	maxWidth := 0.0
	for _, line := range lines {
		var w float64
		if face != nil {
			adv := font.MeasureString(face, line)
			w = float64(adv) / 64.0 * scale
		} else {
			w = float64(len([]rune(line))) * fontSize * 0.6
		}
		if w > maxWidth {
			maxWidth = w
		}
	}
	if maxWidth < fontSize*0.5 {
		maxWidth = fontSize * 0.5
	}
	height := float64(len(lines)) * fontSize * LineLeading
	return maxWidth, height
}
