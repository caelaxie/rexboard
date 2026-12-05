package main

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
)

func sampleBoardForRender() Board {
	b := NewBoard()

	rect := NewElement("rectangle", 40, 40, "#1e1e1e")
	rect.ID = "box1"
	rect.Seed = 101
	rect.Width = 180
	rect.Height = 90
	rect.BackgroundColor = "#1971c2"
	rect.FillStyle = "hachure"

	label := NewElement("text", 80, 70, "#1e1e1e")
	label.ID = "lbl1"
	label.Seed = 102
	label.Text = "API Gateway"
	label.FontSize = 20
	label.ContainerID = "box1"

	ellipse := NewElement("ellipse", 340, 45, "#2f9e44")
	ellipse.ID = "ell1"
	ellipse.Seed = 103
	ellipse.Width = 150
	ellipse.Height = 80
	ellipse.BackgroundColor = "#b2f2bb"
	ellipse.FillStyle = "solid"

	diamond := NewElement("diamond", 200, 210, "#f08c00")
	diamond.ID = "dia1"
	diamond.Seed = 104
	diamond.Width = 140
	diamond.Height = 90
	diamond.StrokeStyle = "dashed"

	arrow := NewElement("arrow", 220, 85, "#e03131")
	arrow.ID = "arr1"
	arrow.Seed = 105
	arrow.Points = []Point{{X: 0, Y: 0}, {X: 120, Y: 0}}
	arrow.StartBinding = &Binding{ElementID: "box1", Gap: 4}
	arrow.EndBinding = &Binding{ElementID: "ell1", Gap: 4}

	line := NewElement("line", 60, 220, "#9c36b5")
	line.ID = "lin1"
	line.Seed = 106
	line.Points = []Point{{X: 0, Y: 0}, {X: 110, Y: 35}}

	pen := NewElement("freedraw", 60, 300, "#1e1e1e")
	pen.ID = "pen1"
	pen.Seed = 107
	pen.Points = []Point{{X: 0, Y: 0}, {X: 25, Y: -15}, {X: 55, Y: 10}, {X: 90, Y: -5}}

	note := NewElement("text", 370, 230, "#1e1e1e")
	note.ID = "txt1"
	note.Seed = 108
	note.Text = "Queue worker\n2 replicas"
	note.FontSize = 18

	unknown := NewElement("embeddable", 380, 310, "#1e1e1e")
	unknown.ID = "unk1"
	unknown.Seed = 109
	unknown.Width = 110
	unknown.Height = 50

	b.Elements = []Element{rect, label, ellipse, diamond, arrow, line, pen, note, unknown}
	b.RecenterLabel("box1")
	b.Relink()
	return b
}

func TestExportIsDeterministicForFixedSeedAndNonEmpty(t *testing.T) {
	board := sampleBoardForRender()
	dir := t.TempDir()
	out1 := filepath.Join(dir, "out1.png")
	out2 := filepath.Join(dir, "out2.png")

	if err := ExportPNG(board, out1); err != nil {
		t.Fatalf("ExportPNG 1: %v", err)
	}
	if err := ExportPNG(board, out2); err != nil {
		t.Fatalf("ExportPNG 2: %v", err)
	}

	b1, err := os.ReadFile(out1)
	if err != nil {
		t.Fatalf("ReadFile out1: %v", err)
	}
	b2, err := os.ReadFile(out2)
	if err != nil {
		t.Fatalf("ReadFile out2: %v", err)
	}
	if len(b1) == 0 {
		t.Fatalf("exported PNG is empty")
	}
	if !bytes.Equal(b1, b2) {
		t.Fatalf("exports with identical seeds differed (%d vs %d bytes)", len(b1), len(b2))
	}

	img, err := png.Decode(bytes.NewReader(b1))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	bounds := img.Bounds()
	if bounds.Dx() < 200 || bounds.Dy() < 200 {
		t.Fatalf("unexpected image dimensions %dx%d", bounds.Dx(), bounds.Dy())
	}

	nonPaperPixels := 0
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if r != 0xffff || g != 0xffff || b != 0xffff {
				nonPaperPixels++
			}
		}
	}
	if nonPaperPixels < 500 {
		t.Fatalf("expected visible strokes/fills/text, found only %d non-white pixels", nonPaperPixels)
	}
}

