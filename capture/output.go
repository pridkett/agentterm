package capture

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"image/png"
	"math"
	"os"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

func writePNG(path string, img image.Image) error {
	var b bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, img); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

func readPNG(path string) (image.Image, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return img, nil
}

// Sheet lays the frames out in a grid no wider than width pixels (default
// 1600), each labelled with its index and time. Frames equal to the one
// before are greyed; changed areas are outlined.
func (c *Capture) Sheet(width int) *image.RGBA {
	if width <= 0 {
		width = 1600
	}
	n := len(c.Frames)
	cols := min(n, max(1, int(math.Ceil(math.Sqrt(float64(n)*1.5)))))
	gap, label := 6, 16
	thumbW := min(c.Width, (width-gap*(cols+1))/cols)
	scale := float64(thumbW) / float64(max(c.Width, 1))
	thumbH := max(1, int(float64(c.Height)*scale))
	rows := (n + cols - 1) / cols
	sheet := image.NewRGBA(image.Rect(0, 0, gap+cols*(thumbW+gap), gap+rows*(thumbH+label+gap)))
	draw.Draw(sheet, sheet.Bounds(), image.NewUniform(color.RGBA{24, 24, 28, 255}), image.Point{}, draw.Src)
	for i, f := range c.Frames {
		x := gap + (i%cols)*(thumbW+gap)
		y := gap + (i/cols)*(thumbH+label+gap)
		cell := image.Rect(x, y+label, x+thumbW, y+label+thumbH)
		xdraw.ApproxBiLinear.Scale(sheet, cell, f.Image, f.Image.Bounds(), draw.Src, nil)
		text := fmt.Sprintf("#%d %dms", f.Index, f.AtMS)
		ink := color.RGBA{230, 230, 230, 255}
		switch {
		case f.Same:
			text += " same"
			ink = color.RGBA{120, 120, 120, 255}
			shade(sheet, cell)
		case f.Change != nil:
			text += fmt.Sprintf(" %.1f%%", f.Change.Percent)
			ink = color.RGBA{255, 214, 0, 255}
			for _, r := range f.Change.Regions {
				rr := r.Image()
				scaled := image.Rect(int(float64(rr.Min.X)*scale), int(float64(rr.Min.Y)*scale),
					int(math.Ceil(float64(rr.Max.X)*scale)), int(math.Ceil(float64(rr.Max.Y)*scale))).Add(cell.Min)
				outline(sheet, scaled.Inset(-1).Intersect(cell), color.RGBA{255, 214, 0, 255})
			}
		}
		drawText(sheet, x, y+12, text, ink)
	}
	return sheet
}

func shade(img *image.RGBA, r image.Rectangle) {
	draw.Draw(img, r, image.NewUniform(color.RGBA{0, 0, 0, 140}), image.Point{}, draw.Over)
}

func drawText(img draw.Image, x, y int, text string, c color.Color) {
	d := font.Drawer{Dst: img, Src: image.NewUniform(c), Face: basicfont.Face7x13, Dot: fixed.P(x, y)}
	d.DrawString(text)
}

// writeGIF encodes the frames at their recorded timing, merging repeats.
func (c *Capture) writeGIF(path string) error {
	var out gif.GIF
	pal := append(palette.WebSafe[:len(palette.WebSafe):len(palette.WebSafe)], color.RGBA{24, 24, 28, 255})
	for i, f := range c.Frames {
		end := c.DurationMS + int64(1000/c.FPS)
		if i+1 < len(c.Frames) {
			end = c.Frames[i+1].AtMS
		}
		delay := max(2, int((end-f.AtMS+5)/10)) // hundredths of a second
		if f.Same && len(out.Image) > 0 {
			out.Delay[len(out.Delay)-1] += delay
			continue
		}
		b := f.Image.Bounds()
		p := image.NewPaletted(image.Rect(0, 0, b.Dx(), b.Dy()), pal)
		draw.FloydSteinberg.Draw(p, p.Bounds(), f.Image, b.Min)
		out.Image = append(out.Image, p)
		out.Delay = append(out.Delay, delay)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, &out); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}
