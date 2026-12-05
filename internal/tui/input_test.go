package tui

import (
	"bytes"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caelaxie/rexboard/internal/agent"
	"github.com/caelaxie/rexboard/internal/board"
	"github.com/caelaxie/rexboard/internal/render"
	uv "github.com/charmbracelet/ultraviolet"
	xterm "github.com/charmbracelet/x/term"
)

func TestUVMouseEventsDriveDrawingStatusBarIgnorePanAndWheel(t *testing.T) {
	dir := t.TempDir()
	app := newApp(filepath.Join(dir, "mouse.excalidraw"), board.New(), "")

	app.handleEvent(keyRune('r'))
	if redraw, _ := app.handleEvent(uv.MouseClickEvent{X: 10, Y: app.Rows - 1, Button: uv.MouseLeft}); redraw {
		t.Fatalf("click on bottom status row (Y=%d) must be ignored", app.Rows-1)
	}
	if app.Board.ActiveCount() != 0 {
		t.Fatalf("status-row click created an element")
	}

	app.handleEvent(uv.MouseClickEvent{X: 2, Y: 2, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseMotionEvent{X: 14, Y: 8, Button: uv.MouseLeft})
	app.handleEvent(uv.MouseReleaseEvent{X: 14, Y: 8, Button: uv.MouseLeft})
	if app.Board.ActiveCount() != 1 || app.Tool != toolSelect {
		t.Fatalf("expected 1 rectangle and select tool, got count=%d tool=%v", app.Board.ActiveCount(), app.Tool)
	}

	origX, origY := app.View.X, app.View.Y
	app.handleEvent(uv.MouseClickEvent{X: 10, Y: 10, Button: uv.MouseMiddle})
	app.handleEvent(uv.MouseMotionEvent{X: 20, Y: 15, Button: uv.MouseMiddle})
	app.handleEvent(uv.MouseReleaseEvent{X: 20, Y: 15, Button: uv.MouseMiddle})
	if app.View.X >= origX || app.View.Y >= origY {
		t.Fatalf("expected middle-button drag to pan view negatively, got (%v,%v) from (%v,%v)", app.View.X, app.View.Y, origX, origY)
	}

	xBeforeShiftWheel := app.View.X
	app.handleEvent(uv.MouseWheelEvent{X: 10, Y: 10, Button: uv.MouseWheelDown, Mod: uv.ModShift})
	if app.View.X <= xBeforeShiftWheel {
		t.Fatalf("expected shift+wheel down to pan horizontally right, got X=%v (was %v)", app.View.X, xBeforeShiftWheel)
	}
}

func TestUVKeyPasteBackgroundAndGeometryEventsUpdateAppBehavior(t *testing.T) {
	dir := t.TempDir()
	app := newApp(filepath.Join(dir, "events.excalidraw"), board.New(), "")

	app.handleEvent(uv.BackgroundColorEvent{Color: color.RGBA{R: 0xf8, G: 0xf9, B: 0xfa, A: 0xff}})
	if app.Theme.IsDark {
		t.Fatalf("expected light theme for #f8f9fa terminal background")
	}
	app.handleEvent(uv.BackgroundColorEvent{Color: color.RGBA{R: 0x1e, G: 0x20, B: 0x24, A: 0xff}})
	if !app.Theme.IsDark || app.Theme.Paper != (color.RGBA{R: 0x1e, G: 0x20, B: 0x24, A: 0xff}) {
		t.Fatalf("expected dark theme matching #1e2024, got %+v", app.Theme)
	}

	app.handleEvent(uv.WindowSizeEvent{Width: 100, Height: 30})
	app.handleEvent(uv.CellSizeEvent{Width: 10, Height: 20})
	if cw, ch := app.canvasPixelSize(); cw != 1000 || ch != 580 {
		t.Fatalf("expected canvas 1000x580 for 100x29 cells at 10x20px, got %dx%d", cw, ch)
	}
	app.handleEvent(uv.PixelSizeEvent{Width: 1200, Height: 720})
	if cw, ch := app.canvasPixelSize(); cw != 1200 || ch != 696 {
		t.Fatalf("expected canvas 1200x696 after PixelSizeEvent, got %dx%d", cw, ch)
	}

	app.handleEvent(keyRune('?'))
	if _, ok := app.Mode.(modeHelp); !ok {
		t.Fatalf("expected modeHelp after '?', got %T", app.Mode)
	}
	app.handleEvent(uv.KeyPressEvent{Code: uv.KeyEscape})
	if _, ok := app.Mode.(modeNormal); !ok {
		t.Fatalf("expected Esc to close modeHelp, got %T", app.Mode)
	}

	app.handleEvent(keyRune('t'))
	app.handleEvent(uv.MouseClickEvent{X: 8, Y: 6, Button: uv.MouseLeft})
	if _, ok := app.Mode.(modeTyping); !ok {
		t.Fatalf("expected modeTyping after text tool click, got %T", app.Mode)
	}
	app.handleEvent(keyRune('画'))
	app.handleEvent(uv.KeyPressEvent{Code: uv.KeyEnter, Mod: uv.ModShift})
	app.handleEvent(uv.PasteEvent{Content: "first\r\nsecond"})
	app.handleEvent(uv.KeyPressEvent{Code: uv.KeyBackspace})
	app.handleEvent(uv.KeyPressEvent{Code: uv.KeyEnter})

	if app.Board.ActiveCount() != 1 {
		t.Fatalf("expected 1 saved text element, got %d", app.Board.ActiveCount())
	}
	if got := app.Board.Elements[0].Text; got != "画\nfirst\nsecon" {
		t.Fatalf("unexpected saved text %q", got)
	}

	app.handleEvent(uv.KeyPressEvent{Code: uv.KeyEnter})
	app.handleEvent(uv.KeyPressEvent{Code: 'u', Mod: uv.ModCtrl})
	app.handleEvent(keyRune('X'))
	app.handleEvent(uv.KeyPressEvent{Code: uv.KeyEscape})
	if got := app.Board.Elements[0].Text; got != "画\nfirst\nsecon" {
		t.Fatalf("expected Esc after Ctrl+U edit to revert text, got %q", got)
	}

	app.handleEvent(uv.KeyPressEvent{Code: 'z', Mod: uv.ModCtrl})
	if app.Board.ActiveCount() != 0 {
		t.Fatalf("expected Ctrl+Z to undo text creation, got %d elements", app.Board.ActiveCount())
	}
	app.handleEvent(uv.KeyPressEvent{Code: 'y', Mod: uv.ModCtrl})
	if app.Board.ActiveCount() != 1 {
		t.Fatalf("expected Ctrl+Y to redo text creation, got %d elements", app.Board.ActiveCount())
	}

	var asked string
	app.DeliverFn = func(prompt string, _ string) agent.DeliveryResult {
		asked = prompt
		return agent.DeliveryResult{Status: "Sent question."}
	}
	app.handleEvent(keyRune('@'))
	app.handleEvent(uv.PasteEvent{Content: "why\nis this slow?"})
	app.handleEvent(uv.KeyPressEvent{Code: uv.KeyEnter})
	if !strings.Contains(asked, "Question: why is this slow?") {
		t.Fatalf("expected multiline paste in ModeAsking to flatten newlines, got %q", asked)
	}

	app.handleEvent(uv.KeyPressEvent{Code: 'c', Mod: uv.ModCtrl})
	if !app.Quit {
		t.Fatalf("expected Ctrl+C to set Quit=true")
	}
}

type fakeConsole struct {
	in   *io.PipeReader
	feed *io.PipeWriter

	mu     sync.Mutex
	writes [][]byte
}

func newFakeConsole() *fakeConsole {
	r, w := io.Pipe()
	return &fakeConsole{in: r, feed: w}
}

func (c *fakeConsole) Read(p []byte) (int, error) { return c.in.Read(p) }
func (c *fakeConsole) Write(p []byte) (int, error) {
	cp := append([]byte(nil), p...)
	c.mu.Lock()
	c.writes = append(c.writes, cp)
	c.mu.Unlock()
	return len(p), nil
}
func (c *fakeConsole) Close() error                   { return c.in.Close() }
func (c *fakeConsole) Environ() []string              { return []string{"TERM=xterm-kitty", "COLORTERM=truecolor"} }
func (c *fakeConsole) Reader() io.Reader              { return c }
func (c *fakeConsole) Writer() io.Writer              { return c }
func (c *fakeConsole) MakeRaw() (*xterm.State, error) { return nil, nil }
func (c *fakeConsole) Restore() error                 { return nil }
func (c *fakeConsole) GetSize() (int, int, error)     { return 80, 24, nil }
func (c *fakeConsole) GetWinsize() (*uv.Winsize, error) {
	return &uv.Winsize{Col: 80, Row: 24, Xpixel: 640, Ypixel: 384}, nil
}
func (c *fakeConsole) Getenv(k string) string {
	v, _ := c.LookupEnv(k)
	return v
}
func (c *fakeConsole) LookupEnv(k string) (string, bool) {
	switch k {
	case "TERM":
		return "xterm-kitty", true
	case "COLORTERM":
		return "truecolor", true
	}
	return "", false
}

func (c *fakeConsole) snapshotWrites() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([][]byte, len(c.writes))
	copy(out, c.writes)
	return out
}

