// Typed whiteboard application state machine for tools, modes, gestures, undo/redo, and live disk sync.
package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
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
	PreBoard     Board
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
	StartWorld Point
	PreBoard   Board
}

func (GestureDrawing) isGesture() {}

type GestureMoving struct {
	StartWorld Point
	LastWorld  Point
	PreBoard   Board
	Moved      bool
}

func (GestureMoving) isGesture() {}

type GestureResizing struct {
	ElementID   string
	Handle      Handle
	OrigBounds  Rect
	OrigElement Element
	PreBoard    Board
	Changed     bool
}

func (GestureResizing) isGesture() {}

type GestureMarquee struct {
	StartWorld    Point
	CurWorld      Point
	Additive      bool
	BaseSelection map[string]bool
}

func (GestureMarquee) isGesture() {}

type GesturePanning struct {
	StartPxX float64
	StartPxY float64
	OrigView View
}

func (GesturePanning) isGesture() {}

type GestureErasing struct {
	PreBoard   Board
	DeletedAny bool
}

func (GestureErasing) isGesture() {}

type App struct {
	FilePath    string
	AgentBlock  string
	Board       Board
	Tool        Tool
	Mode        Mode
	Gesture     Gesture
	View        View
	Theme       Theme
	ActiveColor string
	ActiveFill  string
	Selected    map[string]bool
	UndoStack   []Board
	RedoStack   []Board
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
	lastClickCol  int
	lastClickRow  int

	NowFn     func() time.Time
	DeliverFn func(prompt string, forceBlock string) DeliveryResult
}

