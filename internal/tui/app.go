package tui

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/caelaxie/rexboard/internal/agent"
	"github.com/caelaxie/rexboard/internal/board"
	"github.com/caelaxie/rexboard/internal/render"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/ultraviolet/screen"
)

const MaxUndoHistory = 200

type Tool int

const (
	ToolSelect Tool = iota
	ToolHand
	ToolRect
	ToolEllipse
	ToolDiamond
	ToolArrow
	ToolLine
	ToolPen
	ToolText
	ToolEraser
)

func (t Tool) Name() string {
	switch t {
	case ToolSelect:
		return "select"
	case ToolHand:
		return "hand"
	case ToolRect:
		return "rect"
	case ToolEllipse:
		return "ellipse"
	case ToolDiamond:
		return "diamond"
	case ToolArrow:
		return "arrow"
	case ToolLine:
		return "line"
	case ToolPen:
		return "pen"
	case ToolText:
		return "text"
	case ToolEraser:
		return "eraser"
	default:
		return "select"
	}
}

type Mode interface {
	isMode()
}

type ModeNormal struct{}

func (ModeNormal) isMode() {}

type ModeTyping struct {
	TargetID     string
	IsContainer  bool
	OriginalText string
	IsNew        bool
	PreBoard     board.Board
	Buffer       string
}

func (ModeTyping) isMode() {}

type ModeAsking struct {
	Buffer string
}

func (ModeAsking) isMode() {}

type ModeHelp struct{}

func (ModeHelp) isMode() {}

type Gesture interface {
	isGesture()
}

type GestureIdle struct{}

func (GestureIdle) isGesture() {}

type GestureDrawing struct {
	ElementID  string
	StartWorld board.Point
	PreBoard   board.Board
}

func (GestureDrawing) isGesture() {}

type GestureMoving struct {
	StartWorld board.Point
	LastWorld  board.Point
	PreBoard   board.Board
	Moved      bool
}

func (GestureMoving) isGesture() {}

type GestureResizing struct {
	ElementID   string
	Handle      render.Handle
	OrigBounds  board.Rect
	OrigElement board.Element
	PreBoard    board.Board
	Changed     bool
}

func (GestureResizing) isGesture() {}

type GestureMarquee struct {
	StartWorld    board.Point
	CurWorld      board.Point
	Additive      bool
	BaseSelection map[string]bool
}

func (GestureMarquee) isGesture() {}

type GesturePanning struct {
	StartPxX float64
	StartPxY float64
	OrigView render.View
}

func (GesturePanning) isGesture() {}

type GestureErasing struct {
	PreBoard   board.Board
	DeletedAny bool
}

func (GestureErasing) isGesture() {}

type App struct {
	FilePath    string
	AgentBlock  string
	Board       board.Board
	Tool        Tool
	Mode        Mode
	Gesture     Gesture
	View        render.View
	Theme       render.Theme
	ActiveColor string
	ActiveFill  string
	Selected    map[string]bool
	UndoStack   []board.Board
	RedoStack   []board.Board
	Status      string
	Quit        bool

	Cols  int
	Rows  int
	CellW int
	CellH int

	hasDiskStamp bool
	lastModTime  time.Time
	lastFileSize int64

	lastClickTime time.Time
	lastClickX    int
	lastClickY    int

	NowFn     func() time.Time
	DeliverFn func(prompt string, forceBlock string) agent.DeliveryResult
}

func NewApp(absPath string, b board.Board, agentBlock string) *App {
	app := &App{
		FilePath:    absPath,
		AgentBlock:  agentBlock,
		Board:       b,
		Tool:        ToolSelect,
		Mode:        ModeNormal{},
		Gesture:     GestureIdle{},
		View:        render.DefaultView(),
		Theme:       render.LightTheme(),
		ActiveColor: render.PaletteColors[0],
		ActiveFill:  "",
		Selected:    map[string]bool{},
		Cols:        80,
		Rows:        24,
		CellW:       8,
		CellH:       16,
		NowFn:       time.Now,
		DeliverFn:   agent.Deliver,
	}
	app.recordDiskStamp()
	return app
}

func (a *App) CanvasPixelSize() (int, int) {
	cols := max(1, a.Cols)
	canvasRows := max(1, a.Rows-1)
	cw := max(4, a.CellW)
	ch := max(8, a.CellH)
	return cols * cw, canvasRows * ch
}

func (a *App) CellToCanvasPx(x, y int) (float64, float64) {
	cw := float64(max(4, a.CellW))
	ch := float64(max(8, a.CellH))
	return (float64(x) + 0.5) * cw, (float64(y) + 0.5) * ch
}

func (a *App) CellToWorld(x, y int) board.Point {
	px, py := a.CellToCanvasPx(x, y)
	return a.View.ToWorld(px, py)
}

func (a *App) SingleSelectedID() string {
	if len(a.Selected) != 1 {
		return ""
	}
	for id := range a.Selected {
		if a.Board.FindIndex(id) >= 0 {
			return id
		}
	}
	return ""
}

