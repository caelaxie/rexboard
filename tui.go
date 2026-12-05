// Terminal lifecycle, raw-mode setup/teardown, signal handling, and coalesced Kitty render loop.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func RunTUI(absPath string, agentBlock string) error {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return errors.New("rexboard interactive mode requires a TTY (use `rexboard open` or `rexboard export`)")
	}

	if err := os.MkdirAll(dirOf(absPath), 0o755); err != nil {
		return fmt.Errorf("create board directory: %w", err)
	}
	board, err := LoadBoard(absPath)
	if err != nil {
		return fmt.Errorf("load board %s: %w", absPath, err)
	}

	origState, err := term.MakeRaw(fd)
	if err != nil {
		return fmt.Errorf("enter raw mode: %w", err)
	}

	var restoreOnce sync.Once
	restore := func() {
		restoreOnce.Do(func() {
			_, _ = io.WriteString(os.Stdout,
				"\x1b[?2004l\x1b[?1006l\x1b[?1002l\x1b[?1000l"+
					KittyDeleteAll+
					"\x1b[?25h\x1b[?1049l")
			_ = term.Restore(fd, origState)
		})
	}
	defer restore()

	sigTermCh := make(chan os.Signal, 2)
	signal.Notify(sigTermCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigTermCh)

	winchCh := make(chan os.Signal, 2)
	signal.Notify(winchCh, syscall.SIGWINCH)
	defer signal.Stop(winchCh)

	enterSeq := fmt.Sprintf(
		"\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1002h\x1b[?1006h\x1b[?2004h\x1b]2;%s\x07\x1b]11;?\x1b\\\x1b[16t",
		sanitizeOSC(BoardTitle(absPath)),
	)
	if _, err := io.WriteString(os.Stdout, enterSeq); err != nil {
		return err
	}

	app := NewApp(absPath, board, agentBlock)
	cols, rows, wpx, hpx := queryTerminalGeometry(int(os.Stdout.Fd()))
	app.HandleEvent(EventResize{Cols: cols, Rows: rows, WidthPx: wpx, HeightPx: hpx})

	// If existing elements sit completely outside the initial viewport, fit them into view.
	if app.Board.ActiveCount() > 0 {
		cw, ch := app.CanvasPixelSize()
		vis := app.View.VisibleWorld(cw, ch)
		if b, ok := app.Board.Bounds(); ok && !b.Intersects(vis) {
			app.FitView()
		}
	}

	var renderer CanvasRenderer
	var presenter KittyPresenter

	renderFrame := func() error {
		cw, ch := app.CanvasPixelSize()
		img := renderer.Render(app.Board, app.View, app.Theme, cw, ch, app.BuildOverlay())
		return presenter.Present(os.Stdout, img, app.Cols, app.Rows, app.FormatStatusANSI())
	}

	if err := renderFrame(); err != nil {
		return err
	}

	stdinCh := make(chan []byte, 64)
	stdinErrCh := make(chan error, 1)
	go func() {
		var buf [4096]byte
		for {
			n, rerr := os.Stdin.Read(buf[:])
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				stdinCh <- chunk
			}
			if rerr != nil {
				stdinErrCh <- rerr
				return
			}
		}
	}()

	var parser InputParser
	syncTicker := time.NewTicker(50 * time.Millisecond)
	defer syncTicker.Stop()

	var escTimer *time.Timer
	var escCh <-chan time.Time
	armEscTimer := func() {
		if parser.HasPendingEscape() {
			if escTimer == nil {
				escTimer = time.NewTimer(25 * time.Millisecond)
			} else {
				if !escTimer.Stop() {
					select {
					case <-escTimer.C:
					default:
					}
				}
				escTimer.Reset(25 * time.Millisecond)
			}
			escCh = escTimer.C
		} else {
			if escTimer != nil && !escTimer.Stop() {
				select {
				case <-escTimer.C:
				default:
				}
			}
			escCh = nil
		}
	}

	processEvents := func(evs []InputEvent) (bool, error) {
		redraw := false
		for _, ev := range evs {
			r, side := app.HandleEvent(ev)
			if r {
				redraw = true
			}
			if side != "" {
				if _, werr := io.WriteString(os.Stdout, side); werr != nil {
					return redraw, werr
				}
			}
			if app.Quit {
				break
			}
		}
		return redraw, nil
	}

	for !app.Quit {
		needRedraw := false

		select {
		case <-sigTermCh:
			return nil

		case <-stdinErrCh:
			return nil

		case chunk := <-stdinCh:
			evs := parser.Feed(chunk)
		drainLoop:
			for {
				select {
				case more := <-stdinCh:
					evs = append(evs, parser.Feed(more)...)
				default:
					break drainLoop
				}
			}
			r, perr := processEvents(evs)
			if perr != nil {
				return perr
			}
			needRedraw = r
			armEscTimer()

		case <-escCh:
			escCh = nil
			evs := parser.FlushEscape()
			r, perr := processEvents(evs)
			if perr != nil {
				return perr
			}
			needRedraw = r
			armEscTimer()

		case <-winchCh:
			_, _ = io.WriteString(os.Stdout, "\x1b[16t")
			c, r, wx, hx := queryTerminalGeometry(int(os.Stdout.Fd()))
			redraw, _ := app.HandleEvent(EventResize{Cols: c, Rows: r, WidthPx: wx, HeightPx: hx})
			needRedraw = redraw

		case <-syncTicker.C:
			if app.CheckDiskSync() {
				needRedraw = true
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

func queryTerminalGeometry(fd int) (cols, rows, widthPx, heightPx int) {
	cols, rows = 80, 24
	ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
	if err != nil || ws == nil {
		return cols, rows, 0, 0
	}
	if ws.Col > 0 {
		cols = int(ws.Col)
	}
	if ws.Row > 0 {
		rows = int(ws.Row)
	}
	return cols, rows, int(ws.Xpixel), int(ws.Ypixel)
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

func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			if i == 0 {
				return "/"
			}
			return p[:i]
		}
	}
	return "."
}
