// Terminal byte-stream parser for SGR mouse, keyboard, bracketed paste, and terminal query replies.
package main

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Modifiers struct {
	Shift bool
	Alt   bool
	Ctrl  bool
}

type KeyKind int

const (
	KeyRune KeyKind = iota
	KeyEnter
	KeyEsc
	KeyBackspace
	KeyTab
	KeyDelete
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyCtrl
)

type MouseAction int

const (
	MousePress MouseAction = iota
	MouseDrag
	MouseRelease
	MouseMove
	MouseWheelUp
	MouseWheelDown
	MouseWheelLeft
	MouseWheelRight
)

type MouseButton int

const (
	ButtonNone MouseButton = iota
	ButtonLeft
	ButtonMiddle
	ButtonRight
)

type InputEvent interface {
	isInputEvent()
}

type EventKey struct {
	Kind KeyKind
	Rune rune
	Mods Modifiers
}

func (EventKey) isInputEvent() {}

type EventMouse struct {
	Action MouseAction
	Button MouseButton
	Col    int
	Row    int
	Mods   Modifiers
}

func (EventMouse) isInputEvent() {}

type EventPaste struct {
	Text string
}

func (EventPaste) isInputEvent() {}

type EventBackground struct {
	R uint8
	G uint8
	B uint8
}

func (EventBackground) isInputEvent() {}

type EventCellSize struct {
	WidthPx  int
	HeightPx int
}

func (EventCellSize) isInputEvent() {}

type EventResize struct {
	Cols     int
	Rows     int
	WidthPx  int
	HeightPx int
}

func (EventResize) isInputEvent() {}

const (
	pasteStartSeq = "\x1b[200~"
	pasteEndSeq   = "\x1b[201~"
)

type InputParser struct {
	buf      []byte
	inPaste  bool
	pasteBuf []byte
}

func (p *InputParser) HasPendingEscape() bool {
	return !p.inPaste && len(p.buf) > 0 && p.buf[0] == 0x1b
}

func (p *InputParser) FlushEscape() []InputEvent {
	var events []InputEvent
	if p.inPaste {
		p.inPaste = false
		text := string(p.pasteBuf)
		p.pasteBuf = p.pasteBuf[:0]
		events = append(events, EventPaste{Text: text})
		if len(p.buf) > 0 {
			events = append(events, p.parseAvailable()...)
		}
		return events
	}
	if len(p.buf) == 0 || p.buf[0] != 0x1b {
		return nil
	}
	if len(p.buf) == 1 {
		p.buf = p.buf[:0]
		return []InputEvent{EventKey{Kind: KeyEsc}}
	}
	// Incomplete sequence timed out: emit Esc for the leading byte and parse the rest.
	p.buf = p.buf[1:]
	events = append(events, EventKey{Kind: KeyEsc})
	events = append(events, p.parseAvailable()...)
	return events
}

func (p *InputParser) Feed(data []byte) []InputEvent {
	p.buf = append(p.buf, data...)
	return p.parseAvailable()
}