func (a *App) SelectedIDList() []string {
	if len(a.Selected) == 0 {
		return nil
	}
	out := make([]string, 0, len(a.Selected))
	for id := range a.Selected {
		if a.Board.FindIndex(id) >= 0 {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func (a *App) BuildOverlay() render.Overlay {
	ov := render.Overlay{
		Selected:         a.Selected,
		SingleSelectedID: a.SingleSelectedID(),
	}
	if mq, ok := a.Gesture.(GestureMarquee); ok {
		r := board.RectAround(mq.StartWorld, mq.CurWorld)
		ov.Marquee = &r
	}
	if mt, ok := a.Mode.(ModeTyping); ok {
		ov.TypingTargetID = mt.TargetID
		ov.TypingBuffer = mt.Buffer
	}
	if _, ok := a.Mode.(ModeHelp); ok {
		ov.ShowHelp = true
	}
	return ov
}

func (a *App) IsBusyForReload() bool {
	if _, idle := a.Gesture.(GestureIdle); !idle {
		return true
	}
	if _, typing := a.Mode.(ModeTyping); typing {
		return true
	}
	return false
}

func (a *App) recordDiskStamp() {
	info, err := os.Stat(a.FilePath)
	if err != nil {
		a.hasDiskStamp = false
		return
	}
	a.hasDiskStamp = true
	a.lastModTime = info.ModTime()
	a.lastFileSize = info.Size()
}

func (a *App) saveToDisk() {
	if a.FilePath == "" {
		return
	}
	if err := a.Board.Save(a.FilePath); err != nil {
		a.Status = fmt.Sprintf("Save failed: %v", err)
		return
	}
	a.recordDiskStamp()
}

func (a *App) CheckDiskSync() bool {
	if a.FilePath == "" || a.IsBusyForReload() {
		return false
	}
	info, err := os.Stat(a.FilePath)
	if err != nil {
		return false
	}
	if a.hasDiskStamp && info.ModTime().Equal(a.lastModTime) && info.Size() == a.lastFileSize {
		return false
	}
	// Empty file is still being written; leave stamp untouched so next tick re-reads.
	if info.Size() == 0 {
		return false
	}

	data, err := os.ReadFile(a.FilePath)
	if err != nil {
		return false
	}
	parsed, err := board.Parse(data)
	if errors.Is(err, board.ErrEmptyFile) {
		return false
	}
	a.hasDiskStamp = true
	a.lastModTime = info.ModTime()
	a.lastFileSize = info.Size()

	if err != nil {
		a.Status = fmt.Sprintf("Invalid board JSON on disk (kept current board): %v", err)
		return true
	}
	if board.Equal(a.Board, parsed) {
		return false
	}

	a.pushUndo(a.Board.Clone())
	a.RedoStack = nil
	a.Board = parsed
	a.pruneSelection()
	a.Status = "Board changed on disk. u undoes it."
	return true
}

func (a *App) pushUndo(snapshot board.Board) {
	a.UndoStack = append(a.UndoStack, snapshot)
	if len(a.UndoStack) > MaxUndoHistory {
		a.UndoStack = append([]board.Board(nil), a.UndoStack[len(a.UndoStack)-MaxUndoHistory:]...)
	}
}

func (a *App) pruneSelection() {
	for id := range a.Selected {
		if a.Board.FindIndex(id) < 0 {
			delete(a.Selected, id)
		}
	}
}

func (a *App) Undo() bool {
	if len(a.UndoStack) == 0 {
		a.Status = "Nothing to undo."
		return true
	}
	prev := a.UndoStack[len(a.UndoStack)-1]
	a.UndoStack = a.UndoStack[:len(a.UndoStack)-1]
	a.RedoStack = append(a.RedoStack, a.Board.Clone())
	if len(a.RedoStack) > MaxUndoHistory {
		a.RedoStack = a.RedoStack[len(a.RedoStack)-MaxUndoHistory:]
	}
	a.Board = prev
	a.pruneSelection()
	a.Status = "Undid change."
	a.saveToDisk()
	return true
}

func (a *App) Redo() bool {
	if len(a.RedoStack) == 0 {
		a.Status = "Nothing to redo."
		return true
	}
	next := a.RedoStack[len(a.RedoStack)-1]
	a.RedoStack = a.RedoStack[:len(a.RedoStack)-1]
	a.pushUndo(a.Board.Clone())
	a.Board = next
	a.pruneSelection()
	a.Status = "Redid change."
	a.saveToDisk()
	return true
}

func (a *App) FitView() {
	bounds, ok := a.Board.Bounds()
	if !ok {
		a.View = render.DefaultView()
		return
	}
	cw, ch := a.CanvasPixelSize()
	pad := 48.0
	availW := max(64.0, float64(cw)-pad*2)
	availH := max(64.0, float64(ch)-pad*2)
	bw := max(bounds.Width(), 40.0)
	bh := max(bounds.Height(), 40.0)
	zoom := min(availW/bw, availH/bh)
	zoom = min(max(zoom, 0.1), 4.0)
	cx := (bounds.X0 + bounds.X1) / 2
	cy := (bounds.Y0 + bounds.Y1) / 2
	a.View = render.View{
		X:    cx - float64(cw)/(2*zoom),
		Y:    cy - float64(ch)/(2*zoom),
		Zoom: zoom,
	}
}

func (a *App) HandleEvent(ev uv.Event) (redraw bool, sideOutput string) {
	switch e := ev.(type) {
	case uv.MultiEvent:
		var sides strings.Builder
		for _, sub := range e {
			r, s := a.HandleEvent(sub)
			if r {
				redraw = true
			}
			sides.WriteString(s)
			if a.Quit {
				break
			}
		}
		return redraw, sides.String()

	case uv.BackgroundColorEvent:
		if e.Color == nil {
			return false, ""
		}
		r, g, b, _ := e.Color.RGBA()
		next := render.ThemeFromBackground(uint8(r>>8), uint8(g>>8), uint8(b>>8))
		if next == a.Theme {
			return false, ""
		}
		a.Theme = next
		return true, ""

	case uv.CellSizeEvent:
		if e.Width > 0 && e.Height > 0 && (e.Width != a.CellW || e.Height != a.CellH) {
			a.CellW = e.Width
			a.CellH = e.Height
			return true, ""
		}
		return false, ""

	case uv.WindowSizeEvent:
		if e.Width > 0 && e.Height > 0 && (e.Width != a.Cols || e.Height != a.Rows) {
			a.Cols = e.Width
			a.Rows = e.Height
			return true, ""
		}
		return false, ""

	case uv.PixelSizeEvent:
		if e.Width > 0 && e.Height > 0 && a.Cols > 0 && a.Rows > 0 {
			cw := max(4, e.Width/a.Cols)
			ch := max(8, e.Height/a.Rows)
			if cw != a.CellW || ch != a.CellH {
				a.CellW = cw
				a.CellH = ch
				return true, ""
			}
		}
		return false, ""

	case uv.PasteEvent:
		return a.handlePaste(e.Content)

	case uv.KeyPressEvent:
		return a.handleKey(uv.Key(e))

	case uv.MouseClickEvent:
		return a.handleMouseClick(e.Mouse()), ""

	case uv.MouseMotionEvent:
		m := e.Mouse()
		if m.Button == uv.MouseNone {
			return false, ""
		}
		return a.handleMouseDrag(m), ""

	case uv.MouseReleaseEvent:
		return a.handleMouseRelease(e.Mouse()), ""

	case uv.MouseWheelEvent:
		return a.handleMouseWheel(e.Mouse()), ""
	}
	return false, ""
}

func (a *App) handlePaste(text string) (bool, string) {
	clean := strings.ReplaceAll(text, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")
	switch m := a.Mode.(type) {
	case ModeTyping:
		m.Buffer += clean
		a.Mode = m
		return true, ""
	case ModeAsking:
		flat := strings.ReplaceAll(clean, "\n", " ")
		m.Buffer += flat
		a.Mode = m
		return true, ""
	}
	return false, ""
}

func isEnterKey(k uv.Key) bool {
	return k.Code == uv.KeyEnter || k.Code == uv.KeyKpEnter
}

func isBackspaceOrDeleteKey(k uv.Key) bool {
	return k.Code == uv.KeyBackspace || k.Code == uv.KeyDelete || k.Code == uv.KeyKpDelete || k.MatchString("ctrl+h")
}

func keyText(k uv.Key) string {
	if k.Mod&^(uv.ModShift|uv.ModCapsLock) != 0 {
		return ""
	}
	if k.Text != "" {
		return k.Text
	}
	if k.Code == uv.KeySpace {
		return " "
	}
	if k.ShiftedCode != 0 && unicode.IsPrint(k.ShiftedCode) {
		return string(k.ShiftedCode)
	}
	if k.Code > 0 && k.Code <= unicode.MaxRune && unicode.IsPrint(k.Code) {
		if k.Mod&(uv.ModShift|uv.ModCapsLock) != 0 {
			return string(unicode.ToUpper(k.Code))
		}
		return string(k.Code)
	}
	return ""
}

func (a *App) handleKey(k uv.Key) (bool, string) {
	if k.MatchString("ctrl+c") {
		a.Quit = true
		return false, ""
	}

	switch m := a.Mode.(type) {
	case ModeHelp:
		if k.Code == uv.KeyEscape || isEnterKey(k) {
			a.Mode = ModeNormal{}
			return true, ""
		}
		if txt := keyText(k); txt == "?" || txt == "q" {
			a.Mode = ModeNormal{}
			return true, ""
		}
		return false, ""

	case ModeTyping:
		return a.handleTypingKey(m, k), ""

	case ModeAsking:
		return a.handleAskingKey(m, k)

	case ModeNormal:
		return a.handleNormalKey(k), ""
	}
	return false, ""
}

func (a *App) handleTypingKey(m ModeTyping, k uv.Key) bool {
	if k.MatchString("ctrl+u") {
		m.Buffer = ""
		a.Mode = m
		return true
	}
	switch {
	case k.Code == uv.KeyEscape:
		a.Board = m.PreBoard
		a.pruneSelection()
		a.Mode = ModeNormal{}
		_ = a.CheckDiskSync()
		return true

	case isEnterKey(k):
		if k.Mod&(uv.ModShift|uv.ModAlt) != 0 {
			m.Buffer += "\n"
			a.Mode = m
			return true
		}
		a.commitTyping(m)
		return true

	case isBackspaceOrDeleteKey(k):
		if len(m.Buffer) > 0 {
			_, size := utf8.DecodeLastRuneInString(m.Buffer)
			m.Buffer = m.Buffer[:len(m.Buffer)-size]
			a.Mode = m
			return true
		}
		return false
	}

	if txt := keyText(k); txt != "" {
		m.Buffer += txt
		a.Mode = m
		return true
	}
	return false
}

func (a *App) commitTyping(m ModeTyping) {
	a.Mode = ModeNormal{}
	trimmed := strings.TrimRight(m.Buffer, " \t\n")
	if trimmed == m.OriginalText && !m.IsNew {
		_ = a.CheckDiskSync()
		return
	}

	if m.IsContainer {
		if strings.TrimSpace(trimmed) == "" {
			_ = a.CheckDiskSync()
			return
		}
		a.pushUndo(m.PreBoard)
		a.RedoStack = nil
		shapeIdx := a.Board.FindIndex(m.TargetID)
		if shapeIdx >= 0 {
			shape := a.Board.Elements[shapeIdx]
			if lIdx := a.Board.LabelIndex(shape.ID); lIdx >= 0 {
				a.Board.Elements[lIdx].Text = trimmed
			} else {
				lbl := board.NewElement("text", shape.X, shape.Y, shape.StrokeColor)
				lbl.Text = trimmed
				lbl.ContainerID = shape.ID
				lbl.FontSize = board.DefaultFontSize
				lbl.Width, lbl.Height = board.MeasureText(lbl.Text, lbl.FontSize)
				a.Board.Elements = append(a.Board.Elements, lbl)
			}
			a.Board.RecenterLabel(shape.ID)
			a.Board.Relink()
			a.saveToDisk()
		}
		_ = a.CheckDiskSync()
		return
	}

	idx := a.Board.FindIndex(m.TargetID)
	if idx < 0 {
		_ = a.CheckDiskSync()
		return
	}
	if strings.TrimSpace(trimmed) == "" {
		if m.IsNew {
			a.Board = m.PreBoard
			a.pruneSelection()
			_ = a.CheckDiskSync()
			return
		}
		a.pushUndo(m.PreBoard)
		a.RedoStack = nil
		containerID := a.Board.Elements[idx].ContainerID
		a.Board.Elements = append(a.Board.Elements[:idx], a.Board.Elements[idx+1:]...)
		a.Board.Relink()
		delete(a.Selected, m.TargetID)
		if containerID != "" {
			a.Selected[containerID] = true
		}
		a.saveToDisk()
		_ = a.CheckDiskSync()
		return
	}

	a.pushUndo(m.PreBoard)
	a.RedoStack = nil
	el := &a.Board.Elements[idx]
	el.Text = trimmed
	fs := el.FontSize
	if fs <= 0 {
		fs = board.DefaultFontSize
		el.FontSize = fs
	}
	el.Width, el.Height = board.MeasureText(el.Text, fs)
	if el.ContainerID != "" {
		a.Board.RecenterLabel(el.ContainerID)
	}
	a.Board.Relink()
	a.saveToDisk()
	_ = a.CheckDiskSync()
}

func (a *App) handleAskingKey(m ModeAsking, k uv.Key) (bool, string) {
	if k.MatchString("ctrl+u") {
		m.Buffer = ""
		a.Mode = m
		return true, ""
	}
	switch {
	case k.Code == uv.KeyEscape:
		a.Mode = ModeNormal{}
		a.Status = ""
		return true, ""

	case isEnterKey(k):
		q := strings.TrimSpace(m.Buffer)
		a.Mode = ModeNormal{}
		if q == "" {
			a.Status = ""
			return true, ""
		}
		prompt := agent.BuildPrompt(a.FilePath, a.Board, a.SelectedIDList(), q)
		deliver := a.DeliverFn
		if deliver == nil {
			deliver = agent.Deliver
		}
		res := deliver(prompt, a.AgentBlock)
		a.Status = res.Status
		if res.CopyClipboard {
			return true, OSC52Copy(prompt)
		}
		return true, ""

	case isBackspaceOrDeleteKey(k):
		if len(m.Buffer) > 0 {
			_, size := utf8.DecodeLastRuneInString(m.Buffer)
			m.Buffer = m.Buffer[:len(m.Buffer)-size]
			a.Mode = m
			return true, ""
		}
		return false, ""
	}

	if txt := keyText(k); txt != "" {
		m.Buffer += strings.ReplaceAll(txt, "\n", " ")
		a.Mode = m
		return true, ""
	}
	return false, ""
}

func (a *App) handleNormalKey(k uv.Key) bool {
	if k.MatchString("ctrl+z") {
		return a.Undo()
	}
	if k.MatchString("ctrl+y") {
		return a.Redo()
	}
	if isBackspaceOrDeleteKey(k) {
		return a.deleteSelection()
	}
	if k.Mod&^(uv.ModShift|uv.ModCapsLock) != 0 {
		return false
	}

	switch k.Code {
	case uv.KeyEscape:
		if len(a.Selected) > 0 || a.Tool != ToolSelect || a.Status != "" {
			a.Selected = map[string]bool{}
			a.Tool = ToolSelect
			a.Status = ""
			return true
		}
		return false

	case uv.KeyEnter, uv.KeyKpEnter:
		return a.startEditingSelected()

	case uv.KeyUp, uv.KeyKpUp:
		a.View.Y -= 32.0 / max(a.View.Zoom, 0.1)
		return true
	case uv.KeyDown, uv.KeyKpDown:
		a.View.Y += 32.0 / max(a.View.Zoom, 0.1)
		return true
	case uv.KeyLeft, uv.KeyKpLeft:
		a.View.X -= 32.0 / max(a.View.Zoom, 0.1)
		return true
	case uv.KeyRight, uv.KeyKpRight:
		a.View.X += 32.0 / max(a.View.Zoom, 0.1)
		return true
	}

	txt := keyText(k)
	switch txt {
	case "q":
		a.Quit = true
		return false
	case "?":
		a.Mode = ModeHelp{}
		return true
	case "@":
		a.Mode = ModeAsking{}
		a.Status = ""
		return true
	case "v":
		a.Tool = ToolSelect
		a.Status = ""
		return true
	case "h":
		a.Tool = ToolHand
		a.Status = ""
		return true
	case "r":
		a.Tool = ToolRect
		a.Status = ""
		return true
	case "o":
		a.Tool = ToolEllipse
		a.Status = ""
		return true
	case "d":
		a.Tool = ToolDiamond
		a.Status = ""
		return true
	case "a":
		a.Tool = ToolArrow
		a.Status = ""
		return true
	case "l":
		a.Tool = ToolLine
		a.Status = ""
		return true
	case "p":
		a.Tool = ToolPen
		a.Status = ""
		return true
	case "t":
		a.Tool = ToolText
		a.Status = ""
		return true
	case "e":
		a.Tool = ToolEraser
		a.Status = ""
		return true
	case "1", "2", "3", "4", "5", "6":
		return a.applyColorIndex(int(txt[0] - '1'))
	case "b":
		return a.cycleFill()
	case "u":
		return a.Undo()
	case "U":
		return a.Redo()
	case "f":
		a.FitView()
		a.Status = ""
		return true
	}
	return false
}

func (a *App) applyColorIndex(idx int) bool {
	if idx < 0 || idx >= len(render.PaletteColors) {
		return false
	}
	col := render.PaletteColors[idx]
	a.ActiveColor = col
	a.Status = ""
	if len(a.Selected) == 0 {
		return true
	}

	pre := a.Board.Clone()
	changed := false
	for i := range a.Board.Elements {
		el := &a.Board.Elements[i]
		if el.IsDeleted {
			continue
		}
		if a.Selected[el.ID] || (el.ContainerID != "" && a.Selected[el.ContainerID]) {
			if el.StrokeColor != col {
				el.StrokeColor = col
				changed = true
			}
			fillCol := render.FillColorForStroke(col)
			if el.BackgroundColor != "" && el.BackgroundColor != "transparent" && el.BackgroundColor != fillCol {
				el.BackgroundColor = fillCol
				changed = true
			}
		}
	}
	if changed {
		a.pushUndo(pre)
		a.RedoStack = nil
		a.saveToDisk()
	}
	return true
}

func nextFillMode(cur string) string {
	switch cur {
	case "":
		return "hachure"
	case "hachure":
		return "solid"
	default:
		return ""
	}
}

func (a *App) cycleFill() bool {
	a.Status = ""
	if len(a.Selected) == 0 {
		a.ActiveFill = nextFillMode(a.ActiveFill)
		return true
	}

	pre := a.Board.Clone()
	changed := false
	var targetMode string
	modeChosen := false
	for i := range a.Board.Elements {
		el := &a.Board.Elements[i]
		if el.IsDeleted || !a.Selected[el.ID] || !el.IsAttachableShape() {
			continue
		}
		if !modeChosen {
			cur := ""
			if el.BackgroundColor != "" && el.BackgroundColor != "transparent" {
				if el.FillStyle == "solid" {
					cur = "solid"
				} else {
					cur = "hachure"
				}
			}
			targetMode = nextFillMode(cur)
			a.ActiveFill = targetMode
			modeChosen = true
		}
		if targetMode == "" {
			el.BackgroundColor = "transparent"
		} else {
			col := el.StrokeColor
			if col == "" {
				col = a.ActiveColor
			}
			el.BackgroundColor = render.FillColorForStroke(col)
			el.FillStyle = targetMode
		}
		changed = true
	}
	if !modeChosen {
		a.ActiveFill = nextFillMode(a.ActiveFill)
		return true
	}
	if changed {
		a.pushUndo(pre)
		a.RedoStack = nil
		a.saveToDisk()
	}
	return true
}

func (a *App) deleteSelection() bool {
	if len(a.Selected) == 0 {
		return false
	}
	pre := a.Board.Clone()
	drop := make(map[string]bool, len(a.Selected))
	for id := range a.Selected {
		drop[id] = true
	}
	for i := range a.Board.Elements {
		el := &a.Board.Elements[i]
		if !el.IsDeleted && el.ContainerID != "" && drop[el.ContainerID] {
			drop[el.ID] = true
		}
	}

	kept := make([]board.Element, 0, len(a.Board.Elements))
	removed := 0
	for _, el := range a.Board.Elements {
		if !el.IsDeleted && drop[el.ID] {
			removed++
			continue
		}
		kept = append(kept, el)
	}
	if removed == 0 {
		return false
	}
	a.pushUndo(pre)
	a.RedoStack = nil
	a.Board.Elements = kept
	a.Board.Relink()
	a.Selected = map[string]bool{}
	a.Status = ""
	a.saveToDisk()
	return true
}

func (a *App) startEditingSelected() bool {
	id := a.SingleSelectedID()
	if id == "" {
		return false
	}
	idx := a.Board.FindIndex(id)
	if idx < 0 {
		return false
	}
	return a.beginTypingOnElement(idx)
}

func (a *App) beginTypingOnElement(idx int) bool {
	el := a.Board.Elements[idx]
	pre := a.Board.Clone()
	if el.Type == "text" {
		a.Mode = ModeTyping{
			TargetID:     el.ID,
			IsContainer:  false,
			OriginalText: el.Text,
			IsNew:        false,
			PreBoard:     pre,
			Buffer:       el.Text,
		}
		a.Status = ""
		return true
	}
	if el.IsAttachableShape() {
		if lIdx := a.Board.LabelIndex(el.ID); lIdx >= 0 {
			lbl := a.Board.Elements[lIdx]
			a.Mode = ModeTyping{
				TargetID:     lbl.ID,
				IsContainer:  false,
				OriginalText: lbl.Text,
				IsNew:        false,
				PreBoard:     pre,
				Buffer:       lbl.Text,
			}
		} else {
			a.Mode = ModeTyping{
				TargetID:     el.ID,
				IsContainer:  true,
				OriginalText: "",
				IsNew:        true,
				PreBoard:     pre,
				Buffer:       "",
			}
		}
		a.Status = ""
		return true
	}
	return false
}

func (a *App) beginStandaloneTextAt(world board.Point) bool {
	pre := a.Board.Clone()
	txt := board.NewElement("text", world.X, world.Y-board.DefaultFontSize*0.5, a.ActiveColor)
	txt.FontSize = board.DefaultFontSize
	txt.Width, txt.Height = board.MeasureText("", board.DefaultFontSize)
	a.Board.Elements = append(a.Board.Elements, txt)
	a.Selected = map[string]bool{txt.ID: true}
	a.Tool = ToolSelect
	a.Mode = ModeTyping{
		TargetID:     txt.ID,
		IsContainer:  false,
		OriginalText: "",
		IsNew:        true,
		PreBoard:     pre,
		Buffer:       "",
	}
	a.Status = ""
	return true
}

func (a *App) handleMouseClick(m uv.Mouse) bool {
	if _, inHelp := a.Mode.(ModeHelp); inHelp {
		a.Mode = ModeNormal{}
		return true
	}
	if mt, inTyping := a.Mode.(ModeTyping); inTyping {
		a.commitTyping(mt)
	}
	if _, inAsking := a.Mode.(ModeAsking); inAsking {
		return false
	}
	return a.handleMousePress(m)
}

func (a *App) handleMouseWheel(m uv.Mouse) bool {
	if _, ok := a.Mode.(ModeNormal); !ok {
		return false
	}
	px, py := a.CellToCanvasPx(m.X, m.Y)
	if m.Mod&(uv.ModCtrl|uv.ModAlt) != 0 {
		if m.Button != uv.MouseWheelUp && m.Button != uv.MouseWheelDown {
			return false
		}
		worldBefore := a.View.ToWorld(px, py)
		factor := 1.15
		if m.Button == uv.MouseWheelDown {
			factor = 1.0 / 1.15
		}
		newZoom := min(max(a.View.Zoom*factor, 0.1), 8.0)
		a.View.Zoom = newZoom
		a.View.X = worldBefore.X - px/newZoom
		a.View.Y = worldBefore.Y - py/newZoom
		return true
	}

	step := 40.0 / max(a.View.Zoom, 0.1)
	shift := m.Mod.Contains(uv.ModShift)
	switch m.Button {
	case uv.MouseWheelUp:
		if shift {
			a.View.X -= step
		} else {
			a.View.Y -= step
		}
	case uv.MouseWheelDown:
		if shift {
			a.View.X += step
		} else {
			a.View.Y += step
		}
	case uv.MouseWheelLeft:
		a.View.X -= step
	case uv.MouseWheelRight:
		a.View.X += step
	default:
		return false
	}
	return true
}

func (a *App) handleMousePress(m uv.Mouse) bool {
	if m.X < 0 || m.Y < 0 || (a.Rows > 1 && m.Y >= a.Rows-1) {
		return false
	}
	px, py := a.CellToCanvasPx(m.X, m.Y)
	world := a.View.ToWorld(px, py)

	if m.Button == uv.MouseMiddle || (m.Button == uv.MouseLeft && a.Tool == ToolHand) {
		a.Gesture = GesturePanning{
			StartPxX: px,
			StartPxY: py,
			OrigView: a.View,
		}
		return false
	}

	if m.Button != uv.MouseLeft {
		return false
	}

	a.Status = ""
	slack := 8.0 / max(a.View.Zoom, 0.2)
	shift := m.Mod.Contains(uv.ModShift)

	switch a.Tool {
	case ToolSelect:
		now := time.Now()
		if a.NowFn != nil {
			now = a.NowFn()
		}
		isDoubleClick := !a.lastClickTime.IsZero() &&
			now.Sub(a.lastClickTime) <= 400*time.Millisecond &&
			absInt(m.X-a.lastClickX) <= 2 &&
			absInt(m.Y-a.lastClickY) <= 2
		a.lastClickTime = now
		a.lastClickX = m.X
		a.lastClickY = m.Y

		if isDoubleClick {
			a.lastClickTime = time.Time{}
			hitIdx := a.topSelectableHit(world, slack)
			if hitIdx >= 0 {
				if a.beginTypingOnElement(hitIdx) {
					return true
				}
			} else {
				return a.beginStandaloneTextAt(world)
			}
		}

		if singleID := a.SingleSelectedID(); singleID != "" {
			if sIdx := a.Board.FindIndex(singleID); sIdx >= 0 {
				el := a.Board.Elements[sIdx]
				b := el.Bounds()
				handleSlack := 9.0 / max(a.View.Zoom, 0.2)
				for _, h := range render.ResizeHandles(b) {
					if world.Distance(h.Point) <= handleSlack {
						a.Gesture = GestureResizing{
							ElementID:   singleID,
							Handle:      h.Handle,
							OrigBounds:  b,
							OrigElement: el.Clone(),
							PreBoard:    a.Board.Clone(),
						}
						return true
					}
				}
			}
		}

		hitIdx := a.topSelectableHit(world, slack)
		if hitIdx >= 0 {
			hitID := a.Board.Elements[hitIdx].ID
			if shift {
				if a.Selected[hitID] {
					delete(a.Selected, hitID)
				} else {
					a.Selected[hitID] = true
				}
			} else if !a.Selected[hitID] {
				a.Selected = map[string]bool{hitID: true}
			}
			if a.Selected[hitID] {
				a.Gesture = GestureMoving{
					StartWorld: world,
					LastWorld:  world,
					PreBoard:   a.Board.Clone(),
				}
			}
			return true
		}

		base := map[string]bool{}
		if shift {
			for k := range a.Selected {
				base[k] = true
			}
		} else {
			a.Selected = map[string]bool{}
		}
		a.Gesture = GestureMarquee{
			StartWorld:    world,
			CurWorld:      world,
			Additive:      shift,
			BaseSelection: base,
		}
		return true

	case ToolText:
		hitIdx := a.topSelectableHit(world, slack)
		if hitIdx >= 0 {
			el := a.Board.Elements[hitIdx]
			if el.Type == "text" || el.IsAttachableShape() {
				a.Selected = map[string]bool{el.ID: true}
				a.Tool = ToolSelect
				return a.beginTypingOnElement(hitIdx)
			}
		}
		return a.beginStandaloneTextAt(world)

	case ToolEraser:
		g := GestureErasing{PreBoard: a.Board.Clone()}
		changed := a.eraseAt(world, slack, &g)
		a.Gesture = g
		return changed

	case ToolRect, ToolEllipse, ToolDiamond, ToolArrow, ToolLine, ToolPen:
		pre := a.Board.Clone()
		elemType := toolElementType(a.Tool)
		el := board.NewElement(elemType, world.X, world.Y, a.ActiveColor)
		if el.IsAttachableShape() && a.ActiveFill != "" {
			el.BackgroundColor = render.FillColorForStroke(a.ActiveColor)
			el.FillStyle = a.ActiveFill
		}

		a.Board.Elements = append(a.Board.Elements, el)
		a.Selected = map[string]bool{}
		a.Gesture = GestureDrawing{
			ElementID:  el.ID,
			StartWorld: world,
			PreBoard:   pre,
		}
		return true
	}
	return false
}

func (a *App) handleMouseDrag(m uv.Mouse) bool {
	if _, ok := a.Mode.(ModeNormal); !ok {
		return false
	}
	px, py := a.CellToCanvasPx(m.X, m.Y)
	world := a.View.ToWorld(px, py)

	switch g := a.Gesture.(type) {
	case GesturePanning:
		z := max(g.OrigView.Zoom, 0.1)
		a.View.X = g.OrigView.X - (px-g.StartPxX)/z
		a.View.Y = g.OrigView.Y - (py-g.StartPxY)/z
		return true

	case GestureDrawing:
		idx := a.Board.FindIndex(g.ElementID)
		if idx < 0 {
			return false
		}
		el := &a.Board.Elements[idx]
		switch el.Type {
		case "rectangle", "ellipse", "diamond":
			r := board.RectAround(g.StartWorld, world)
			el.X = r.X0
			el.Y = r.Y0
			el.Width = r.Width()
			el.Height = r.Height()
		case "arrow", "line":
			rel := world.Sub(g.StartWorld)
			el.Points = []board.Point{{X: 0, Y: 0}, rel}
			ext := board.PointsExtent(el.Points)
			el.Width = ext.Width()
			el.Height = ext.Height()
		case "freedraw":
			rel := world.Sub(g.StartWorld)
			minStep := 2.0 / max(a.View.Zoom, 0.2)
			if len(el.Points) == 0 || el.Points[len(el.Points)-1].Distance(rel) >= minStep {
				el.Points = append(el.Points, rel)
				ext := board.PointsExtent(el.Points)
				el.Width = ext.Width()
				el.Height = ext.Height()
			}
		}
		return true

	case GestureMoving:
		delta := world.Sub(g.LastWorld)
		if math.Abs(delta.X) < 1e-6 && math.Abs(delta.Y) < 1e-6 {
			return false
		}
		movedShapes := map[string]bool{}
		for i := range a.Board.Elements {
			el := &a.Board.Elements[i]
			if el.IsDeleted || !a.Selected[el.ID] {
				continue
			}
			el.X += delta.X
			el.Y += delta.Y
			if el.IsAttachableShape() {
				movedShapes[el.ID] = true
			}
			if el.Type == "arrow" {
				if el.StartBinding != nil && !a.Selected[el.StartBinding.ElementID] {
					el.StartBinding = nil
				}
				if el.EndBinding != nil && !a.Selected[el.EndBinding.ElementID] {
					el.EndBinding = nil
				}
			}
		}
		for shapeID := range movedShapes {
			a.Board.RecenterLabel(shapeID)
		}
		if len(movedShapes) > 0 {
			for i := range a.Board.Elements {
				el := &a.Board.Elements[i]
				if el.IsDeleted || el.Type != "arrow" || a.Selected[el.ID] || len(el.Points) < 2 {
					continue
				}
				startMoved := el.StartBinding != nil && movedShapes[el.StartBinding.ElementID]
				endMoved := el.EndBinding != nil && movedShapes[el.EndBinding.ElementID]
				if startMoved || endMoved {
					a.Board.SnapArrowToBindings(i)
				}
			}
		}
		g.LastWorld = world
		g.Moved = true
		a.Gesture = g
		return true

	case GestureResizing:
		idx := a.Board.FindIndex(g.ElementID)
		if idx < 0 {
			return false
		}
		nb := resizedRect(g.OrigBounds, g.Handle, world)
		stretched := g.OrigElement.Clone()
		stretched.Stretch(g.OrigBounds, nb)
		a.Board.Elements[idx] = stretched
		if stretched.IsAttachableShape() {
			a.Board.RecenterLabel(stretched.ID)
			a.Board.FollowBoundArrows(map[string]bool{stretched.ID: true})
		}
		g.Changed = true
		a.Gesture = g
		return true

	case GestureMarquee:
		g.CurWorld = world
		a.Gesture = g
		box := board.RectAround(g.StartWorld, world)
		sel := make(map[string]bool, len(g.BaseSelection))
		for k := range g.BaseSelection {
			sel[k] = true
		}
		for i := range a.Board.Elements {
			el := &a.Board.Elements[i]
			if el.IsDeleted || el.ContainerID != "" {
				continue
			}
			if el.Bounds().Intersects(box) {
				sel[el.ID] = true
			}
		}
		a.Selected = sel
		return true

	case GestureErasing:
		slack := 8.0 / max(a.View.Zoom, 0.2)
		changed := a.eraseAt(world, slack, &g)
		a.Gesture = g
		return changed
	}
	return false
}

func (a *App) handleMouseRelease(_ uv.Mouse) bool {
	if _, ok := a.Mode.(ModeNormal); !ok {
		return false
	}
	defer func() {
		a.Gesture = GestureIdle{}
		_ = a.CheckDiskSync()
	}()

	switch g := a.Gesture.(type) {
	case GestureDrawing:
		idx := a.Board.FindIndex(g.ElementID)
		if idx < 0 {
			return true
		}
		el := &a.Board.Elements[idx]
		minWorld := 3.0 / max(a.View.Zoom, 0.2)
		tooSmall := false
		switch el.Type {
		case "rectangle", "ellipse", "diamond":
			tooSmall = el.Width < minWorld && el.Height < minWorld
		case "arrow", "line":
			pts := el.WorldPoints()
			tooSmall = len(pts) < 2 || pts[0].Distance(pts[len(pts)-1]) < minWorld
		}
		if tooSmall {
			a.Board = g.PreBoard
			return true
		}

		a.pushUndo(g.PreBoard)
		a.RedoStack = nil
		if el.Type == "arrow" {
			a.Board.AttachArrowEnds(idx, 16.0/max(a.View.Zoom, 0.2))
		} else {
			a.Board.Relink()
		}
		if el.Type == "freedraw" {
			a.Selected = map[string]bool{}
		} else {
			a.Selected = map[string]bool{el.ID: true}
			a.Tool = ToolSelect
		}
		a.saveToDisk()
		return true

	case GestureMoving:
		if g.Moved {
			a.pushUndo(g.PreBoard)
			a.RedoStack = nil
			for id := range a.Selected {
				if idx := a.Board.FindIndex(id); idx >= 0 && a.Board.Elements[idx].Type == "arrow" {
					a.Board.AttachArrowEnds(idx, 16.0/max(a.View.Zoom, 0.2))
				}
			}
			a.Board.Relink()
			a.saveToDisk()
		}
		return true

	case GestureResizing:
		if g.Changed {
			a.pushUndo(g.PreBoard)
			a.RedoStack = nil
			a.Board.Relink()
			a.saveToDisk()
		}
		return true

	case GestureMarquee:
		return true

	case GesturePanning:
		return true

	case GestureErasing:
		if g.DeletedAny {
			a.pushUndo(g.PreBoard)
			a.RedoStack = nil
			a.Board.Relink()
			a.saveToDisk()
		}
		return true
	}
	return false
}

func (a *App) topSelectableHit(world board.Point, slack float64) int {
	idx := a.Board.Hit(world, slack)
	if idx < 0 {
		return -1
	}
	el := a.Board.Elements[idx]
	if el.ContainerID != "" {
		if cIdx := a.Board.FindIndex(el.ContainerID); cIdx >= 0 {
			return cIdx
		}
	}
	return idx
}

func (a *App) eraseAt(world board.Point, slack float64, g *GestureErasing) bool {
	idx := a.topSelectableHit(world, slack)
	if idx < 0 {
		return false
	}
	targetID := a.Board.Elements[idx].ID
	drop := map[string]bool{targetID: true}
	for i := range a.Board.Elements {
		el := &a.Board.Elements[i]
		if !el.IsDeleted && el.ContainerID == targetID {
			drop[el.ID] = true
		}
	}
	kept := make([]board.Element, 0, len(a.Board.Elements))
	for _, el := range a.Board.Elements {
		if !el.IsDeleted && drop[el.ID] {
			delete(a.Selected, el.ID)
			continue
		}
		kept = append(kept, el)
	}
	a.Board.Elements = kept
	g.DeletedAny = true
	return true
}

func resizedRect(orig board.Rect, h render.Handle, cur board.Point) board.Rect {
	r := orig
	switch h {
	case render.HandleNW:
		r.X0, r.Y0 = cur.X, cur.Y
	case render.HandleN:
		r.Y0 = cur.Y
	case render.HandleNE:
		r.X1, r.Y0 = cur.X, cur.Y
	case render.HandleE:
		r.X1 = cur.X
	case render.HandleSE:
		r.X1, r.Y1 = cur.X, cur.Y
	case render.HandleS:
		r.Y1 = cur.Y
	case render.HandleSW:
		r.X0, r.Y1 = cur.X, cur.Y
	case render.HandleW:
		r.X0 = cur.X
	}
	out := board.RectAround(board.Point{X: r.X0, Y: r.Y0}, board.Point{X: r.X1, Y: r.Y1})
	if out.Width() < 8 {
		out.X1 = out.X0 + 8
	}
	if out.Height() < 8 {
		out.Y1 = out.Y0 + 8
	}
	return out
}

func toolElementType(t Tool) string {
	switch t {
	case ToolRect:
		return "rectangle"
	case ToolEllipse:
		return "ellipse"
	case ToolDiamond:
		return "diamond"
	case ToolArrow:
		return "arrow"
	case ToolLine:
		return "line"
	case ToolPen:
		return "freedraw"
	case ToolText:
		return "text"
	default:
		return "rectangle"
	}
}

func (a *App) StatusLinePlain() string {
	switch m := a.Mode.(type) {
	case ModeAsking:
		return fmt.Sprintf(" @ Ask agent: %s_  (Enter send, Esc cancel)", m.Buffer)
	case ModeTyping:
		preview := strings.ReplaceAll(m.Buffer, "\n", " / ")
		return fmt.Sprintf(" Text: %s_  (Enter save, Shift+Enter newline, Esc cancel)", preview)
	case ModeHelp:
		return " Help open  (Esc or ? closes help)"
	}

	if a.Status != "" {
		return fmt.Sprintf(" [%s] %s", a.Tool.Name(), a.Status)
	}

	fillLabel := "none"
	if a.ActiveFill != "" {
		fillLabel = a.ActiveFill
	}
	zoomPct := int(math.Round(a.View.Zoom * 100))
	selCount := len(a.SelectedIDList())
	if selCount > 0 {
		return fmt.Sprintf(" [%s] %d selected | Enter label | Del delete | 1-6 %s | b fill:%s | @ ask | ? help",
			a.Tool.Name(), selCount, a.ActiveColor, fillLabel)
	}
	return fmt.Sprintf(" [%s] color:%s fill:%s zoom:%d%% | v/h/r/o/d/a/l/p/t/e | @ ask | ? help | %s",
		a.Tool.Name(), a.ActiveColor, fillLabel, zoomPct, filepath.Base(a.FilePath))
}

func (a *App) StatusStyle() uv.Style {
	return uv.Style{Fg: a.Theme.StatusFg, Bg: a.Theme.StatusBg}
}

func (a *App) DrawStatus(scr uv.Screen) {
	bounds := scr.Bounds()
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return
	}
	style := a.StatusStyle()
	statusY := bounds.Max.Y - 1
	bgCell := uv.Cell{Content: " ", Width: 1, Style: style}
	screen.FillArea(scr, &bgCell, uv.Rect(bounds.Min.X, statusY, bounds.Dx(), 1))
	ctx := screen.NewContext(scr)
	ctx.SetStyle(style)
	ctx.DrawString(sanitizeStatusLine(a.StatusLinePlain()), bounds.Min.X, statusY)
}

func sanitizeStatusLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteByte(' ')
		} else if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
