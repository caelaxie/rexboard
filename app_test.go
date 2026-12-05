// Behavior tests for whiteboard interaction, undo/redo, live disk sync, label editing, and agent asking.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDrawRectangleTypeLabelAndUndoRedoPersistsToDisk(t *testing.T) {
	dir := t.TempDir()
	boardPath := filepath.Join(dir, "arch.excalidraw")
	app := NewApp(boardPath, NewBoard(), "")

	// Select rect tool ('r') and drag from cell (5, 4) to (25, 10).
	app.HandleEvent(EventKey{Kind: KeyRune, Rune: 'r'})
	app.HandleEvent(EventMouse{Action: MousePress, Button: ButtonLeft, Col: 5, Row: 4})
	app.HandleEvent(EventMouse{Action: MouseDrag, Button: ButtonLeft, Col: 25, Row: 10})
	app.HandleEvent(EventMouse{Action: MouseRelease, Button: ButtonLeft, Col: 25, Row: 10})

	if app.Tool != ToolSelect {
		t.Fatalf("expected tool to return to select, got %v", app.Tool)
	}
	rectID := app.SingleSelectedID()
	if rectID == "" {
		t.Fatalf("expected drawn rectangle to be selected")
	}

	// Press Enter on the selected rectangle and type a centered label.
	app.HandleEvent(EventKey{Kind: KeyEnter})
	for _, ch := range "Auth Service" {
		app.HandleEvent(EventKey{Kind: KeyRune, Rune: ch})
	}
	app.HandleEvent(EventKey{Kind: KeyEnter})

	loaded, err := LoadBoard(boardPath)
	if err != nil {
		t.Fatalf("LoadBoard after label: %v", err)
	}
	lIdx := loaded.LabelIndex(rectID)
	if lIdx < 0 || loaded.Elements[lIdx].Text != "Auth Service" {
		t.Fatalf("expected saved centered label 'Auth Service', got idx=%d", lIdx)
	}

	// Own save must not trigger external reload notice.
	if app.CheckDiskSync() {
		t.Fatalf("expected own save to be ignored by CheckDiskSync")
	}

	// Undo removes the label; Redo restores it.
	app.HandleEvent(EventKey{Kind: KeyRune, Rune: 'u'})
	if app.Board.LabelIndex(rectID) != -1 {
		t.Fatalf("expected undo to remove label")
	}
	app.HandleEvent(EventKey{Kind: KeyRune, Rune: 'U'})
	if lIdx := app.Board.LabelIndex(rectID); lIdx < 0 || app.Board.Elements[lIdx].Text != "Auth Service" {
		t.Fatalf("expected redo to restore label")
	}
}