func (p *InputParser) parseAvailable() []InputEvent {
	var events []InputEvent
	for {
		if p.inPaste {
			idx := bytes.Index(p.buf, []byte(pasteEndSeq))
			if idx >= 0 {
				p.pasteBuf = append(p.pasteBuf, p.buf[:idx]...)
				p.buf = p.buf[idx+len(pasteEndSeq):]
				p.inPaste = false
				text := string(p.pasteBuf)
				p.pasteBuf = p.pasteBuf[:0]
				events = append(events, EventPaste{Text: text})
				continue
			}
			// Keep up to len(pasteEndSeq)-1 trailing bytes in p.buf in case pasteEndSeq spans reads.
			keep := len(pasteEndSeq) - 1
			if len(p.buf) > keep {
				take := len(p.buf) - keep
				p.pasteBuf = append(p.pasteBuf, p.buf[:take]...)
				p.buf = append(p.buf[:0], p.buf[take:]...)
			}
			return events
		}

		if len(p.buf) == 0 {
			return events
		}

		b := p.buf[0]
		if b == 0x1b {
			if len(p.buf) == 1 {
				return events
			}
			next := p.buf[1]
			if next == 0x1b {
				p.buf = p.buf[1:]
				events = append(events, EventKey{Kind: KeyEsc})
				continue
			}
			if next == '[' {
				if bytes.HasPrefix(p.buf, []byte(pasteStartSeq)) {
					p.buf = p.buf[len(pasteStartSeq):]
					p.inPaste = true
					continue
				}
				if len(pasteStartSeq) > len(p.buf) && strings.HasPrefix(pasteStartSeq, string(p.buf)) {
					return events
				}
				ev, consumed, wait := parseCSI(p.buf)
				if wait {
					return events
				}
				p.buf = p.buf[consumed:]
				if ev != nil {
					events = append(events, ev)
				}
				continue
			}
			if next == 'O' {
				if len(p.buf) < 3 {
					return events
				}
				final := p.buf[2]
				p.buf = p.buf[3:]
				switch final {
				case 'A':
					events = append(events, EventKey{Kind: KeyUp})
				case 'B':
					events = append(events, EventKey{Kind: KeyDown})
				case 'C':
					events = append(events, EventKey{Kind: KeyRight})
				case 'D':
					events = append(events, EventKey{Kind: KeyLeft})
				}
				continue
			}
			if next == ']' || next == '_' {
				ev, consumed, wait := parseStringSeq(p.buf)
				if wait {
					return events
				}
				p.buf = p.buf[consumed:]
				if ev != nil {
					events = append(events, ev)
				}
				continue
			}

			// Alt + rune or Alt + control char.
			if !utf8.FullRune(p.buf[1:]) {
				return events
			}
			r, size := utf8.DecodeRune(p.buf[1:])
			p.buf = p.buf[1+size:]
			if r == 0x7f || r == 0x08 {
				events = append(events, EventKey{Kind: KeyBackspace, Mods: Modifiers{Alt: true}})
			} else if r >= 0x20 {
				events = append(events, EventKey{Kind: KeyRune, Rune: r, Mods: Modifiers{Alt: true}})
			}
			continue
		}

		switch {
		case b == '\r' || b == '\n':
			p.buf = p.buf[1:]
			events = append(events, EventKey{Kind: KeyEnter})
		case b == '\t':
			p.buf = p.buf[1:]
			events = append(events, EventKey{Kind: KeyTab})
		case b == 0x7f || b == 0x08:
			p.buf = p.buf[1:]
			events = append(events, EventKey{Kind: KeyBackspace})
		case b >= 0x01 && b <= 0x1a:
			p.buf = p.buf[1:]
			r := rune('a' + (b - 1))
			events = append(events, EventKey{Kind: KeyCtrl, Rune: r, Mods: Modifiers{Ctrl: true}})
		case b < 0x20:
			p.buf = p.buf[1:]
		default:
			if !utf8.FullRune(p.buf) {
				return events
			}
			r, size := utf8.DecodeRune(p.buf)
			p.buf = p.buf[size:]
			events = append(events, EventKey{Kind: KeyRune, Rune: r})
		}
	}
}

