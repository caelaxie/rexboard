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

const maxUndoHistory = 200

type tool int

const (
	toolSelect tool = iota
	toolHand
	toolRect
	toolEllipse
	toolDiamond
	toolArrow
	toolLine
	toolPen
	toolText
	toolEraser
)

func (t tool) name() string {
	switch t {
	case toolSelect:
		return "select"
	case toolHand:
		return "hand"
	case toolRect:
		return "rect"
	case toolEllipse:
		return "ellipse"
	case toolDiamond:
		return "diamond"
	case toolArrow:
		return "arrow"
	case toolLine:
		return "line"
	case toolPen:
		return "pen"
	case toolText:
		return "text"
	case toolEraser:
		return "eraser"
	default:
		return "select"
	}
}

type mode interface {
	isMode()
}

type modeNormal struct{}

func (modeNormal) isMode() {}

type modeTyping struct {
	TargetID     string
	IsContainer  bool
	OriginalText string
	IsNew        bool
	PreBoard     board.Board
	Buffer       string
}

func (modeTyping) isMode() {}

type modeAsking struct {
	Buffer string
}

func (modeAsking) isMode() {}

type modeHelp struct{}

func (modeHelp) isMode() {}

type gesture interface {
	isGesture()
}

type gestureIdle struct{}

func (gestureIdle) isGesture() {}

type gestureDrawing struct {
	ElementID  string
	StartWorld board.Point
	PreBoard   board.Board
}

func (gestureDrawing) isGesture() {}

type gestureMoving struct {
	StartWorld board.Point
	LastWorld  board.Point
	PreBoard   board.Board
	Moved      bool
}

func (gestureMoving) isGesture() {}

type gestureResizing struct {
	ElementID   string
	Handle      render.Handle
	OrigBounds  board.Rect
	OrigElement board.Element
	PreBoard    board.Board
	Changed     bool
}

func (gestureResizing) isGesture() {}

type gestureMarquee struct {
	StartWorld    board.Point
	CurWorld      board.Point
	Additive      bool
	BaseSelection map[string]bool
}

func (gestureMarquee) isGesture() {}

type gesturePanning struct {
	StartPxX float64
	StartPxY float64
	OrigView render.View
}

func (gesturePanning) isGesture() {}

type gestureErasing struct {
	PreBoard   board.Board
	DeletedAny bool
}

func (gestureErasing) isGesture() {}

