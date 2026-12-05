package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/caelaxie/rexboard/internal/agent"
	"github.com/caelaxie/rexboard/internal/board"
	"github.com/caelaxie/rexboard/internal/render"
	uv "github.com/charmbracelet/ultraviolet"
)

func keyRune(r rune) uv.KeyPressEvent {
	return uv.KeyPressEvent{Code: r, Text: string(r)}
}

func typeString(app *app, s string) {
	for _, r := range s {
		app.handleEvent(keyRune(r))
	}
}

func TestDrawRectangleTypeLabelAndUndoRedoPersistsToDisk(t *testing.T) {
	dir := t.TempDir()
	boardPath := filepath.Join(dir, "arch.excalidraw")
	app := newApp(boardPath, board.New(), "")

	app.handleEvent(keyRune('r'))
	app.handleEvent(uv.MouseClickEvent{X: 4, Y: 3, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseMotionEvent{X: 24, Y: 9, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseReleaseEvent{X: 24, Y: 9, Button: uv.MouseLeft})

	if app.Tool != toolSelect {
		t.Fatalf("expected tool to return to select, got %v", app.Tool)
	}
	rectID := app.singleSelectedID()
	if rectID == "" {
		t.Fatalf("expected drawn rectangle to be selected")
	}

	app.handleEvent(uv.KeyPressEvent{Code: uv.KeyEnter})
	typeString(app, "Auth Service")
	app.handleEvent(uv.KeyPressEvent{Code: uv.KeyEnter})

	loaded, err := board.Load(boardPath)
	if err != nil {
		t.Fatalf("Load after label: %v", err)
	}
	lIdx := loaded.LabelIndex(rectID)
	if lIdx < 0 || loaded.Elements[lIdx].Text != "Auth Service" {
		t.Fatalf("expected saved centered label 'Auth Service', got idx=%d", lIdx)
	}

	if app.checkDiskSync() {
		t.Fatalf("expected own save to be ignored by CheckDiskSync")
	}

	app.handleEvent(keyRune('u'))
	if app.Board.LabelIndex(rectID) != -1 {
		t.Fatalf("expected undo to remove label")
	}
	app.handleEvent(uv.KeyPressEvent{Code: 'u', ShiftedCode: 'U', Mod: uv.ModShift, Text: "U"})
	if lIdx := app.Board.LabelIndex(rectID); lIdx < 0 || app.Board.Elements[lIdx].Text != "Auth Service" {
		t.Fatalf("expected redo to restore label")
	}
}

func TestLiveSyncDefersDuringGestureIgnoresEmptyHandlesBrokenAndPushesUndoCheckpoint(t *testing.T) {
	dir := t.TempDir()
	boardPath := filepath.Join(dir, "live.excalidraw")
	initial := board.New()
	box := board.NewElement("rectangle", 20, 20, "#1e1e1e")
	box.ID = "human-box"
	box.Width = 100
	box.Height = 60
	initial.Elements = []board.Element{box}
	if err := initial.Save(boardPath); err != nil {
		t.Fatalf("Save initial: %v", err)
	}

	app := newApp(boardPath, initial, "")
	app.Selected["human-box"] = true

	app.handleEvent(keyRune('r'))
	app.handleEvent(uv.MouseClickEvent{X: 19, Y: 4, Button: uv.MouseLeft})

	extBoard := initial.Clone()
	agentEll := board.NewElement("ellipse", 240, 40, "#2f9e44")
	agentEll.ID = "agent-ellipse"
	agentEll.Width = 120
	agentEll.Height = 70
	extBoard.Elements = append(extBoard.Elements, agentEll)
	time.Sleep(5 * time.Millisecond)
	if err := extBoard.Save(boardPath); err != nil {
		t.Fatalf("Save external: %v", err)
	}

	if app.checkDiskSync() {
		t.Fatalf("CheckDiskSync should skip reload while drawing gesture is active")
	}

	app.handleEvent(uv.MouseReleaseEvent{X: 19, Y: 4, Button: uv.MouseLeft})
	if app.Board.FindIndex("agent-ellipse") < 0 {
		t.Fatalf("expected external agent-ellipse to load right after gesture ended")
	}
	if app.Status != "Board changed on disk. u undoes it." {
		t.Fatalf("unexpected status %q", app.Status)
	}

	time.Sleep(5 * time.Millisecond)
	if err := os.WriteFile(boardPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if app.checkDiskSync() {
		t.Fatalf("empty file must be ignored")
	}
	if app.Board.FindIndex("agent-ellipse") < 0 {
		t.Fatalf("empty file wiped in-memory board")
	}

	time.Sleep(5 * time.Millisecond)
	if err := os.WriteFile(boardPath, []byte(`{"type":"excalidraw","elements":[`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !app.checkDiskSync() {
		t.Fatalf("expected status update on broken JSON")
	}
	if !strings.Contains(app.Status, "kept current board") {
		t.Fatalf("expected broken file status error, got %q", app.Status)
	}
	if app.Board.FindIndex("agent-ellipse") < 0 {
		t.Fatalf("broken JSON wiped in-memory board")
	}

	app.handleEvent(keyRune('u'))
	if app.Board.FindIndex("agent-ellipse") != -1 {
		t.Fatalf("expected 'u' to undo external change")
	}
	reverted, err := board.Load(boardPath)
	if err != nil {
		t.Fatalf("Load reverted: %v", err)
	}
	if reverted.FindIndex("agent-ellipse") != -1 || reverted.FindIndex("human-box") < 0 {
		t.Fatalf("expected disk board reverted to human-box only")
	}
}

func TestAskAgentCopiesToClipboardViaOSC52WhenNoAgentFound(t *testing.T) {
	app := newApp("/tmp/test-ask.excalidraw", board.New(), "")
	var gotPrompt string
	app.DeliverFn = func(prompt string, forceBlock string) agent.DeliveryResult {
		gotPrompt = prompt
		return agent.DeliveryResult{
			CopyClipboard: true,
			Status:        "0 agent panes found; copied prompt to clipboard.",
		}
	}

	app.handleEvent(keyRune('@'))
	typeString(app, "Review layout")
	redraw, sideOut := app.handleEvent(uv.KeyPressEvent{Code: uv.KeyEnter})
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
	app := newApp("/tmp/move.excalidraw", board.New(), "")
	redraw, _ := app.handleEvent(uv.MouseMotionEvent{X: 11, Y: 7, Button: uv.MouseNone})
	if redraw {
		t.Fatalf("MouseMotionEvent with no button held must not trigger redraw")
	}
}

func TestColorsFillsResizeMarqueeArrowBindingDeleteAndZoom(t *testing.T) {
	dir := t.TempDir()
	boardPath := filepath.Join(dir, "flow.excalidraw")
	app := newApp(boardPath, board.New(), "")

	app.handleEvent(keyRune('r'))
	app.handleEvent(uv.MouseClickEvent{X: 3, Y: 2, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseMotionEvent{X: 15, Y: 7, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseReleaseEvent{X: 15, Y: 7, Button: uv.MouseLeft})
	box1ID := app.singleSelectedID()
	if box1ID == "" {
		t.Fatal("box1 not selected")
	}

	app.handleEvent(keyRune('4'))
	app.handleEvent(keyRune('b'))
	if el := app.Board.Elements[app.Board.FindIndex(box1ID)]; el.StrokeColor != render.PaletteColors[3] || el.FillStyle != "hachure" || el.BackgroundColor != "#a5d8ff" {
		t.Fatalf("unexpected color/fill after '4'+'b': %+v", el)
	}
	app.handleEvent(keyRune('b'))
	if el := app.Board.Elements[app.Board.FindIndex(box1ID)]; el.FillStyle != "solid" {
		t.Fatalf("expected solid fill, got %q", el.FillStyle)
	}
	app.handleEvent(keyRune('b'))
	if el := app.Board.Elements[app.Board.FindIndex(box1ID)]; el.BackgroundColor != "transparent" {
		t.Fatalf("expected transparent fill on third 'b', got %q", el.BackgroundColor)
	}

	app.handleEvent(uv.MouseClickEvent{X: 15, Y: 7, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseMotionEvent{X: 19, Y: 9, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseReleaseEvent{X: 19, Y: 9, Button: uv.MouseLeft})
	b1 := app.Board.Elements[app.Board.FindIndex(box1ID)].Bounds()
	if b1.Width() < 120 {
		t.Fatalf("expected SE handle drag to widen box1, got width=%.1f", b1.Width())
	}

	app.handleEvent(keyRune('o'))
	app.handleEvent(uv.MouseClickEvent{X: 33, Y: 2, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseMotionEvent{X: 47, Y: 9, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseReleaseEvent{X: 47, Y: 9, Button: uv.MouseLeft})
	box2ID := app.singleSelectedID()

	app.handleEvent(keyRune('a'))
	app.handleEvent(uv.MouseClickEvent{X: 19, Y: 5, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseMotionEvent{X: 33, Y: 5, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseReleaseEvent{X: 33, Y: 5, Button: uv.MouseLeft})
	arrID := app.singleSelectedID()
	arr := app.Board.Elements[app.Board.FindIndex(arrID)]
	if arr.StartBinding == nil || arr.StartBinding.ElementID != box1ID {
		t.Fatalf("expected arrow start bound to %s, got %+v", box1ID, arr.StartBinding)
	}
	if arr.EndBinding == nil || arr.EndBinding.ElementID != box2ID {
		t.Fatalf("expected arrow end bound to %s, got %+v", box2ID, arr.EndBinding)
	}

	app.handleEvent(uv.MouseClickEvent{X: 0, Y: 0, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseMotionEvent{X: 54, Y: 14, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseReleaseEvent{X: 54, Y: 14, Button: uv.MouseLeft})
	if len(app.selectedIDList()) != 3 {
		t.Fatalf("expected marquee to select 3 elements, got %d", len(app.selectedIDList()))
	}

	px, py := app.cellToCanvasPx(24, 9)
	before := app.View.ToWorld(px, py)
	app.handleEvent(uv.MouseWheelEvent{X: 24, Y: 9, Button: uv.MouseWheelUp, Mod: uv.ModCtrl})
	after := app.View.ToWorld(px, py)
	if before.Distance(after) > 1e-6 || app.View.Zoom <= 1.0 {
		t.Fatalf("expected zoom around pointer invariant: before=%+v after=%+v zoom=%v", before, after, app.View.Zoom)
	}

	app.handleEvent(uv.KeyPressEvent{Code: uv.KeyDelete})
	if app.Board.ActiveCount() != 0 {
		t.Fatalf("expected 0 active elements after delete, got %d", app.Board.ActiveCount())
	}
}