func parseCSI(buf []byte) (ev InputEvent, consumed int, wait bool) {
	// buf starts with "\x1b["
	i := 2
	for i < len(buf) && buf[i] >= 0x20 && buf[i] <= 0x3f {
		i++
	}
	if i >= len(buf) {
		if len(buf) > 64 {
			return nil, len(buf), false
		}
		return nil, 0, true
	}
	final := buf[i]
	consumed = i + 1
	if final < 0x40 || final > 0x7e {
		return nil, consumed, false
	}
	params := string(buf[2:i])

	// SGR mouse: \x1b[<Cb;Cx;CyM or m
	if strings.HasPrefix(params, "<") && (final == 'M' || final == 'm') {
		ev := parseSGRMouse(params[1:], final)
		return ev, consumed, false
	}

	// Cell pixel size reply: \x1b[6;height;widtht
	if final == 't' && strings.HasPrefix(params, "6;") {
		parts := strings.Split(params, ";")
		if len(parts) >= 3 {
			h, errH := strconv.Atoi(parts[1])
			w, errW := strconv.Atoi(parts[2])
			if errH == nil && errW == nil && w > 0 && h > 0 {
				return EventCellSize{WidthPx: w, HeightPx: h}, consumed, false
			}
		}
		return nil, consumed, false
	}

	switch final {
	case 'A':
		return EventKey{Kind: KeyUp, Mods: parseCSIMods(params)}, consumed, false
	case 'B':
		return EventKey{Kind: KeyDown, Mods: parseCSIMods(params)}, consumed, false
	case 'C':
		return EventKey{Kind: KeyRight, Mods: parseCSIMods(params)}, consumed, false
	case 'D':
		return EventKey{Kind: KeyLeft, Mods: parseCSIMods(params)}, consumed, false
	case 'Z':
		return EventKey{Kind: KeyTab, Mods: Modifiers{Shift: true}}, consumed, false
	case '~':
		parts := strings.Split(params, ";")
		code, _ := strconv.Atoi(parts[0])
		mods := parseCSIMods(params)
		if code == 3 {
			return EventKey{Kind: KeyDelete, Mods: mods}, consumed, false
		}
		return nil, consumed, false
	case 'u':
		return parseCSIU(params), consumed, false
	}
	return nil, consumed, false
}

func parseCSIMods(params string) Modifiers {
	parts := strings.Split(params, ";")
	if len(parts) < 2 {
		return Modifiers{}
	}
	modPart := strings.Split(parts[1], ":")[0]
	m, err := strconv.Atoi(modPart)
	if err != nil || m <= 1 {
		return Modifiers{}
	}
	bits := m - 1
	return Modifiers{
		Shift: bits&1 != 0,
		Alt:   bits&2 != 0,
		Ctrl:  bits&4 != 0,
	}
}

func parseCSIU(params string) InputEvent {
	parts := strings.Split(params, ";")
	if len(parts) == 0 {
		return nil
	}
	// Ignore Kitty key-release events encoded as <key>;<mods>:3u
	if len(parts) >= 2 {
		sub := strings.Split(parts[1], ":")
		if len(sub) >= 2 && sub[1] == "3" {
			return nil
		}
	}
	keyPart := strings.Split(parts[0], ":")[0]
	cp, err := strconv.Atoi(keyPart)
	if err != nil {
		return nil
	}
	mods := parseCSIMods(params)
	switch cp {
	case 13:
		return EventKey{Kind: KeyEnter, Mods: mods}
	case 27:
		return EventKey{Kind: KeyEsc, Mods: mods}
	case 9:
		return EventKey{Kind: KeyTab, Mods: mods}
	case 127, 8:
		return EventKey{Kind: KeyBackspace, Mods: mods}
	}
	if cp >= 32 && utf8.ValidRune(rune(cp)) {
		r := rune(cp)
		if mods.Ctrl && r >= 'a' && r <= 'z' {
			return EventKey{Kind: KeyCtrl, Rune: r, Mods: mods}
		}
		if mods.Ctrl && r >= 'A' && r <= 'Z' {
			return EventKey{Kind: KeyCtrl, Rune: r + ('a' - 'A'), Mods: mods}
		}
		if mods.Shift && r >= 'a' && r <= 'z' {
			r = r - ('a' - 'A')
		}
		return EventKey{Kind: KeyRune, Rune: r, Mods: mods}
	}
	return nil
}

