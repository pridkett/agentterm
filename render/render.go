// Package render draws a terminal screen and its placed images into an RGBA
// image or PNG. Layers follow Kitty: the default background, images with a
// z-index below -1,073,741,824, backgrounds of cells that set a color, other
// images with a negative z-index, text, then the remaining images. Block elements and box drawing
// are drawn from geometry so ANSI art joins without gaps; other text uses Go
// Mono or fonts loaded with LoadFonts.
package render

import (
	"bytes"
	"cmp"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"slices"

	xdraw "golang.org/x/image/draw"

	"github.com/pridkett/agentterm/vt"
)

// Image is one placed image in screen coordinates. The kitty package fills
// these in.
type Image struct {
	Img    image.Image     // decoded source image
	Src    image.Rectangle // source rectangle within Img; empty means all of Img
	Cell   image.Point     // top-left cell (column, row), zero-based; row may be negative when scrolled partly off the top
	Offset image.Point     // pixel offset inside that cell
	Size   image.Point     // destination size in pixels; zero means the source size
	Z      int32           // z-index: < 0 draws under text, >= 0 over text; below BelowBackground also under set cell backgrounds
}

// Options control rendering.
type Options struct {
	Cursor bool            // draw the cursor (the cell's colors swapped) when the snapshot says it is visible
	Crop   image.Rectangle // cell rectangle to keep; empty means the whole screen
	Scale  float64         // 0 or 1 means unscaled; e.g. 0.5 halves width and height
	Fonts  *Fonts          // nil means DefaultFonts
}

// Render draws the snapshot and images. The result is Cols*CellSize.X by
// Rows*CellSize.Y pixels before cropping and scaling, with its origin at
// (0, 0). Output depends only on the inputs.
func Render(s vt.Snapshot, images []Image, o Options) *image.RGBA {
	cell := s.CellSize
	if cell.X <= 0 || cell.Y <= 0 {
		cell = image.Pt(10, 20)
	}
	fonts := o.Fonts
	if fonts == nil {
		fonts = DefaultFonts()
	}
	dst := image.NewRGBA(image.Rect(0, 0, s.Cols*cell.X, s.Rows*cell.Y))

	cur := image.Pt(-1, -1)
	if o.Cursor && s.CursorVisible {
		cur = image.Pt(s.Cursor.X, s.Cursor.Y)
		if row := cellRow(s, cur.Y); cur.X > 0 && cur.X < len(row) && row[cur.X].Width == 0 && row[cur.X-1].Width == 2 {
			cur.X-- // on the right half of a wide character
		}
	}

	type text struct {
		c      vt.Cell
		r      image.Rectangle
		cells  int
		fg, bg color.RGBA
	}
	texts := make([]text, 0, s.Cols*s.Rows)
	type fill struct {
		r  image.Rectangle
		bg color.RGBA
	}
	var opaque []fill // cell backgrounds drawn over below-background images
	fillRGBA(dst, image.Rect(0, 0, s.Cols*cell.X, s.Rows*cell.Y), DefaultBg)
	for y := range s.Rows {
		row := cellRow(s, y)
		for x := 0; x < s.Cols; x++ {
			var c vt.Cell
			if x < len(row) {
				c = row[x]
			}
			cells := 1
			if c.Width == 2 && x+1 < s.Cols {
				cells = 2
			}
			fg, bg := cellColors(c, x == cur.X && y == cur.Y)
			r := image.Rect(x*cell.X, y*cell.Y, (x+cells)*cell.X, (y+1)*cell.Y)
			// Only a set background color, reverse video or the cursor is
			// opaque over images below the background layer.
			if c.Bg.Kind != vt.DefaultColor || (c.Attr&vt.Reverse != 0) != (x == cur.X && y == cur.Y) {
				opaque = append(opaque, fill{r, bg})
			} else if bg != DefaultBg {
				fillRGBA(dst, r, bg)
			}
			if c.Attr&vt.Hidden == 0 && (!c.Blank() || c.Attr&(vt.Underline|vt.Strike) != 0) {
				texts = append(texts, text{c, r, cells, fg, bg})
			}
			x += cells - 1
		}
	}

	ordered := slices.Clone(images)
	slices.SortStableFunc(ordered, func(a, b Image) int { return cmp.Compare(a.Z, b.Z) })
	find := func(z int32) int {
		i, _ := slices.BinarySearchFunc(ordered, z, func(im Image, z int32) int { return cmp.Compare(im.Z, z) })
		return i
	}
	under, split := find(BelowBackground), find(0)
	for _, im := range ordered[:under] {
		drawImage(dst, im, cell)
	}
	for _, f := range opaque {
		fillRGBA(dst, f.r, f.bg)
	}
	for _, im := range ordered[under:split] {
		drawImage(dst, im, cell)
	}

	fonts.mu.Lock()
	fs, err := fonts.faceSet(cell)
	fonts.mu.Unlock()
	for _, t := range texts {
		src := image.NewUniform(t.fg)
		if !t.c.Blank() {
			if m := fonts.mask(t.c.Text, style(t.c.Attr), t.cells, cell); m != nil {
				draw.DrawMask(dst, t.r, src, image.Point{}, m, image.Point{}, draw.Over)
			}
		}
		if err != nil {
			continue
		}
		if t.c.Attr&vt.Underline != 0 {
			y := t.r.Min.Y + fs.underline
			fillRGBA(dst, image.Rect(t.r.Min.X, y, t.r.Max.X, y+fs.thick), t.fg)
		}
		if t.c.Attr&vt.Strike != 0 {
			y := t.r.Min.Y + fs.strike
			fillRGBA(dst, image.Rect(t.r.Min.X, y, t.r.Max.X, y+fs.thick), t.fg)
		}
	}

	for _, im := range ordered[split:] {
		drawImage(dst, im, cell)
	}
	return cropScale(dst, o.Crop, o.Scale, cell, s.Cols, s.Rows)
}