func TestRunSessionDecodesWireInputRendersSynchronizedFramesAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	boardPath := filepath.Join(dir, "session.excalidraw")
	con := newFakeConsole()
	sigCh := make(chan os.Signal, 1)

	errCh := make(chan error, 1)
	go func() {
		errCh <- runSession(con, boardPath, board.New(), "", sigCh)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var joined bytes.Buffer
		for _, w := range con.snapshotWrites() {
			joined.Write(w)
		}
		if bytes.Contains(joined.Bytes(), []byte("\x1b_Ga=T,f=32,o=z")) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	_, _ = io.WriteString(con.feed,
		"r"+
			"\x1b[<0;5;4M"+
			"\x1b[<32;20;10M"+
			"\x1b[<0;20;10m"+
			"\r"+
			"\x1b[200~Gateway\x1b[201~"+
			"\r"+
			"q")
	_ = con.feed.Close()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("runSession: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runSession did not exit after 'q'")
	}

	loaded, err := board.Load(boardPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.ActiveCount() != 2 {
		t.Fatalf("expected rectangle + bound label (2 elements) on disk, got %d", loaded.ActiveCount())
	}

	writes := con.snapshotWrites()
	kittyFrames := 0
	for _, w := range writes {
		if !bytes.Contains(w, []byte("\x1b_Ga=T,f=32,o=z")) {
			continue
		}
		kittyFrames++
		if !bytes.HasPrefix(w, []byte("\x1b[?2026h")) || !bytes.HasSuffix(w, []byte("\x1b[?2026l")) {
			t.Fatalf("Kitty frame write was not wrapped in a single ?2026h...?2026l synchronized write")
		}
		idxClear := bytes.Index(w, []byte("\x1b[2J"))
		idxKitty := bytes.Index(w, []byte("\x1b_Ga=T"))
		if idxClear >= 0 && idxClear > idxKitty {
			t.Fatalf("clear screen (idx=%d) appeared after Kitty placement (idx=%d) and would erase image", idxClear, idxKitty)
		}
	}
	if kittyFrames < 2 {
		t.Fatalf("expected at least 2 synchronized Kitty frame writes, got %d", kittyFrames)
	}

	all := bytes.Join(writes, nil)
	if !bytes.Contains(all, []byte(kittyDeleteAll)) || !bytes.Contains(all, []byte("\x1b[?1049l")) || !bytes.Contains(all, []byte("\x1b[?25h")) {
		t.Fatalf("expected clean teardown with kittyDeleteAll, alt-screen exit, and cursor show")
	}
}

func TestNewAppMatchesRexMerinoLightBeforeTerminalReportsBackground(t *testing.T) {
	app := newApp(filepath.Join(t.TempDir(), "theme.excalidraw"), board.New(), "")

	var renderer render.CanvasRenderer
	img := renderer.Render(app.Board, app.View, app.Theme, 40, 20, render.Overlay{})
	if got := img.RGBAAt(5, 5); got != (color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}) {
		t.Fatalf("expected Merino Light white paper, got %+v", got)
	}
	style := app.statusStyle()
	if style.Fg != (color.RGBA{R: 0x1f, G: 0x23, B: 0x28, A: 0xff}) || style.Bg != (color.RGBA{R: 0xf6, G: 0xf8, B: 0xfa, A: 0xff}) {
		t.Fatalf("expected Merino Light status row, got fg %+v bg %+v", style.Fg, style.Bg)
	}
}