func TestDarkThemeRendersDefaultInkLightOnDarkPaper(t *testing.T) {
	board := NewBoard()
	rect := NewElement("rectangle", 20, 20, "#000000")
	rect.ID = "r1"
	rect.Seed = 42
	rect.Width = 120
	rect.Height = 80
	board.Elements = []Element{rect}

	var renderer CanvasRenderer
	theme := DarkTheme()
	img := renderer.Render(board, DefaultView(), theme, 200, 140, RenderOverlay{})

	lightPixels := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i] > 180 && img.Pix[i+1] > 180 && img.Pix[i+2] > 180 {
			lightPixels++
		}
	}
	if lightPixels < 50 {
		t.Fatalf("expected light ink pixels on dark paper, got %d", lightPixels)
	}
}

func BenchmarkRender1600x900(b *testing.B) {
	board := sampleBoardForRender()
	var renderer CanvasRenderer
	theme := DarkTheme()
	view := DefaultView()
	overlay := RenderOverlay{
		Selected:         map[string]bool{"box1": true},
		SingleSelectedID: "box1",
	}
	renderer.Render(board, view, theme, 1600, 900, overlay)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		img := renderer.Render(board, view, theme, 1600, 900, overlay)
		if len(img.Pix) != 1600*900*4 {
			b.Fatalf("unexpected pix size %d", len(img.Pix))
		}
	}
}

func newTestTerminalScreen(w *bytes.Buffer) *uv.TerminalScreen {
	scr := uv.NewTerminalScreen(w, uv.Environ{"TERM=xterm-kitty", "COLORTERM=truecolor"})
	scr.SetColorProfile(colorprofile.TrueColor)
	scr.EnterAltScreen()
	scr.HideCursor()
	scr.SetSynchronizedUpdates(true)
	_ = scr.Flush()
	w.Reset()
	return scr
}

func TestPresentFrameSynchronizesUVStatusRowAndDoubleBufferedKittyImage(t *testing.T) {
	board := sampleBoardForRender()
	var renderer CanvasRenderer
	img := renderer.Render(board, DefaultView(), DarkTheme(), 320, 200, RenderOverlay{})

	app := NewApp("/tmp/frame.excalidraw", board, "")
	app.Cols, app.Rows = 80, 24
	app.Status = "status one"

	var out bytes.Buffer
	scr := newTestTerminalScreen(&out)
	var presenter KittyPresenter

	if err := PresentFrame(scr, &presenter, app, img); err != nil {
		t.Fatalf("PresentFrame 1: %v", err)
	}
	frame1 := append([]byte(nil), out.Bytes()...)
	out.Reset()

	app.Status = "status two"
	if err := PresentFrame(scr, &presenter, app, img); err != nil {
		t.Fatalf("PresentFrame 2: %v", err)
	}
	frame2 := append([]byte(nil), out.Bytes()...)
	out.Reset()

	if !bytes.HasPrefix(frame1, []byte("\x1b[?2026h")) || !bytes.HasSuffix(frame1, []byte("\x1b8\x1b[?2026l")) {
		t.Fatalf("frame 1 missing synchronized wrapper or cursor restore: head=%q tail=%q",
			frame1[:min(len(frame1), 32)], frame1[max(0, len(frame1)-32):])
	}
	idxClear1 := bytes.Index(frame1, []byte("\x1b[2J"))
	idxStatus1 := bytes.Index(frame1, []byte("status one"))
	idxKitty1 := bytes.Index(frame1, []byte("\x1b7\x1b[H\x1b_Ga=T,f=32,o=z,s=320,v=200,i=1,c=80,r=23,C=1,q=2,"))
	if idxClear1 < 0 || idxStatus1 <= idxClear1 || idxKitty1 <= idxStatus1 {
		t.Fatalf("frame 1 must clear, paint uv status row, then place Kitty image (clear=%d status=%d kitty=%d)",
			idxClear1, idxStatus1, idxKitty1)
	}
	if bytes.Contains(frame1, []byte("a=d,d=I")) {
		t.Fatalf("frame 1 should not delete a previous image")
	}

	if bytes.Contains(frame2, []byte("\x1b[2J")) {
		t.Fatalf("steady-state frame 2 must not clear the screen")
	}
	idxPlace2 := bytes.Index(frame2, []byte("a=T,f=32,o=z,s=320,v=200,i=2,c=80,r=23"))
	idxDel1 := bytes.Index(frame2, []byte("\x1b_Ga=d,d=I,i=1,q=2\x1b\\"))
	if idxPlace2 < 0 || idxDel1 <= idxPlace2 {
		t.Fatalf("frame 2 must place i=2 before deleting i=1 (place=%d, del=%d)", idxPlace2, idxDel1)
	}

	app.Cols, app.Rows = 100, 30
	if err := PresentFrame(scr, &presenter, app, img); err != nil {
		t.Fatalf("PresentFrame resize: %v", err)
	}
	frameResize := out.Bytes()
	if cell := scr.CellAt(1, 23); cell != nil && cell.Content != " " && cell.Content != "" {
		t.Fatalf("expected old status row y=23 cleared after resize to 30 rows, got cell=%+v", cell)
	}
	if cell := scr.CellAt(1, 29); cell == nil || cell.Content != "[" {
		t.Fatalf("expected new status row at y=29, got cell=%+v", cell)
	}
	idxClearR := bytes.Index(frameResize, []byte("\x1b[2J"))
	idxPlaceR := bytes.Index(frameResize, []byte("a=T,f=32,o=z,s=320,v=200,i=1,c=100,r=29"))
	if idxClearR < 0 || idxPlaceR <= idxClearR {
		t.Fatalf("resize frame must clear before placing resized Kitty image (clear=%d place=%d)", idxClearR, idxPlaceR)
	}
}

