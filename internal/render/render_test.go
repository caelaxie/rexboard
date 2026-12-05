package render

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/caelaxie/rexboard/internal/board"
)

func sampleBoardForRender() board.Board {
	b := board.New()

	rect := board.NewElement("rectangle", 40, 40, "#1e1e1e")
	rect.ID = "box1"
	rect.Seed = 101
	rect.Width = 180
	rect.Height = 90
	rect.BackgroundColor = "#1971c2"
	rect.FillStyle = "hachure"

	label := board.NewElement("text", 80, 70, "#1e1e1e")
	label.ID = "lbl1"
	label.Seed = 102
	label.Text = "API Gateway"
	label.FontSize = 20
	label.ContainerID = "box1"

	ellipse := board.NewElement("ellipse", 340, 45, "#2f9e44")
	ellipse.ID = "ell1"
	ellipse.Seed = 103
	ellipse.Width = 150
	ellipse.Height = 80
	ellipse.BackgroundColor = "#b2f2bb"
	ellipse.FillStyle = "solid"

	diamond := board.NewElement("diamond", 200, 210, "#f08c00")
	diamond.ID = "dia1"
	diamond.Seed = 104
	diamond.Width = 140
	diamond.Height = 90
	diamond.StrokeStyle = "dashed"

	arrow := board.NewElement("arrow", 220, 85, "#e03131")
	arrow.ID = "arr1"
	arrow.Seed = 105
	arrow.Points = []board.Point{{X: 0, Y: 0}, {X: 120, Y: 0}}
	arrow.StartBinding = &board.Binding{ElementID: "box1", Gap: 4}
	arrow.EndBinding = &board.Binding{ElementID: "ell1", Gap: 4}

	line := board.NewElement("line", 60, 220, "#9c36b5")
	line.ID = "lin1"
	line.Seed = 106
	line.Points = []board.Point{{X: 0, Y: 0}, {X: 110, Y: 35}}

	pen := board.NewElement("freedraw", 60, 300, "#1e1e1e")
	pen.ID = "pen1"
	pen.Seed = 107
	pen.Points = []board.Point{{X: 0, Y: 0}, {X: 25, Y: -15}, {X: 55, Y: 10}, {X: 90, Y: -5}}

	note := board.NewElement("text", 370, 230, "#1e1e1e")
	note.ID = "txt1"
	note.Seed = 108
	note.Text = "Queue worker\n2 replicas"
	note.FontSize = 18

	unknown := board.NewElement("embeddable", 380, 310, "#1e1e1e")
	unknown.ID = "unk1"
	unknown.Seed = 109
	unknown.Width = 110
	unknown.Height = 50

	b.Elements = []board.Element{rect, label, ellipse, diamond, arrow, line, pen, note, unknown}
	b.RecenterLabel("box1")
	b.Relink()
	return b
}

func TestExportIsDeterministicForFixedSeedAndNonEmpty(t *testing.T) {
	b := sampleBoardForRender()
	dir := t.TempDir()
	out1 := filepath.Join(dir, "out1.png")
	out2 := filepath.Join(dir, "out2.png")

	if err := ExportPNG(b, out1); err != nil {
		t.Fatalf("ExportPNG 1: %v", err)
	}
	if err := ExportPNG(b, out2); err != nil {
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
			r, g, bl, _ := img.At(x, y).RGBA()
			if r != 0xffff || g != 0xffff || bl != 0xffff {
				nonPaperPixels++
			}
		}
	}
	if nonPaperPixels < 500 {
		t.Fatalf("expected visible strokes/fills/text, found only %d non-white pixels", nonPaperPixels)
	}
}

func TestDarkThemeRendersDefaultInkLightOnDarkPaper(t *testing.T) {
	b := board.New()
	rect := board.NewElement("rectangle", 20, 20, "#000000")
	rect.ID = "r1"
	rect.Seed = 42
	rect.Width = 120
	rect.Height = 80
	b.Elements = []board.Element{rect}

	var renderer CanvasRenderer
	theme := darkTheme()
	img := renderer.Render(b, DefaultView(), theme, 200, 140, Overlay{})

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
	bd := sampleBoardForRender()
	var renderer CanvasRenderer
	theme := darkTheme()
	view := DefaultView()
	overlay := Overlay{
		Selected:         map[string]bool{"box1": true},
		SingleSelectedID: "box1",
	}
	renderer.Render(bd, view, theme, 1600, 900, overlay)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		img := renderer.Render(bd, view, theme, 1600, 900, overlay)
		if len(img.Pix) != 1600*900*4 {
			b.Fatalf("unexpected pix size %d", len(img.Pix))
		}
	}
}

func sampleBoard200Elements() board.Board {
	b := board.New()
	b.Elements = make([]board.Element, 0, 200)
	shapeTypes := [4]string{"rectangle", "ellipse", "diamond", "rectangle"}
	seed := int64(1000)

	for row := 0; row < 8; row++ {
		for col := 0; col < 8; col++ {
			idx := row*8 + col
			kind := shapeTypes[idx%len(shapeTypes)]
			stroke := PaletteColors[idx%len(PaletteColors)]
			x := 28.0 + float64(col)*192.0
			y := 20.0 + float64(row)*106.0

			shape := board.NewElement(kind, x, y, stroke)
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

			lbl := board.NewElement("text", x+16, y+16, stroke)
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
			arr := board.NewElement("arrow", sx, sy, PaletteColors[(row+col)%len(PaletteColors)])
			arr.ID = "arr-" + itoa2(row*7+col)
			arr.Seed = seed
			seed++
			arr.Points = []board.Point{{X: 0, Y: 0}, {X: 68, Y: 0}}
			arr.StartBinding = &board.Binding{ElementID: "node-" + itoa2(srcIdx), Gap: 4}
			arr.EndBinding = &board.Binding{ElementID: "node-" + itoa2(dstIdx), Gap: 4}
			b.Elements = append(b.Elements, arr)
		}
	}

	for i := 0; i < 8; i++ {
		ln := board.NewElement("line", 28.0+float64(i)*192.0+62.0, 78.0, "#9c36b5")
		ln.ID = "lin-" + itoa2(i)
		ln.Seed = seed
		seed++
		ln.StrokeStyle = "dashed"
		ln.Points = []board.Point{{X: 0, Y: 0}, {X: 0, Y: 44}}
		b.Elements = append(b.Elements, ln)
	}

	for i := 0; i < 4; i++ {
		pen := board.NewElement("freedraw", 60.0+float64(i)*380.0, 868.0, "#e03131")
		pen.ID = "pen-" + itoa2(i)
		pen.Seed = seed
		seed++
		pen.Points = []board.Point{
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
		note := board.NewElement("text", 220.0+float64(i)*360.0, 858.0, "#1e1e1e")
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
	bd := sampleBoard200Elements()
	var renderer CanvasRenderer
	theme := darkTheme()
	view := DefaultView()
	overlay := Overlay{
		Selected:         map[string]bool{"node-00": true},
		SingleSelectedID: "node-00",
	}
	renderer.Render(bd, view, theme, 1600, 900, overlay)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		img := renderer.Render(bd, view, theme, 1600, 900, overlay)
		if len(img.Pix) != 1600*900*4 {
			b.Fatalf("unexpected pix size %d", len(img.Pix))
		}
	}
}
