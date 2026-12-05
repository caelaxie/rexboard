// Package tui runs the interactive Ultraviolet whiteboard session and Kitty graphics presenter.
package tui

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/caelaxie/rexboard/internal/agent"
	"github.com/caelaxie/rexboard/internal/board"
	"github.com/caelaxie/rexboard/internal/render"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	xterm "github.com/charmbracelet/x/term"
)

const requestCellSizeSeq = "\x1b[16t"

func Run(absPath string, agentBlock string) error {
	if !xterm.IsTerminal(os.Stdin.Fd()) || !xterm.IsTerminal(os.Stdout.Fd()) {
		return errors.New("rexboard interactive mode requires a TTY (use `rexboard open` or `rexboard export`)")
	}

	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return fmt.Errorf("create board directory: %w", err)
	}
	b, err := board.Load(absPath)
	if err != nil {
		return fmt.Errorf("load board %s: %w", absPath, err)
	}

	sigTermCh := make(chan os.Signal, 2)
	signal.Notify(sigTermCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigTermCh)

	return runSession(uv.DefaultConsole(), absPath, b, agentBlock, sigTermCh)
}

func runSession(con uv.Console, absPath string, b board.Board, agentBlock string, sigTermCh <-chan os.Signal) error {
	term := uv.NewTerminal(con, nil)
	scr := term.Screen()

	// Pre-set width method so ultraviolet's background scanner goroutine does
	// not mutate TerminalScreen concurrently on ModeReportEvent; mode 2027 is
	// applied below on the main event loop goroutine instead.
	scr.SetWidthMethod(ansi.WcWidth)

	if err := term.Start(); err != nil {
		return fmt.Errorf("start terminal: %w", err)
	}

	defer func() {
		_, _ = scr.WriteString(KittyDeleteAll)
		scr.ShowCursor()
		_ = term.Stop()
	}()

	scr.EnterAltScreen()
	scr.HideCursor()
	scr.SetMouseMode(uv.MouseModeDrag)
	scr.SetMouseEncoding(uv.MouseEncodingSGR)
	scr.EnableBracketedPaste()
	scr.SetKeyboardEnhancements(&uv.KeyboardEnhancements{DisambiguateEscapeCodes: true})
	scr.SetWindowTitle(sanitizeOSC(agent.BoardTitle(absPath)))
	scr.SetSynchronizedUpdates(true)
	_, _ = scr.WriteString(ansi.RequestBackgroundColor + requestCellSizeSeq)

	app := NewApp(absPath, b, agentBlock)
	if ws, err := term.GetWinsize(); err == nil && ws != nil {
		if ws.Col > 0 && ws.Row > 0 {
			app.HandleEvent(uv.WindowSizeEvent{Width: int(ws.Col), Height: int(ws.Row)})
		}
		if ws.Xpixel > 0 && ws.Ypixel > 0 {
			app.HandleEvent(uv.PixelSizeEvent{Width: int(ws.Xpixel), Height: int(ws.Ypixel)})
		}
	}

	if app.Board.ActiveCount() > 0 {
		cw, ch := app.CanvasPixelSize()
		vis := app.View.VisibleWorld(cw, ch)
		if bounds, ok := app.Board.Bounds(); ok && !bounds.Intersects(vis) {
			app.FitView()
		}
	}

	var renderer render.CanvasRenderer
	var presenter KittyPresenter

	renderFrame := func() error {
		cw, ch := app.CanvasPixelSize()
		img := renderer.Render(app.Board, app.View, app.Theme, cw, ch, app.BuildOverlay())
		return PresentFrame(scr, &presenter, app, img)
	}

	if err := renderFrame(); err != nil {
		return err
	}

	syncTicker := time.NewTicker(50 * time.Millisecond)
	defer syncTicker.Stop()

	applyEvent := func(ev uv.Event) (redraw bool, side string) {
		if mr, ok := ev.(uv.ModeReportEvent); ok &&
			mr.Mode == ansi.ModeUnicodeCore &&
			(mr.Value.IsSet() || mr.Value == ansi.ModeReset) {
			scr.SetWidthMethod(ansi.GraphemeWidth)
			_, _ = scr.WriteString(ansi.SetMode(ansi.ModeUnicodeCore))
			return true, ""
		}
		if _, isWin := ev.(uv.WindowSizeEvent); isWin {
			_, _ = scr.WriteString(requestCellSizeSeq)
		}
		return app.HandleEvent(ev)
	}

	evCh := term.Events()
	for !app.Quit {
		needRedraw := false
		var sideOut strings.Builder

		select {
		case <-sigTermCh:
			return nil

		case ev, ok := <-evCh:
			if !ok {
				return nil
			}
			r, s := applyEvent(ev)
			if r {
				needRedraw = true
			}
			sideOut.WriteString(s)
		drainEvents:
			for !app.Quit {
				select {
				case more, ok := <-evCh:
					if !ok {
						break drainEvents
					}
					mr, ms := applyEvent(more)
					if mr {
						needRedraw = true
					}
					sideOut.WriteString(ms)
				default:
					break drainEvents
				}
			}

		case <-syncTicker.C:
			if app.CheckDiskSync() {
				needRedraw = true
			}
		}

		if sideOut.Len() > 0 {
			_, _ = scr.WriteString(sideOut.String())
			if app.Quit || !needRedraw {
				if err := scr.Flush(); err != nil {
					return err
				}
			}
		}
		if app.Quit {
			break
		}
		if needRedraw {
			if err := renderFrame(); err != nil {
				return err
			}
		}
	}

	return nil
}

func sanitizeOSC(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r >= 0x20 && r != 0x7f {
			out = append(out, r)
		}
	}
	return string(out)
}