func BenchmarkKittyPresent1600x900(b *testing.B) {
	board := sampleBoardForRender()
	var renderer CanvasRenderer
	img := renderer.Render(board, DefaultView(), DarkTheme(), 1600, 900, RenderOverlay{})
	app := NewApp("/tmp/bench.excalidraw", board, "")
	app.Cols, app.Rows = 200, 57
	app.Status = "status"

	var sink bytes.Buffer
	scr := newTestTerminalScreen(&sink)
	var presenter KittyPresenter
	_ = PresentFrame(scr, &presenter, app, img)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sink.Reset()
		if err := PresentFrame(scr, &presenter, app, img); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFullFrame1600x900(b *testing.B) {
	board := sampleBoardForRender()
	var renderer CanvasRenderer
	var presenter KittyPresenter
	app := NewApp("/tmp/bench.excalidraw", board, "")
	app.Cols, app.Rows = 200, 57
	app.Selected["box1"] = true
	overlay := app.BuildOverlay()

	var sink bytes.Buffer
	scr := newTestTerminalScreen(&sink)
	img := renderer.Render(board, app.View, app.Theme, 1600, 900, overlay)
	_ = PresentFrame(scr, &presenter, app, img)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sink.Reset()
		img := renderer.Render(board, app.View, app.Theme, 1600, 900, overlay)
		if err := PresentFrame(scr, &presenter, app, img); err != nil {
			b.Fatal(err)
		}
		if sink.Len() == 0 {
			b.Fatal("empty frame")
		}
	}
}