func NewApp(absPath string, board Board, agentBlock string) *App {
	app := &App{
		FilePath:    absPath,
		AgentBlock:  agentBlock,
		Board:       board,
		Tool:        ToolSelect,
		Mode:        ModeNormal{},
		Gesture:     GestureIdle{},
		View:        DefaultView(),
		Theme:       DarkTheme(),
		ActiveColor: PaletteColors[0],
		ActiveFill:  "",
		Selected:    map[string]bool{},
		Cols:        80,
		Rows:        24,
		CellW:       8,
		CellH:       16,
		NowFn:       time.Now,
		DeliverFn:   DeliverToAgent,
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

func (a *App) CellToCanvasPx(col, row int) (float64, float64) {
	cw := float64(max(4, a.CellW))
	ch := float64(max(8, a.CellH))
	return (float64(col) - 0.5) * cw, (float64(row) - 0.5) * ch
}

func (a *App) CellToWorld(col, row int) Point {
	px, py := a.CellToCanvasPx(col, row)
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

func (a *App) BuildOverlay() RenderOverlay {
	ov := RenderOverlay{
		Selected:         a.Selected,
		SingleSelectedID: a.SingleSelectedID(),
	}
	if mq, ok := a.Gesture.(GestureMarquee); ok {
		r := RectAround(mq.StartWorld, mq.CurWorld)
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
	parsed, err := ParseBoard(data)
	if errors.Is(err, ErrEmptyFile) {
		return false
	}
	a.hasDiskStamp = true
	a.lastModTime = info.ModTime()
	a.lastFileSize = info.Size()

	if err != nil {
		a.Status = fmt.Sprintf("Invalid board JSON on disk (kept current board): %v", err)
		return true
	}
	if BoardsEqual(a.Board, parsed) {
		return false
	}

	a.pushUndo(a.Board.Clone())
	a.RedoStack = nil
	a.Board = parsed
	a.pruneSelection()
	a.Status = "Board changed on disk. u undoes it."
	return true
}

func (a *App) pushUndo(snapshot Board) {
	a.UndoStack = append(a.UndoStack, snapshot)
	if len(a.UndoStack) > MaxUndoHistory {
		a.UndoStack = append([]Board(nil), a.UndoStack[len(a.UndoStack)-MaxUndoHistory:]...)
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
		a.View = DefaultView()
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
	a.View = View{
		X:    cx - float64(cw)/(2*zoom),
		Y:    cy - float64(ch)/(2*zoom),
		Zoom: zoom,
	}
}

func (a *App) HandleEvent(ev InputEvent) (redraw bool, sideOutput string) {
	switch e := ev.(type) {
	case EventBackground:
		a.Theme = ThemeFromBackground(e.R, e.G, e.B)
		return true, ""

	case EventCellSize:
		if e.WidthPx > 0 && e.HeightPx > 0 {
			a.CellW = e.WidthPx
			a.CellH = e.HeightPx
			return true, ""
		}
		return false, ""

	case EventResize:
		if e.Cols > 0 && e.Rows > 0 {
			a.Cols = e.Cols
			a.Rows = e.Rows
		}
		if e.WidthPx > 0 && e.HeightPx > 0 && a.Cols > 0 && a.Rows > 0 {
			a.CellW = max(4, e.WidthPx/a.Cols)
			a.CellH = max(8, e.HeightPx/a.Rows)
		}
		return true, ""

	case EventPaste:
		return a.handlePaste(e.Text)

	case EventKey:
		return a.handleKey(e)

	case EventMouse:
		return a.handleMouse(e), ""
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

func (a *App) handleKey(ev EventKey) (bool, string) {
	if ev.Mods.Ctrl && (ev.Rune == 'c' || ev.Rune == 'C') {
		a.Quit = true
		return false, ""
	}

	switch m := a.Mode.(type) {
	case ModeHelp:
		switch {
		case ev.Kind == KeyEsc || ev.Kind == KeyEnter:
			a.Mode = ModeNormal{}
			return true, ""
		case ev.Kind == KeyRune && (ev.Rune == '?' || ev.Rune == 'q'):
			a.Mode = ModeNormal{}
			return true, ""
		}
		return false, ""

	case ModeTyping:
		return a.handleTypingKey(m, ev), ""

	case ModeAsking:
		return a.handleAskingKey(m, ev)

	case ModeNormal:
		return a.handleNormalKey(ev), ""
	}
	return false, ""
}

func (a *App) handleTypingKey(m ModeTyping, ev EventKey) bool {
	if (ev.Kind == KeyCtrl || ev.Mods.Ctrl) && ev.Rune == 'u' {
		m.Buffer = ""
		a.Mode = m
		return true
	}
	switch ev.Kind {
	case KeyEsc:
		a.Board = m.PreBoard
		a.pruneSelection()
		a.Mode = ModeNormal{}
		_ = a.CheckDiskSync()
		return true

	case KeyEnter:
		if ev.Mods.Shift || ev.Mods.Alt {
			m.Buffer += "\n"
			a.Mode = m
			return true
		}
		a.commitTyping(m)
		return true

	case KeyBackspace, KeyDelete:
		if len(m.Buffer) > 0 {
			_, size := utf8.DecodeLastRuneInString(m.Buffer)
			m.Buffer = m.Buffer[:len(m.Buffer)-size]
			a.Mode = m
			return true
		}
		return false

	case KeyRune:
		if ev.Mods.Ctrl {
			if ev.Rune == 'u' {
				m.Buffer = ""
				a.Mode = m
				return true
			}
			return false
		}
		m.Buffer += string(ev.Rune)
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
				lbl := NewElement("text", shape.X, shape.Y, shape.StrokeColor)
				lbl.Text = trimmed
				lbl.ContainerID = shape.ID
				lbl.FontSize = DefaultFontSize
				lbl.Width, lbl.Height = MeasureText(lbl.Text, lbl.FontSize)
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
		fs = DefaultFontSize
		el.FontSize = fs
	}
	el.Width, el.Height = MeasureText(el.Text, fs)
	if el.ContainerID != "" {
		a.Board.RecenterLabel(el.ContainerID)
	}
	a.Board.Relink()
	a.saveToDisk()
	_ = a.CheckDiskSync()
}

func (a *App) handleAskingKey(m ModeAsking, ev EventKey) (bool, string) {
	if (ev.Kind == KeyCtrl || ev.Mods.Ctrl) && ev.Rune == 'u' {
		m.Buffer = ""
		a.Mode = m
		return true, ""
	}
	switch ev.Kind {
	case KeyEsc:
		a.Mode = ModeNormal{}
		a.Status = ""
		return true, ""

	case KeyEnter:
		q := strings.TrimSpace(m.Buffer)
		a.Mode = ModeNormal{}
		if q == "" {
			a.Status = ""
			return true, ""
		}
		prompt := BuildAgentPrompt(a.FilePath, a.Board, a.SelectedIDList(), q)
		deliver := a.DeliverFn
		if deliver == nil {
			deliver = DeliverToAgent
		}
		res := deliver(prompt, a.AgentBlock)
		a.Status = res.Status
		if res.CopyClipboard {
			return true, OSC52Copy(prompt)
		}
		return true, ""

	case KeyBackspace, KeyDelete:
		if len(m.Buffer) > 0 {
			_, size := utf8.DecodeLastRuneInString(m.Buffer)
			m.Buffer = m.Buffer[:len(m.Buffer)-size]
			a.Mode = m
			return true, ""
		}
		return false, ""

	case KeyRune:
		if ev.Mods.Ctrl {
			if ev.Rune == 'u' {
				m.Buffer = ""
				a.Mode = m
				return true, ""
			}
			return false, ""
		}
		m.Buffer += string(ev.Rune)
		a.Mode = m
		return true, ""
	}
	return false, ""
}

func (a *App) handleNormalKey(ev EventKey) bool {
	if ev.Mods.Ctrl {
		switch ev.Rune {
		case 'z':
			return a.Undo()
		case 'y':
			return a.Redo()
		}
		return false
	}

	switch ev.Kind {
	case KeyEsc:
		if len(a.Selected) > 0 || a.Tool != ToolSelect || a.Status != "" {
			a.Selected = map[string]bool{}
			a.Tool = ToolSelect
			a.Status = ""
			return true
		}
		return false

	case KeyDelete, KeyBackspace:
		return a.deleteSelection()

	case KeyEnter:
		return a.startEditingSelected()

	case KeyUp:
		a.View.Y -= 32.0 / max(a.View.Zoom, 0.1)
		return true
	case KeyDown:
		a.View.Y += 32.0 / max(a.View.Zoom, 0.1)
		return true
	case KeyLeft:
		a.View.X -= 32.0 / max(a.View.Zoom, 0.1)
		return true
	case KeyRight:
		a.View.X += 32.0 / max(a.View.Zoom, 0.1)
		return true

	case KeyRune:
		switch ev.Rune {
		case 'q':
			a.Quit = true
			return false
		case '?':
			a.Mode = ModeHelp{}
			return true
		case '@':
			a.Mode = ModeAsking{}
			a.Status = ""
			return true
		case 'v':
			a.Tool = ToolSelect
			a.Status = ""
			return true
		case 'h':
			a.Tool = ToolHand
			a.Status = ""
			return true
		case 'r':
			a.Tool = ToolRect
			a.Status = ""
			return true
		case 'o':
			a.Tool = ToolEllipse
			a.Status = ""
			return true
		case 'd':
			a.Tool = ToolDiamond
			a.Status = ""
			return true
		case 'a':
			a.Tool = ToolArrow
			a.Status = ""
			return true
		case 'l':
			a.Tool = ToolLine
			a.Status = ""
			return true
		case 'p':
			a.Tool = ToolPen
			a.Status = ""
			return true
		case 't':
			a.Tool = ToolText
			a.Status = ""
			return true
		case 'e':
			a.Tool = ToolEraser
			a.Status = ""
			return true
		case '1', '2', '3', '4', '5', '6':
			return a.applyColorIndex(int(ev.Rune - '1'))
		case 'b':
			return a.cycleFill()
		case 'u':
			return a.Undo()
		case 'U':
			return a.Redo()
		case 'f':
			a.FitView()
			a.Status = ""
			return true
		}
	}
	return false
}

func (a *App) applyColorIndex(idx int) bool {
	if idx < 0 || idx >= len(PaletteColors) {
		return false
	}
	col := PaletteColors[idx]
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
			if el.BackgroundColor != "" && el.BackgroundColor != "transparent" && el.BackgroundColor != col {
				el.BackgroundColor = col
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
			el.BackgroundColor = col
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

	kept := make([]Element, 0, len(a.Board.Elements))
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

func (a *App) beginStandaloneTextAt(world Point) bool {
	pre := a.Board.Clone()
	txt := NewElement("text", world.X, world.Y-DefaultFontSize*0.5, a.ActiveColor)
	txt.FontSize = DefaultFontSize
	txt.Width, txt.Height = MeasureText("", DefaultFontSize)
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

func (a *App) handleMouse(ev EventMouse) bool {
	if ev.Action == MouseMove {
		return false
	}

	if _, inHelp := a.Mode.(ModeHelp); inHelp {
		if ev.Action == MousePress {
			a.Mode = ModeNormal{}
			return true
		}
		return false
	}

	if mt, inTyping := a.Mode.(ModeTyping); inTyping {
		if ev.Action == MousePress {
			a.commitTyping(mt)
		} else {
			return false
		}
	}

	if _, inAsking := a.Mode.(ModeAsking); inAsking {
		return false
	}

	switch ev.Action {
	case MouseWheelUp, MouseWheelDown, MouseWheelLeft, MouseWheelRight:
		return a.handleWheel(ev)
	case MousePress:
		return a.handleMousePress(ev)
	case MouseDrag:
		return a.handleMouseDrag(ev)
	case MouseRelease:
		return a.handleMouseRelease(ev)
	}
	return false
}

func (a *App) handleWheel(ev EventMouse) bool {
	px, py := a.CellToCanvasPx(ev.Col, ev.Row)
	if ev.Mods.Ctrl || ev.Mods.Alt {
		if ev.Action != MouseWheelUp && ev.Action != MouseWheelDown {
			return false
		}
		worldBefore := a.View.ToWorld(px, py)
		factor := 1.15
		if ev.Action == MouseWheelDown {
			factor = 1.0 / 1.15
		}
		newZoom := min(max(a.View.Zoom*factor, 0.1), 8.0)
		a.View.Zoom = newZoom
		a.View.X = worldBefore.X - px/newZoom
		a.View.Y = worldBefore.Y - py/newZoom
		return true
	}

	step := 40.0 / max(a.View.Zoom, 0.1)
	switch ev.Action {
	case MouseWheelUp:
		if ev.Mods.Shift {
			a.View.X -= step
		} else {
			a.View.Y -= step
		}
	case MouseWheelDown:
		if ev.Mods.Shift {
			a.View.X += step
		} else {
			a.View.Y += step
		}
	case MouseWheelLeft:
		a.View.X -= step
	case MouseWheelRight:
		a.View.X += step
	}
	return true
}

func (a *App) handleMousePress(ev EventMouse) bool {
	// Ignore clicks on the bottom status bar row.
	if ev.Row >= a.Rows {
		return false
	}
	px, py := a.CellToCanvasPx(ev.Col, ev.Row)
	world := a.View.ToWorld(px, py)

	if ev.Button == ButtonMiddle || (ev.Button == ButtonLeft && a.Tool == ToolHand) {
		a.Gesture = GesturePanning{
			StartPxX: px,
			StartPxY: py,
			OrigView: a.View,
		}
		return false
	}

	if ev.Button != ButtonLeft {
		return false
	}

	a.Status = ""
	slack := 8.0 / max(a.View.Zoom, 0.2)

	switch a.Tool {
	case ToolSelect:
		now := time.Now()
		if a.NowFn != nil {
			now = a.NowFn()
		}
		isDoubleClick := !a.lastClickTime.IsZero() &&
			now.Sub(a.lastClickTime) <= 400*time.Millisecond &&
			absInt(ev.Col-a.lastClickCol) <= 2 &&
			absInt(ev.Row-a.lastClickRow) <= 2
		a.lastClickTime = now
		a.lastClickCol = ev.Col
		a.lastClickRow = ev.Row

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

		// Check resize handles on single selection first.
		if singleID := a.SingleSelectedID(); singleID != "" {
			if sIdx := a.Board.FindIndex(singleID); sIdx >= 0 {
				el := a.Board.Elements[sIdx]
				b := el.Bounds()
				handleSlack := 9.0 / max(a.View.Zoom, 0.2)
				for _, h := range ResizeHandles(b) {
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
			if ev.Mods.Shift {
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
		if ev.Mods.Shift {
			for k := range a.Selected {
				base[k] = true
			}
		} else {
			a.Selected = map[string]bool{}
		}
		a.Gesture = GestureMarquee{
			StartWorld:    world,
			CurWorld:      world,
			Additive:      ev.Mods.Shift,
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
		el := NewElement(elemType, world.X, world.Y, a.ActiveColor)
		if el.IsAttachableShape() && a.ActiveFill != "" {
			el.BackgroundColor = a.ActiveColor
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

func (a *App) handleMouseDrag(ev EventMouse) bool {
	px, py := a.CellToCanvasPx(ev.Col, ev.Row)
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
			r := RectAround(g.StartWorld, world)
			el.X = r.X0
			el.Y = r.Y0
			el.Width = r.Width()
			el.Height = r.Height()
		case "arrow", "line":
			rel := world.Sub(g.StartWorld)
			el.Points = []Point{{X: 0, Y: 0}, rel}
			ext := pointsExtent(el.Points)
			el.Width = ext.Width()
			el.Height = ext.Height()
		case "freedraw":
			rel := world.Sub(g.StartWorld)
			minStep := 2.0 / max(a.View.Zoom, 0.2)
			if len(el.Points) == 0 || el.Points[len(el.Points)-1].Distance(rel) >= minStep {
				el.Points = append(el.Points, rel)
				ext := pointsExtent(el.Points)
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
		// Update unselected bound arrows attached to moved shapes.
		if len(movedShapes) > 0 {
			for i := range a.Board.Elements {
				el := &a.Board.Elements[i]
				if el.IsDeleted || el.Type != "arrow" || a.Selected[el.ID] || len(el.Points) < 2 {
					continue
				}
				startMoved := el.StartBinding != nil && movedShapes[el.StartBinding.ElementID]
				endMoved := el.EndBinding != nil && movedShapes[el.EndBinding.ElementID]
				if startMoved || endMoved {
					a.Board.snapArrowToBindings(i)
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
		box := RectAround(g.StartWorld, world)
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

func (a *App) handleMouseRelease(ev EventMouse) bool {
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
			// Re-snap any selected arrow dropped near an attachable shape.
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

func (a *App) topSelectableHit(world Point, slack float64) int {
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

func (a *App) eraseAt(world Point, slack float64, g *GestureErasing) bool {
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
	kept := make([]Element, 0, len(a.Board.Elements))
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

func resizedRect(orig Rect, h Handle, cur Point) Rect {
	r := orig
	switch h {
	case HandleNW:
		r.X0, r.Y0 = cur.X, cur.Y
	case HandleN:
		r.Y0 = cur.Y
	case HandleNE:
		r.X1, r.Y0 = cur.X, cur.Y
	case HandleE:
		r.X1 = cur.X
	case HandleSE:
		r.X1, r.Y1 = cur.X, cur.Y
	case HandleS:
		r.Y1 = cur.Y
	case HandleSW:
		r.X0, r.Y1 = cur.X, cur.Y
	case HandleW:
		r.X0 = cur.X
	}
	out := RectAround(Point{X: r.X0, Y: r.Y0}, Point{X: r.X1, Y: r.Y1})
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

func (a *App) FormatStatusANSI() string {
	plain := truncateRunes(a.StatusLinePlain(), max(1, a.Cols))
	pad := max(0, a.Cols-utf8.RuneCountInString(plain))
	line := plain + strings.Repeat(" ", pad)
	if a.Theme.IsDark {
		return "\x1b[48;2;36;38;46m\x1b[38;2;233;236;239m" + line + "\x1b[0m"
	}
	return "\x1b[48;2;236;239;244m\x1b[38;2;30;30;30m" + line + "\x1b[0m"
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
