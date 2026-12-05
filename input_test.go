// Behavior tests for the terminal input parser covering SGR mouse, keys, escape timeout, and bracketed paste.
package main

import (
	"reflect"
	"testing"
)

func TestInputParserDecodesSGRMouseEventsAndModifiers(t *testing.T) {
	var p InputParser

	// Left press at (12, 5), left drag with Shift (4) at (20, 8), left release at (20, 8),
	// Ctrl+Alt wheel up (64 | 16 | 8 = 88) at (15, 10), and motion with no button (35) at (9, 9).
	stream := "\x1b[<0;12;5M" +
		"\x1b[<36;20;8M" +
		"\x1b[<0;20;8m" +
		"\x1b[<88;15;10M" +
		"\x1b[<35;9;9M"

	got := p.Feed([]byte(stream))
	want := []InputEvent{
		EventMouse{Action: MousePress, Button: ButtonLeft, Col: 12, Row: 5},
		EventMouse{Action: MouseDrag, Button: ButtonLeft, Col: 20, Row: 8, Mods: Modifiers{Shift: true}},
		EventMouse{Action: MouseRelease, Button: ButtonLeft, Col: 20, Row: 8},
		EventMouse{Action: MouseWheelUp, Button: ButtonNone, Col: 15, Row: 10, Mods: Modifiers{Alt: true, Ctrl: true}},
		EventMouse{Action: MouseMove, Button: ButtonNone, Col: 9, Row: 9},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mouse events =\n%#v\nwant:\n%#v", got, want)
	}
}

func TestInputParserDecodesKeysEscapeTimeoutAndBracketedPaste(t *testing.T) {
	var p InputParser

	// Printable ASCII + UTF-8, Enter, Backspace, Tab, Delete, Arrow keys, Ctrl+Z, Ctrl+C.
	keys := "r画\r\x7f\t\x1b[3~\x1b[A\x1b[D\x1a\x03"
	got := p.Feed([]byte(keys))
	want := []InputEvent{
		EventKey{Kind: KeyRune, Rune: 'r'},
		EventKey{Kind: KeyRune, Rune: '画'},
		EventKey{Kind: KeyEnter},
		EventKey{Kind: KeyBackspace},
		EventKey{Kind: KeyTab},
		EventKey{Kind: KeyDelete},
		EventKey{Kind: KeyUp},
		EventKey{Kind: KeyLeft},
		EventKey{Kind: KeyCtrl, Rune: 'z', Mods: Modifiers{Ctrl: true}},
		EventKey{Kind: KeyCtrl, Rune: 'c', Mods: Modifiers{Ctrl: true}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("key events =\n%#v\nwant:\n%#v", got, want)
	}

	// Lone Esc waits until FlushEscape is called on timeout.
	if evs := p.Feed([]byte{0x1b}); len(evs) != 0 || !p.HasPendingEscape() {
		t.Fatalf("lone Esc should wait for timeout: evs=%v pending=%v", evs, p.HasPendingEscape())
	}
	flushed := p.FlushEscape()
	if !reflect.DeepEqual(flushed, []InputEvent{EventKey{Kind: KeyEsc}}) {
		t.Fatalf("FlushEscape = %#v, want [KeyEsc]", flushed)
	}

	// Bracketed paste arriving across chunk boundaries, plus OSC 11 background reply.
	if evs := p.Feed([]byte("\x1b]11;rgb:1e1e/2020/2424\x1b\\\x1b[200~first line\nsec")); len(evs) != 1 {
		t.Fatalf("expected OSC 11 event while paste still open, got %#v", evs)
	} else if bg, ok := evs[0].(EventBackground); !ok || bg.R != 0x1e || bg.G != 0x20 || bg.B != 0x24 {
		t.Fatalf("unexpected OSC 11 event: %#v", evs[0])
	}

	pasteDone := p.Feed([]byte("ond line\x1b[201~q"))
	wantAfterPaste := []InputEvent{
		EventPaste{Text: "first line\nsecond line"},
		EventKey{Kind: KeyRune, Rune: 'q'},
	}
	if !reflect.DeepEqual(pasteDone, wantAfterPaste) {
		t.Fatalf("paste events =\n%#v\nwant:\n%#v", pasteDone, wantAfterPaste)
	}
}