type app struct {
	FilePath    string
	AgentBlock  string
	Board       board.Board
	Tool        tool
	Mode        mode
	Gesture     gesture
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

func newApp(absPath string, b board.Board, agentBlock string) *app {
	a := &app{
		FilePath:    absPath,
		AgentBlock:  agentBlock,
		Board:       b,
		Tool:        toolSelect,
		Mode:        modeNormal{},
		Gesture:     gestureIdle{},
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
	a.recordDiskStamp()
	return a
}

func (a *app) canvasPixelSize() (int, int) {
	cols := max(1, a.Cols)
	canvasRows := max(1, a.Rows-1)
	cw := max(4, a.CellW)
	ch := max(8, a.CellH)
	return cols * cw, canvasRows * ch
}

func (a *app) cellToCanvasPx(x, y int) (float64, float64) {
	cw := float64(max(4, a.CellW))
	ch := float64(max(8, a.CellH))
	return (float64(x) + 0.5) * cw, (float64(y) + 0.5) * ch
}

func (a *app) singleSelectedID() string {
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

func (a *app) selectedIDList() []string {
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

func (a *app) buildOverlay() render.Overlay {
	ov := render.Overlay{
		Selected:         a.Selected,
		SingleSelectedID: a.singleSelectedID(),
	}
	if mq, ok := a.Gesture.(gestureMarquee); ok {
		r := board.RectAround(mq.StartWorld, mq.CurWorld)
		ov.Marquee = &r
	}
	if mt, ok := a.Mode.(modeTyping); ok {
		ov.TypingTargetID = mt.TargetID
		ov.TypingBuffer = mt.Buffer
	}
	if _, ok := a.Mode.(modeHelp); ok {
		ov.ShowHelp = true
	}
	return ov
}

func (a *app) isBusyForReload() bool {
	if _, idle := a.Gesture.(gestureIdle); !idle {
		return true
	}
	if _, typing := a.Mode.(modeTyping); typing {
		return true
	}
	return false
}

func (a *app) recordDiskStamp() {
	info, err := os.Stat(a.FilePath)
	if err != nil {
		a.hasDiskStamp = false
		return
	}
	a.hasDiskStamp = true
	a.lastModTime = info.ModTime()
	a.lastFileSize = info.Size()
}

func (a *app) saveToDisk() {
	if a.FilePath == "" {
		return
	}
	if err := a.Board.Save(a.FilePath); err != nil {
		a.Status = fmt.Sprintf("Save failed: %v", err)
		return
	}
	a.recordDiskStamp()
}

func (a *app) checkDiskSync() bool {
	if a.FilePath == "" || a.isBusyForReload() {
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

func (a *app) pushUndo(snapshot board.Board) {
	a.UndoStack = append(a.UndoStack, snapshot)
	if len(a.UndoStack) > maxUndoHistory {
		a.UndoStack = append([]board.Board(nil), a.UndoStack[len(a.UndoStack)-maxUndoHistory:]...)
	}
}

func (a *app) pruneSelection() {
	for id := range a.Selected {
		if a.Board.FindIndex(id) < 0 {
			delete(a.Selected, id)
		}
	}
}

func (a *app) undo() bool {
	if len(a.UndoStack) == 0 {
		a.Status = "Nothing to undo."
		return true
	}
	prev := a.UndoStack[len(a.UndoStack)-1]
	a.UndoStack = a.UndoStack[:len(a.UndoStack)-1]
	a.RedoStack = append(a.RedoStack, a.Board.Clone())
	if len(a.RedoStack) > maxUndoHistory {
		a.RedoStack = a.RedoStack[len(a.RedoStack)-maxUndoHistory:]
	}
	a.Board = prev
	a.pruneSelection()
	a.Status = "Undid change."
	a.saveToDisk()
	return true
}

func (a *app) redo() bool {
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

func (a *app) fitView() {
	bounds, ok := a.Board.Bounds()
	if !ok {
		a.View = render.DefaultView()
		return
	}
	cw, ch := a.canvasPixelSize()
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

func (a *app) handleEvent(ev uv.Event) (redraw bool, sideOutput string) {
	switch e := ev.(type) {
	case uv.MultiEvent:
		var sides strings.Builder
		for _, sub := range e {
			r, s := a.handleEvent(sub)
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

func (a *app) handlePaste(text string) (bool, string) {
	clean := strings.ReplaceAll(text, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")
	switch m := a.Mode.(type) {
	case modeTyping:
		m.Buffer += clean
		a.Mode = m
		return true, ""
	case modeAsking:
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

func (a *app) handleKey(k uv.Key) (bool, string) {
	if k.MatchString("ctrl+c") {
		a.Quit = true
		return false, ""
	}

	switch m := a.Mode.(type) {
	case modeHelp:
		if k.Code == uv.KeyEscape || isEnterKey(k) {
			a.Mode = modeNormal{}
			return true, ""
		}
		if txt := keyText(k); txt == "?" || txt == "q" {
			a.Mode = modeNormal{}
			return true, ""
		}
		return false, ""

	case modeTyping:
		return a.handleTypingKey(m, k), ""

	case modeAsking:
		return a.handleAskingKey(m, k)

	case modeNormal:
		return a.handleNormalKey(k), ""
	}
	return false, ""
}

func (a *app) handleTypingKey(m modeTyping, k uv.Key) bool {
	if k.MatchString("ctrl+u") {
		m.Buffer = ""
		a.Mode = m
		return true
	}
	switch {
	case k.Code == uv.KeyEscape:
		a.Board = m.PreBoard
		a.pruneSelection()
		a.Mode = modeNormal{}
		_ = a.checkDiskSync()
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

func (a *app) commitTyping(m modeTyping) {
	a.Mode = modeNormal{}
	trimmed := strings.TrimRight(m.Buffer, " \t\n")
	if trimmed == m.OriginalText && !m.IsNew {
		_ = a.checkDiskSync()
		return
	}

	if m.IsContainer {
		if strings.TrimSpace(trimmed) == "" {
			_ = a.checkDiskSync()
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
		_ = a.checkDiskSync()
		return
	}

	idx := a.Board.FindIndex(m.TargetID)
	if idx < 0 {
		_ = a.checkDiskSync()
		return
	}
	if strings.TrimSpace(trimmed) == "" {
		if m.IsNew {
			a.Board = m.PreBoard
			a.pruneSelection()
			_ = a.checkDiskSync()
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
		_ = a.checkDiskSync()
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
	_ = a.checkDiskSync()
}

func (a *app) handleAskingKey(m modeAsking, k uv.Key) (bool, string) {
	if k.MatchString("ctrl+u") {
		m.Buffer = ""
		a.Mode = m
		return true, ""
	}
	switch {
	case k.Code == uv.KeyEscape:
		a.Mode = modeNormal{}
		a.Status = ""
		return true, ""

	case isEnterKey(k):
		q := strings.TrimSpace(m.Buffer)
		a.Mode = modeNormal{}
		if q == "" {
			a.Status = ""
			return true, ""
		}
		prompt := agent.BuildPrompt(a.FilePath, a.Board, a.selectedIDList(), q)
		deliver := a.DeliverFn
		if deliver == nil {
			deliver = agent.Deliver
		}
		res := deliver(prompt, a.AgentBlock)
		a.Status = res.Status
		if res.CopyClipboard {
			return true, osc52Copy(prompt)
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

func (a *app) handleNormalKey(k uv.Key) bool {
	if k.MatchString("ctrl+z") {
		return a.undo()
	}
	if k.MatchString("ctrl+y") {
		return a.redo()
	}
	if isBackspaceOrDeleteKey(k) {
		return a.deleteSelection()
	}
	if k.Mod&^(uv.ModShift|uv.ModCapsLock) != 0 {
		return false
	}

	switch k.Code {
	case uv.KeyEscape:
		if len(a.Selected) > 0 || a.Tool != toolSelect || a.Status != "" {
			a.Selected = map[string]bool{}
			a.Tool = toolSelect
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
		a.Mode = modeHelp{}
		return true
	case "@":
		a.Mode = modeAsking{}
		a.Status = ""
		return true
	case "v":
		a.Tool = toolSelect
		a.Status = ""
		return true
	case "h":
		a.Tool = toolHand
		a.Status = ""
		return true
	case "r":
		a.Tool = toolRect
		a.Status = ""
		return true
	case "o":
		a.Tool = toolEllipse
		a.Status = ""
		return true
	case "d":
		a.Tool = toolDiamond
		a.Status = ""
		return true
	case "a":
		a.Tool = toolArrow
		a.Status = ""
		return true
	case "l":
		a.Tool = toolLine
		a.Status = ""
		return true
	case "p":
		a.Tool = toolPen
		a.Status = ""
		return true
	case "t":
		a.Tool = toolText
		a.Status = ""
		return true
	case "e":
		a.Tool = toolEraser
		a.Status = ""
		return true
	case "1", "2", "3", "4", "5", "6":
		return a.applyColorIndex(int(txt[0] - '1'))
	case "b":
		return a.cycleFill()
	case "u":
		return a.undo()
	case "U":
		return a.redo()
	case "f":
		a.fitView()
		a.Status = ""
		return true
	}
	return false
}

func (a *app) applyColorIndex(idx int) bool {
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

func (a *app) cycleFill() bool {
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

func (a *app) deleteSelection() bool {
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

func (a *app) startEditingSelected() bool {
	id := a.singleSelectedID()
	if id == "" {
		return false
	}
	idx := a.Board.FindIndex(id)
	if idx < 0 {
		return false
	}
	return a.beginTypingOnElement(idx)
}

func (a *app) beginTypingOnElement(idx int) bool {
	el := a.Board.Elements[idx]
	pre := a.Board.Clone()
	if el.Type == "text" {
		a.Mode = modeTyping{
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
			a.Mode = modeTyping{
				TargetID:     lbl.ID,
				IsContainer:  false,
				OriginalText: lbl.Text,
				IsNew:        false,
				PreBoard:     pre,
				Buffer:       lbl.Text,
			}
		} else {
			a.Mode = modeTyping{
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

func (a *app) beginStandaloneTextAt(world board.Point) bool {
	pre := a.Board.Clone()
	txt := board.NewElement("text", world.X, world.Y-board.DefaultFontSize*0.5, a.ActiveColor)
	txt.FontSize = board.DefaultFontSize
	txt.Width, txt.Height = board.MeasureText("", board.DefaultFontSize)
	a.Board.Elements = append(a.Board.Elements, txt)
	a.Selected = map[string]bool{txt.ID: true}
	a.Tool = toolSelect
	a.Mode = modeTyping{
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

func (a *app) handleMouseClick(m uv.Mouse) bool {
	if _, inHelp := a.Mode.(modeHelp); inHelp {
		a.Mode = modeNormal{}
		return true
	}
	if mt, inTyping := a.Mode.(modeTyping); inTyping {
		a.commitTyping(mt)
	}
	if _, inAsking := a.Mode.(modeAsking); inAsking {
		return false
	}
	return a.handleMousePress(m)
}

func (a *app) handleMouseWheel(m uv.Mouse) bool {
	if _, ok := a.Mode.(modeNormal); !ok {
		return false
	}
	px, py := a.cellToCanvasPx(m.X, m.Y)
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

func (a *app) handleMousePress(m uv.Mouse) bool {
	if m.X < 0 || m.Y < 0 || (a.Rows > 1 && m.Y >= a.Rows-1) {
		return false
	}
	px, py := a.cellToCanvasPx(m.X, m.Y)
	world := a.View.ToWorld(px, py)

	if m.Button == uv.MouseMiddle || (m.Button == uv.MouseLeft && a.Tool == toolHand) {
		a.Gesture = gesturePanning{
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
	case toolSelect:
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

		if singleID := a.singleSelectedID(); singleID != "" {
			if sIdx := a.Board.FindIndex(singleID); sIdx >= 0 {
				el := a.Board.Elements[sIdx]
				b := el.Bounds()
				handleSlack := 9.0 / max(a.View.Zoom, 0.2)
				for _, h := range render.ResizeHandles(b) {
					if world.Distance(h.Point) <= handleSlack {
						a.Gesture = gestureResizing{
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
				a.Gesture = gestureMoving{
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
		a.Gesture = gestureMarquee{
			StartWorld:    world,
			CurWorld:      world,
			Additive:      shift,
			BaseSelection: base,
		}
		return true

	case toolText:
		hitIdx := a.topSelectableHit(world, slack)
		if hitIdx >= 0 {
			el := a.Board.Elements[hitIdx]
			if el.Type == "text" || el.IsAttachableShape() {
				a.Selected = map[string]bool{el.ID: true}
				a.Tool = toolSelect
				return a.beginTypingOnElement(hitIdx)
			}
		}
		return a.beginStandaloneTextAt(world)

	case toolEraser:
		g := gestureErasing{PreBoard: a.Board.Clone()}
		changed := a.eraseAt(world, slack, &g)
		a.Gesture = g
		return changed

	case toolRect, toolEllipse, toolDiamond, toolArrow, toolLine, toolPen:
		pre := a.Board.Clone()
		elemType := toolElementType(a.Tool)
		el := board.NewElement(elemType, world.X, world.Y, a.ActiveColor)
		if el.IsAttachableShape() && a.ActiveFill != "" {
			el.BackgroundColor = render.FillColorForStroke(a.ActiveColor)
			el.FillStyle = a.ActiveFill
		}

		a.Board.Elements = append(a.Board.Elements, el)
		a.Selected = map[string]bool{}
		a.Gesture = gestureDrawing{
			ElementID:  el.ID,
			StartWorld: world,
			PreBoard:   pre,
		}
		return true
	}
	return false
}

func (a *app) handleMouseDrag(m uv.Mouse) bool {
	if _, ok := a.Mode.(modeNormal); !ok {
		return false
	}
	px, py := a.cellToCanvasPx(m.X, m.Y)
	world := a.View.ToWorld(px, py)

	switch g := a.Gesture.(type) {
	case gesturePanning:
		z := max(g.OrigView.Zoom, 0.1)
		a.View.X = g.OrigView.X - (px-g.StartPxX)/z
		a.View.Y = g.OrigView.Y - (py-g.StartPxY)/z
		return true

	case gestureDrawing:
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

	case gestureMoving:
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

	case gestureResizing:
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

	case gestureMarquee:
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

	case gestureErasing:
		slack := 8.0 / max(a.View.Zoom, 0.2)
		changed := a.eraseAt(world, slack, &g)
		a.Gesture = g
		return changed
	}
	return false
}

func (a *app) handleMouseRelease(_ uv.Mouse) bool {
	if _, ok := a.Mode.(modeNormal); !ok {
		return false
	}
	defer func() {
		a.Gesture = gestureIdle{}
		_ = a.checkDiskSync()
	}()

	switch g := a.Gesture.(type) {
	case gestureDrawing:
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
			a.Tool = toolSelect
		}
		a.saveToDisk()
		return true

	case gestureMoving:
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

	case gestureResizing:
		if g.Changed {
			a.pushUndo(g.PreBoard)
			a.RedoStack = nil
			a.Board.Relink()
			a.saveToDisk()
		}
		return true

	case gestureMarquee:
		return true

	case gesturePanning:
		return true

	case gestureErasing:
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

func (a *app) topSelectableHit(world board.Point, slack float64) int {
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

func (a *app) eraseAt(world board.Point, slack float64, g *gestureErasing) bool {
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

func toolElementType(t tool) string {
	switch t {
	case toolRect:
		return "rectangle"
	case toolEllipse:
		return "ellipse"
	case toolDiamond:
		return "diamond"
	case toolArrow:
		return "arrow"
	case toolLine:
		return "line"
	case toolPen:
		return "freedraw"
	case toolText:
		return "text"
	default:
		return "rectangle"
	}
}

func (a *app) statusLinePlain() string {
	switch m := a.Mode.(type) {
	case modeAsking:
		return fmt.Sprintf(" @ Ask agent: %s_  (Enter send, Esc cancel)", m.Buffer)
	case modeTyping:
		preview := strings.ReplaceAll(m.Buffer, "\n", " / ")
		return fmt.Sprintf(" Text: %s_  (Enter save, Shift+Enter newline, Esc cancel)", preview)
	case modeHelp:
		return " Help open  (Esc or ? closes help)"
	}

	if a.Status != "" {
		return fmt.Sprintf(" [%s] %s", a.Tool.name(), a.Status)
	}

	fillLabel := "none"
	if a.ActiveFill != "" {
		fillLabel = a.ActiveFill
	}
	zoomPct := int(math.Round(a.View.Zoom * 100))
	selCount := len(a.selectedIDList())
	if selCount > 0 {
		return fmt.Sprintf(" [%s] %d selected | Enter label | Del delete | 1-6 %s | b fill:%s | @ ask | ? help",
			a.Tool.name(), selCount, a.ActiveColor, fillLabel)
	}
	return fmt.Sprintf(" [%s] color:%s fill:%s zoom:%d%% | v/h/r/o/d/a/l/p/t/e | @ ask | ? help | %s",
		a.Tool.name(), a.ActiveColor, fillLabel, zoomPct, filepath.Base(a.FilePath))
}

func (a *app) statusStyle() uv.Style {
	return uv.Style{Fg: a.Theme.StatusFg, Bg: a.Theme.StatusBg}
}

func (a *app) drawStatus(scr uv.Screen) {
	bounds := scr.Bounds()
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return
	}
	style := a.statusStyle()
	statusY := bounds.Max.Y - 1
	bgCell := uv.Cell{Content: " ", Width: 1, Style: style}
	screen.FillArea(scr, &bgCell, uv.Rect(bounds.Min.X, statusY, bounds.Dx(), 1))
	ctx := screen.NewContext(scr)
	ctx.SetStyle(style)
	ctx.DrawString(sanitizeStatusLine(a.statusLinePlain()), bounds.Min.X, statusY)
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