func TestLiveSyncDefersDuringGestureIgnoresEmptyHandlesBrokenAndPushesUndoCheckpoint(t *testing.T) {
	dir := t.TempDir()
	boardPath := filepath.Join(dir, "live.excalidraw")
	initial := NewBoard()
	box := NewElement("rectangle", 20, 20, "#1e1e1e")
	box.ID = "human-box"
	box.Width = 100
	box.Height = 60
	initial.Elements = []Element{box}
	if err := initial.Save(boardPath); err != nil {
		t.Fatalf("Save initial: %v", err)
	}

	app := NewApp(boardPath, initial, "")
	app.Selected["human-box"] = true

	// External edit arrives while human is mid-drag: deferred until release.
	app.HandleEvent(EventKey{Kind: KeyRune, Rune: 'r'})
	app.HandleEvent(EventMouse{Action: MousePress, Button: ButtonLeft, Col: 20, Row: 5})

	extBoard := initial.Clone()
	agentEll := NewElement("ellipse", 240, 40, "#2f9e44")
	agentEll.ID = "agent-ellipse"
	agentEll.Width = 120
	agentEll.Height = 70
	extBoard.Elements = append(extBoard.Elements, agentEll)
	time.Sleep(5 * time.Millisecond)
	if err := extBoard.Save(boardPath); err != nil {
		t.Fatalf("Save external: %v", err)
	}

	if app.CheckDiskSync() {
		t.Fatalf("CheckDiskSync should skip reload while drawing gesture is active")
	}

	// Cancel tiny click-release so human doesn't add a second box; release picks up deferred disk change!
	app.HandleEvent(EventMouse{Action: MouseRelease, Button: ButtonLeft, Col: 20, Row: 5})
	if app.Board.FindIndex("agent-ellipse") < 0 {
		t.Fatalf("expected external agent-ellipse to load right after gesture ended")
	}
	if app.Status != "Board changed on disk. u undoes it." {
		t.Fatalf("unexpected status %q", app.Status)
	}

	// Empty file is ignored and current board stays intact.
	time.Sleep(5 * time.Millisecond)
	if err := os.WriteFile(boardPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if app.CheckDiskSync() {
		t.Fatalf("empty file must be ignored")
	}
	if app.Board.FindIndex("agent-ellipse") < 0 {
		t.Fatalf("empty file wiped in-memory board")
	}

	// Broken JSON reports status error and keeps current board.
	time.Sleep(5 * time.Millisecond)
	if err := os.WriteFile(boardPath, []byte(`{"type":"excalidraw","elements":[`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !app.CheckDiskSync() {
		t.Fatalf("expected status update on broken JSON")
	}
	if !strings.Contains(app.Status, "kept current board") {
		t.Fatalf("expected broken file status error, got %q", app.Status)
	}
	if app.Board.FindIndex("agent-ellipse") < 0 {
		t.Fatalf("broken JSON wiped in-memory board")
	}

	// Pressing 'u' undoes the external disk reload and writes reverted board to disk.
	app.HandleEvent(EventKey{Kind: KeyRune, Rune: 'u'})
	if app.Board.FindIndex("agent-ellipse") != -1 {
		t.Fatalf("expected 'u' to undo external change")
	}
	reverted, err := LoadBoard(boardPath)
	if err != nil {
		t.Fatalf("LoadBoard reverted: %v", err)
	}
	if reverted.FindIndex("agent-ellipse") != -1 || reverted.FindIndex("human-box") < 0 {
		t.Fatalf("expected disk board reverted to human-box only")
	}
}

func TestAskAgentCopiesToClipboardViaOSC52WhenNoAgentFound(t *testing.T) {
	app := NewApp("/tmp/test-ask.excalidraw", NewBoard(), "")
	var gotPrompt string
	app.DeliverFn = func(prompt string, forceBlock string) DeliveryResult {
		gotPrompt = prompt
		return DeliveryResult{
			Delivered:     false,
			CopyClipboard: true,
			Status:        "0 agent panes found; copied prompt to clipboard.",
		}
	}

	app.HandleEvent(EventKey{Kind: KeyRune, Rune: '@'})
	for _, ch := range "Review layout" {
		app.HandleEvent(EventKey{Kind: KeyRune, Rune: ch})
	}
	redraw, sideOut := app.HandleEvent(EventKey{Kind: KeyEnter})
	if !redraw {
		t.Fatalf("expected redraw after submitting question")
	}
	if !strings.Contains(gotPrompt, "Question: Review layout") {
		t.Fatalf("unexpected prompt %q", gotPrompt)
	}
	if !strings.HasPrefix(sideOut, "\x1b]52;c;") {
		t.Fatalf("expected OSC 52 clipboard sequence, got %q", sideOut)
	}
	if app.Status != "0 agent panes found; copied prompt to clipboard." {
		t.Fatalf("unexpected status %q", app.Status)
	}
}

func TestMouseMoveWithoutButtonDoesNotRedraw(t *testing.T) {
	app := NewApp("/tmp/move.excalidraw", NewBoard(), "")
	redraw, _ := app.HandleEvent(EventMouse{Action: MouseMove, Button: ButtonNone, Col: 12, Row: 8})
	if redraw {
		t.Fatalf("MouseMove with no button held must not trigger redraw")
	}
}

func TestColorsFillsResizeMarqueeArrowBindingDeleteAndZoom(t *testing.T) {
	dir := t.TempDir()
	boardPath := filepath.Join(dir, "flow.excalidraw")
	app := NewApp(boardPath, NewBoard(), "")

	// Draw first box at cells (4,3)..(16,8) -> world ~(28,40)..(124,120)
	app.HandleEvent(EventKey{Kind: KeyRune, Rune: 'r'})
	app.HandleEvent(EventMouse{Action: MousePress, Button: ButtonLeft, Col: 4, Row: 3})
	app.HandleEvent(EventMouse{Action: MouseDrag, Button: ButtonLeft, Col: 16, Row: 8})
	app.HandleEvent(EventMouse{Action: MouseRelease, Button: ButtonLeft, Col: 16, Row: 8})
	box1ID := app.SingleSelectedID()
	if box1ID == "" {
		t.Fatal("box1 not selected")
	}

	// Change color to blue ('4') and cycle fill: hachure -> solid -> none -> hachure
	app.HandleEvent(EventKey{Kind: KeyRune, Rune: '4'})
	app.HandleEvent(EventKey{Kind: KeyRune, Rune: 'b'})
	if el := app.Board.Elements[app.Board.FindIndex(box1ID)]; el.StrokeColor != PaletteColors[3] || el.FillStyle != "hachure" || el.BackgroundColor != PaletteColors[3] {
		t.Fatalf("unexpected color/fill after '4'+'b': %+v", el)
	}
	app.HandleEvent(EventKey{Kind: KeyRune, Rune: 'b'})
	if el := app.Board.Elements[app.Board.FindIndex(box1ID)]; el.FillStyle != "solid" {
		t.Fatalf("expected solid fill, got %q", el.FillStyle)
	}
	app.HandleEvent(EventKey{Kind: KeyRune, Rune: 'b'})
	if el := app.Board.Elements[app.Board.FindIndex(box1ID)]; el.BackgroundColor != "transparent" {
		t.Fatalf("expected transparent fill on third 'b', got %q", el.BackgroundColor)
	}

	// Resize box1 by dragging its SE handle at (16, 8) to (20, 10)
	app.HandleEvent(EventMouse{Action: MousePress, Button: ButtonLeft, Col: 16, Row: 8})
	app.HandleEvent(EventMouse{Action: MouseDrag, Button: ButtonLeft, Col: 20, Row: 10})
	app.HandleEvent(EventMouse{Action: MouseRelease, Button: ButtonLeft, Col: 20, Row: 10})
	b1 := app.Board.Elements[app.Board.FindIndex(box1ID)].Bounds()
	if b1.Width() < 120 {
		t.Fatalf("expected SE handle drag to widen box1, got width=%.1f", b1.Width())
	}

	// Draw second ellipse at cells (34,3)..(48,10)
	app.HandleEvent(EventKey{Kind: KeyRune, Rune: 'o'})
	app.HandleEvent(EventMouse{Action: MousePress, Button: ButtonLeft, Col: 34, Row: 3})
	app.HandleEvent(EventMouse{Action: MouseDrag, Button: ButtonLeft, Col: 48, Row: 10})
	app.HandleEvent(EventMouse{Action: MouseRelease, Button: ButtonLeft, Col: 48, Row: 10})
	box2ID := app.SingleSelectedID()

	// Draw arrow from box1 right edge (20, 6) to box2 left edge (34, 6) -> auto-binds both ends!
	app.HandleEvent(EventKey{Kind: KeyRune, Rune: 'a'})
	app.HandleEvent(EventMouse{Action: MousePress, Button: ButtonLeft, Col: 20, Row: 6})
	app.HandleEvent(EventMouse{Action: MouseDrag, Button: ButtonLeft, Col: 34, Row: 6})
	app.HandleEvent(EventMouse{Action: MouseRelease, Button: ButtonLeft, Col: 34, Row: 6})
	arrID := app.SingleSelectedID()
	arr := app.Board.Elements[app.Board.FindIndex(arrID)]
	if arr.StartBinding == nil || arr.StartBinding.ElementID != box1ID {
		t.Fatalf("expected arrow start bound to %s, got %+v", box1ID, arr.StartBinding)
	}
	if arr.EndBinding == nil || arr.EndBinding.ElementID != box2ID {
		t.Fatalf("expected arrow end bound to %s, got %+v", box2ID, arr.EndBinding)
	}

	// Marquee select across entire canvas (1,1)..(55,15) selects all 3 elements.
	app.HandleEvent(EventMouse{Action: MousePress, Button: ButtonLeft, Col: 1, Row: 1})
	app.HandleEvent(EventMouse{Action: MouseDrag, Button: ButtonLeft, Col: 55, Row: 15})
	app.HandleEvent(EventMouse{Action: MouseRelease, Button: ButtonLeft, Col: 55, Row: 15})
	if len(app.SelectedIDList()) != 3 {
		t.Fatalf("expected marquee to select 3 elements, got %d", len(app.SelectedIDList()))
	}

	// Ctrl+wheel zooms around pointer, keeping the world point under cursor invariant.
	px, py := app.CellToCanvasPx(25, 10)
	before := app.View.ToWorld(px, py)
	app.HandleEvent(EventMouse{Action: MouseWheelUp, Col: 25, Row: 10, Mods: Modifiers{Ctrl: true}})
	after := app.View.ToWorld(px, py)
	if before.Distance(after) > 1e-6 || app.View.Zoom <= 1.0 {
		t.Fatalf("expected zoom around pointer invariant: before=%+v after=%+v zoom=%v", before, after, app.View.Zoom)
	}

	// Delete removes all selected elements.
	app.HandleEvent(EventKey{Kind: KeyDelete})
	if app.Board.ActiveCount() != 0 {
		t.Fatalf("expected 0 active elements after delete, got %d", app.Board.ActiveCount())
	}
}
