package main

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"fmt"
	"image"
	"io"
	"strconv"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/ultraviolet/screen"
)

const (
	kittyChunkSize = 4096
	KittyDeleteAll = "\x1b_Ga=d,d=a,q=2\x1b\\"
)

type KittyPresenter struct {
	nextID int
	prevID int
	zbuf   bytes.Buffer
	zw     *zlib.Writer
	b64    []byte
	out    bytes.Buffer
}

// Encode writes Kitty graphics transmission chunks directly instead of
// charmbracelet/x/ansi/kitty.EncodeGraphics (charmbracelet/x#1016).
// DECSC/DECRC (\x1b7 ... \x1b8) preserves TerminalScreen's cursor coordinates
// across \x1b[H so subsequent relative status-row cursor moves stay aligned.
func (p *KittyPresenter) Encode(w io.Writer, img *image.RGBA, cols, canvasRows int) error {
	if p.nextID == 0 {
		p.nextID = 1
	}
	cols = max(1, cols)
	canvasRows = max(1, canvasRows)
	imgW := img.Rect.Dx()
	imgH := img.Rect.Dy()

	p.zbuf.Reset()
	if p.zw == nil {
		zw, err := zlib.NewWriterLevel(&p.zbuf, zlib.BestSpeed)
		if err != nil {
			return err
		}
		p.zw = zw
	} else {
		p.zw.Reset(&p.zbuf)
	}

	rowBytes := imgW * 4
	if img.Stride == rowBytes {
		if _, err := p.zw.Write(img.Pix[:rowBytes*imgH]); err != nil {
			return err
		}
	} else {
		for y := 0; y < imgH; y++ {
			off := y * img.Stride
			if _, err := p.zw.Write(img.Pix[off : off+rowBytes]); err != nil {
				return err
			}
		}
	}
	if err := p.zw.Close(); err != nil {
		return err
	}

	compressed := p.zbuf.Bytes()
	encLen := base64.StdEncoding.EncodedLen(len(compressed))
	if cap(p.b64) < encLen {
		p.b64 = make([]byte, encLen)
	} else {
		p.b64 = p.b64[:encLen]
	}
	base64.StdEncoding.Encode(p.b64, compressed)

	newID := p.nextID
	oldID := p.prevID

	p.out.Reset()
	p.out.Grow(encLen + 256)
	p.out.WriteString("\x1b7\x1b[H")

	payload := p.b64
	first := true
	for {
		chunk := payload
		more := 0
		if len(chunk) > kittyChunkSize {
			chunk = payload[:kittyChunkSize]
			payload = payload[kittyChunkSize:]
			more = 1
		} else {
			payload = nil
		}

		if first {
			first = false
			p.out.WriteString("\x1b_Ga=T,f=32,o=z,s=")
			p.out.WriteString(strconv.Itoa(imgW))
			p.out.WriteString(",v=")
			p.out.WriteString(strconv.Itoa(imgH))
			p.out.WriteString(",i=")
			p.out.WriteString(strconv.Itoa(newID))
			p.out.WriteString(",c=")
			p.out.WriteString(strconv.Itoa(cols))
			p.out.WriteString(",r=")
			p.out.WriteString(strconv.Itoa(canvasRows))
			p.out.WriteString(",C=1,q=2,m=")
			p.out.WriteString(strconv.Itoa(more))
			p.out.WriteByte(';')
		} else {
			p.out.WriteString("\x1b_Gm=")
			p.out.WriteString(strconv.Itoa(more))
			p.out.WriteByte(';')
		}
		p.out.Write(chunk)
		p.out.WriteString("\x1b\\")

		if more == 0 {
			break
		}
	}

	if oldID != 0 && oldID != newID {
		p.out.WriteString("\x1b_Ga=d,d=I,i=")
		p.out.WriteString(strconv.Itoa(oldID))
		p.out.WriteString(",q=2\x1b\\")
	}
	p.out.WriteString("\x1b8")

	p.prevID = newID
	if newID == 1 {
		p.nextID = 2
	} else {
		p.nextID = 1
	}

	_, err := w.Write(p.out.Bytes())
	return err
}

func PresentFrame(scr *uv.TerminalScreen, presenter *KittyPresenter, app *App, img *image.RGBA) error {
	cols := max(1, app.Cols)
	rows := max(2, app.Rows)
	if b := scr.Bounds(); b.Dx() != cols || b.Dy() != rows {
		scr.Resize(cols, rows)
		screen.Clear(scr)
	}
	app.DrawStatus(scr)
	scr.Render()
	if err := presenter.Encode(scr, img, cols, rows-1); err != nil {
		return err
	}
	return scr.Flush()
}

func OSC52Copy(text string) string {
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	return fmt.Sprintf("\x1b]52;c;%s\x1b\\", encoded)
}