func parseSGRMouse(params string, final byte) InputEvent {
	parts := strings.Split(params, ";")
	if len(parts) != 3 {
		return nil
	}
	cb, err1 := strconv.Atoi(parts[0])
	cx, err2 := strconv.Atoi(parts[1])
	cy, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return nil
	}
	mods := Modifiers{
		Shift: cb&4 != 0,
		Alt:   cb&8 != 0,
		Ctrl:  cb&16 != 0,
	}

	if cb&64 != 0 {
		var act MouseAction
		switch cb & 3 {
		case 0:
			act = MouseWheelUp
		case 1:
			act = MouseWheelDown
		case 2:
			act = MouseWheelLeft
		default:
			act = MouseWheelRight
		}
		return EventMouse{Action: act, Button: ButtonNone, Col: cx, Row: cy, Mods: mods}
	}

	var btn MouseButton
	switch cb & 3 {
	case 0:
		btn = ButtonLeft
	case 1:
		btn = ButtonMiddle
	case 2:
		btn = ButtonRight
	default:
		btn = ButtonNone
	}

	var act MouseAction
	switch {
	case final == 'm':
		act = MouseRelease
	case cb&32 != 0:
		if btn == ButtonNone {
			act = MouseMove
		} else {
			act = MouseDrag
		}
	default:
		if btn == ButtonNone {
			act = MouseRelease
		} else {
			act = MousePress
		}
	}
	return EventMouse{Action: act, Button: btn, Col: cx, Row: cy, Mods: mods}
}

func parseStringSeq(buf []byte) (ev InputEvent, consumed int, wait bool) {
	// buf starts with \x1b] (OSC) or \x1b_ (APC)
	kind := buf[1]
	for i := 2; i < len(buf); i++ {
		if buf[i] == 0x07 {
			body := string(buf[2:i])
			return decodeStringSeq(kind, body), i + 1, false
		}
		if buf[i] == 0x1b {
			if i+1 >= len(buf) {
				return nil, 0, true
			}
			if buf[i+1] == '\\' {
				body := string(buf[2:i])
				return decodeStringSeq(kind, body), i + 2, false
			}
		}
	}
	if len(buf) > 8192 {
		return nil, len(buf), false
	}
	return nil, 0, true
}

func decodeStringSeq(kind byte, body string) InputEvent {
	if kind != ']' {
		return nil
	}
	if !strings.HasPrefix(body, "11;") {
		return nil
	}
	spec := strings.TrimSpace(body[3:])
	r, g, b, ok := parseOSCRGB(spec)
	if !ok {
		return nil
	}
	return EventBackground{R: r, G: g, B: b}
}

func parseOSCRGB(spec string) (uint8, uint8, uint8, bool) {
	if strings.HasPrefix(spec, "rgb:") {
		parts := strings.Split(spec[4:], "/")
		if len(parts) != 3 {
			return 0, 0, 0, false
		}
		c0, ok0 := parseHexChannel(parts[0])
		c1, ok1 := parseHexChannel(parts[1])
		c2, ok2 := parseHexChannel(parts[2])
		if !ok0 || !ok1 || !ok2 {
			return 0, 0, 0, false
		}
		return c0, c1, c2, true
	}
	if r, g, b, ok := ParseHexColor(spec); ok {
		return r, g, b, true
	}
	return 0, 0, 0, false
}

func parseHexChannel(s string) (uint8, bool) {
	if len(s) == 0 || len(s) > 4 {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 16, 16)
	if err != nil {
		return 0, false
	}
	switch len(s) {
	case 1:
		return uint8(v * 17), true
	case 2:
		return uint8(v), true
	case 3:
		return uint8(v >> 4), true
	case 4:
		return uint8(v >> 8), true
	}
	return 0, false
}

func ParseHexColor(css string) (uint8, uint8, uint8, bool) {
	s := strings.TrimSpace(css)
	if !strings.HasPrefix(s, "#") {
		return 0, 0, 0, false
	}
	hexPart := s[1:]
	switch len(hexPart) {
	case 3, 4:
		r, okR := parseHexChannel(hexPart[0:1])
		g, okG := parseHexChannel(hexPart[1:2])
		b, okB := parseHexChannel(hexPart[2:3])
		return r, g, b, okR && okG && okB
	case 6, 8:
		r, okR := parseHexChannel(hexPart[0:2])
		g, okG := parseHexChannel(hexPart[2:4])
		b, okB := parseHexChannel(hexPart[4:6])
		return r, g, b, okR && okG && okB
	default:
		return 0, 0, 0, false
	}
}