func sampleBoard200Elements() Board {
	b := NewBoard()
	b.Elements = make([]Element, 0, 200)
	shapeTypes := [4]string{"rectangle", "ellipse", "diamond", "rectangle"}
	seed := int64(1000)

	for row := 0; row < 8; row++ {
		for col := 0; col < 8; col++ {
			idx := row*8 + col
			kind := shapeTypes[idx%len(shapeTypes)]
			stroke := PaletteColors[idx%len(PaletteColors)]
			x := 28.0 + float64(col)*192.0
			y := 20.0 + float64(row)*106.0

			shape := NewElement(kind, x, y, stroke)
			shape.ID = "node-" + itoa2(idx)
			shape.Seed = seed
			seed++
			shape.Width = 124
			shape.Height = 54
			switch idx % 3 {
			case 0:
				shape.BackgroundColor = FillColorForStroke(stroke)
				shape.FillStyle = "hachure"
			case 1:
				shape.BackgroundColor = FillColorForStroke(stroke)
				shape.FillStyle = "solid"
			default:
				if kind == "diamond" {
					shape.StrokeStyle = "dashed"
				}
			}
			b.Elements = append(b.Elements, shape)

			lbl := NewElement("text", x+16, y+16, stroke)
			lbl.ID = "lbl-" + itoa2(idx)
			lbl.Seed = seed
			seed++
			lbl.Text = "svc-" + itoa2(idx)
			lbl.FontSize = 16
			lbl.ContainerID = shape.ID
			b.Elements = append(b.Elements, lbl)
		}
	}

	for row := 0; row < 8; row++ {
		for col := 0; col < 7; col++ {
			srcIdx := row*8 + col
			dstIdx := srcIdx + 1
			sx := 28.0 + float64(col)*192.0 + 124.0
			sy := 20.0 + float64(row)*106.0 + 27.0
			arr := NewElement("arrow", sx, sy, PaletteColors[(row+col)%len(PaletteColors)])
			arr.ID = "arr-" + itoa2(row*7+col)
			arr.Seed = seed
			seed++
			arr.Points = []Point{{X: 0, Y: 0}, {X: 68, Y: 0}}
			arr.StartBinding = &Binding{ElementID: "node-" + itoa2(srcIdx), Gap: 4}
			arr.EndBinding = &Binding{ElementID: "node-" + itoa2(dstIdx), Gap: 4}
			b.Elements = append(b.Elements, arr)
		}
	}

	for i := 0; i < 8; i++ {
		ln := NewElement("line", 28.0+float64(i)*192.0+62.0, 78.0, "#9c36b5")
		ln.ID = "lin-" + itoa2(i)
		ln.Seed = seed
		seed++
		ln.StrokeStyle = "dashed"
		ln.Points = []Point{{X: 0, Y: 0}, {X: 0, Y: 44}}
		b.Elements = append(b.Elements, ln)
	}

	for i := 0; i < 4; i++ {
		pen := NewElement("freedraw", 60.0+float64(i)*380.0, 868.0, "#e03131")
		pen.ID = "pen-" + itoa2(i)
		pen.Seed = seed
		seed++
		pen.Points = []Point{
			{X: 0, Y: 0},
			{X: 24, Y: -8},
			{X: 52, Y: 6},
			{X: 84, Y: -5},
			{X: 116, Y: 4},
			{X: 144, Y: -2},
		}
		b.Elements = append(b.Elements, pen)
	}

	for i := 0; i < 4; i++ {
		note := NewElement("text", 220.0+float64(i)*360.0, 858.0, "#1e1e1e")
		note.ID = "note-" + itoa2(i)
		note.Seed = seed
		seed++
		note.Text = "cluster-" + itoa2(i) + "\nhealthy"
		note.FontSize = 14
		b.Elements = append(b.Elements, note)
	}

	for idx := 0; idx < 64; idx++ {
		b.RecenterLabel("node-" + itoa2(idx))
	}
	b.Relink()
	return b
}

func itoa2(n int) string {
	return string([]byte{'0' + byte((n/10)%10), '0' + byte(n%10)})
}

func TestSampleBoard200ElementsCount(t *testing.T) {
	b := sampleBoard200Elements()
	if got := b.ActiveCount(); got != 200 {
		t.Fatalf("expected 200 active elements, got %d", got)
	}
}

func BenchmarkRender200Elements1600x900(b *testing.B) {
	board := sampleBoard200Elements()
	var renderer CanvasRenderer
	theme := DarkTheme()
	view := DefaultView()
	overlay := RenderOverlay{
		Selected:         map[string]bool{"node-00": true},
		SingleSelectedID: "node-00",
	}
	renderer.Render(board, view, theme, 1600, 900, overlay)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		img := renderer.Render(board, view, theme, 1600, 900, overlay)
		if len(img.Pix) != 1600*900*4 {
			b.Fatalf("unexpected pix size %d", len(img.Pix))
		}
	}
}

func BenchmarkFullFrame200Elements1600x900(b *testing.B) {
	board := sampleBoard200Elements()
	var renderer CanvasRenderer
	var presenter KittyPresenter
	app := NewApp("/tmp/bench200.excalidraw", board, "")
	app.Cols, app.Rows = 200, 57
	app.Selected["node-00"] = true
	overlay := app.BuildOverlay()

	var sink bytes.Buffer
	scr := newTestTerminalScreen(&sink)
	img := renderer.Render(board, app.View, app.Theme, 1600, 900, overlay)
	_ = PresentFrame(scr, &presenter, app, img)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sink.Reset()
		img := renderer.Render(board, app.View, app.Theme, 1600, 900, overlay)
		if err := PresentFrame(scr, &presenter, app, img); err != nil {
			b.Fatal(err)
		}
		if sink.Len() == 0 {
			b.Fatal("empty frame")
		}
	}
}