// BelowBackground is the z-index under which Kitty draws an image beneath
// cells that set a background color, not only beneath text.
const BelowBackground = -1 << 30

func cellRow(s vt.Snapshot, y int) []vt.Cell {
	if y >= 0 && y < len(s.Cells) {
		return s.Cells[y]
	}
	return nil
}

func style(a vt.Attr) uint8 {
	var st uint8
	if a&vt.Bold != 0 {
		st |= styleBold
	}
	if a&vt.Italic != 0 {
		st |= styleItalic
	}
	return st
}

// fillRGBA sets every pixel of r to the opaque color c.
func fillRGBA(dst *image.RGBA, r image.Rectangle, c color.RGBA) {
	r = r.Intersect(dst.Rect)
	if r.Empty() {
		return
	}
	px := [4]uint8{c.R, c.G, c.B, c.A}
	first := dst.Pix[dst.PixOffset(r.Min.X, r.Min.Y):dst.PixOffset(r.Max.X, r.Min.Y)]
	for i := 0; i < len(first); i += 4 {
		copy(first[i:i+4], px[:])
	}
	for y := r.Min.Y + 1; y < r.Max.Y; y++ {
		copy(dst.Pix[dst.PixOffset(r.Min.X, y):], first)
	}
}

func drawImage(dst *image.RGBA, im Image, cell image.Point) {
	if im.Img == nil {
		return
	}
	sr := im.Img.Bounds()
	if !im.Src.Empty() {
		sr = im.Src.Intersect(sr)
	}
	if sr.Empty() {
		return
	}
	size := im.Size
	if size.X <= 0 || size.Y <= 0 {
		size = sr.Size()
	}
	at := image.Pt(im.Cell.X*cell.X+im.Offset.X, im.Cell.Y*cell.Y+im.Offset.Y)
	dr := image.Rectangle{at, at.Add(size)}
	if !dr.Overlaps(dst.Rect) {
		return
	}
	if size == sr.Size() {
		draw.Draw(dst, dr, im.Img, sr.Min, draw.Over)
		return
	}
	xdraw.CatmullRom.Scale(dst, dr, im.Img, sr, xdraw.Over, nil)
}

func cropScale(img *image.RGBA, crop image.Rectangle, scale float64, cell image.Point, cols, rows int) *image.RGBA {
	if !crop.Empty() {
		crop = crop.Intersect(image.Rect(0, 0, cols, rows))
		pr := image.Rect(crop.Min.X*cell.X, crop.Min.Y*cell.Y, crop.Max.X*cell.X, crop.Max.Y*cell.Y)
		out := image.NewRGBA(image.Rect(0, 0, pr.Dx(), pr.Dy()))
		draw.Draw(out, out.Rect, img, pr.Min, draw.Src)
		img = out
	}
	if scale <= 0 || scale == 1 || img.Rect.Empty() {
		return img
	}
	w := max(1, int(math.Round(float64(img.Rect.Dx())*scale)))
	h := max(1, int(math.Round(float64(img.Rect.Dy())*scale)))
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(out, out.Rect, img, img.Rect, xdraw.Src, nil)
	return out
}

// EncodePNG encodes img as a PNG.
func EncodePNG(img image.Image) ([]byte, error) {
	var b bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&b, img); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
