package capture

import (
	"image"
	"image/color"
	"image/draw"
	"sort"
)

// Rect is a pixel rectangle in JSON-friendly form.
type Rect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

func rectOf(r image.Rectangle) Rect { return Rect{r.Min.X, r.Min.Y, r.Dx(), r.Dy()} }

// Image converts back to an image.Rectangle.
func (r Rect) Image() image.Rectangle { return image.Rect(r.X, r.Y, r.X+r.W, r.Y+r.H) }

// Diff describes how two images differ.
type Diff struct {
	Pixels  int     `json:"pixels"`  // pixels that differ
	Percent float64 `json:"percent"` // of the larger image's pixels
	Bounds  *Rect   `json:"bounds,omitempty"`
	// Regions are separate changed areas, found on a tile grid, largest
	// first. Several small changes far apart give several regions.
	Regions []Rect `json:"regions,omitempty"`
	// SizeChanged is set when the images have different sizes; they are
	// compared over the area they share and the rest counts as changed.
	SizeChanged bool `json:"size_changed,omitempty"`
}

// Changed reports whether any pixel differs.
func (d Diff) Changed() bool { return d.Pixels > 0 || d.SizeChanged }

// DiffOptions tune a comparison.
type DiffOptions struct {
	// Tolerance ignores channel differences up to this much (0-255), for
	// comparing renders that dither or anti-alias differently.
	Tolerance uint8
	// Tile is the grid size, in pixels, used to group changes into regions
	// (default 16).
	Tile int
	// MaxRegions merges the smallest regions into their neighbours' bounds
	// past this many (default 12).
	MaxRegions int
}

// Compare returns how b differs from a. The mask marks changed pixels in b's
// coordinates, for Highlight.
func Compare(a, b image.Image, o DiffOptions) (Diff, *image.Alpha) {
	if o.Tile <= 0 {
		o.Tile = 16
	}
	if o.MaxRegions <= 0 {
		o.MaxRegions = 12
	}
	ab, bb := a.Bounds(), b.Bounds()
	w, h := max(ab.Dx(), bb.Dx()), max(ab.Dy(), bb.Dy())
	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	ra, rb := toRGBA(a), toRGBA(b)
	var d Diff
	d.SizeChanged = ab.Size() != bb.Size()
	tol := int(o.Tolerance)
	for y := range h {
		for x := range w {
			if x >= ab.Dx() || y >= ab.Dy() || x >= bb.Dx() || y >= bb.Dy() {
				mask.Pix[y*mask.Stride+x] = 255
				d.Pixels++
				continue
			}
			pa := ra.Pix[y*ra.Stride+x*4 : y*ra.Stride+x*4+4]
			pb := rb.Pix[y*rb.Stride+x*4 : y*rb.Stride+x*4+4]
			if differs(pa, pb, tol) {
				mask.Pix[y*mask.Stride+x] = 255
				d.Pixels++
			}
		}
	}
	if total := w * h; total > 0 {
		d.Percent = float64(d.Pixels) * 100 / float64(total)
	}
	if d.Pixels == 0 {
		return d, mask
	}
	regions := regionsOf(mask, o.Tile, o.MaxRegions)
	bounds := image.Rectangle{}
	for _, r := range regions {
		bounds = bounds.Union(r)
		d.Regions = append(d.Regions, rectOf(r))
	}
	br := rectOf(bounds)
	d.Bounds = &br
	return d, mask
}

func differs(a, b []byte, tol int) bool {
	for i := range 4 {
		if v := int(a[i]) - int(b[i]); v > tol || -v > tol {
			return true
		}
	}
	return false
}

func toRGBA(img image.Image) *image.RGBA {
	if r, ok := img.(*image.RGBA); ok && r.Rect.Min == (image.Point{}) {
		return r
	}
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	return out
}

// regionsOf groups changed tiles into connected areas and returns each
// area's exact pixel bounds, largest first.
func regionsOf(mask *image.Alpha, tile, limit int) []image.Rectangle {
	b := mask.Bounds()
	tw, th := (b.Dx()+tile-1)/tile, (b.Dy()+tile-1)/tile
	exact := make([]image.Rectangle, tw*th) // changed pixels' bounds per tile
	for y := range b.Dy() {
		row := mask.Pix[y*mask.Stride:]
		for x := range b.Dx() {
			if row[x] != 0 {
				i := (y/tile)*tw + x/tile
				exact[i] = exact[i].Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	seen := make([]bool, tw*th)
	var out []image.Rectangle
	for start := range exact {
		if exact[start].Empty() || seen[start] {
			continue
		}
		var area image.Rectangle
		stack := []int{start}
		seen[start] = true
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			area = area.Union(exact[i])
			x, y := i%tw, i/tw
			for _, n := range [][2]int{{x - 1, y}, {x + 1, y}, {x, y - 1}, {x, y + 1}} {
				if n[0] < 0 || n[1] < 0 || n[0] >= tw || n[1] >= th {
					continue
				}
				j := n[1]*tw + n[0]
				if !seen[j] && !exact[j].Empty() {
					seen[j] = true
					stack = append(stack, j)
				}
			}
		}
		out = append(out, area)
	}
	sort.Slice(out, func(i, j int) bool { return size(out[i]) > size(out[j]) })
	if len(out) > limit {
		rest := out[limit-1]
		for _, r := range out[limit:] {
			rest = rest.Union(r)
		}
		out = append(out[:limit-1], rest)
	}
	return out
}

func size(r image.Rectangle) int { return r.Dx() * r.Dy() }

// Highlight draws img dimmed, with changed pixels in red and each region
// outlined, so a person or a model sees at a glance what moved.
func Highlight(img image.Image, mask *image.Alpha, d Diff) *image.RGBA {
	b := mask.Bounds()
	out := image.NewRGBA(b)
	draw.Draw(out, b, image.NewUniform(color.RGBA{0, 0, 0, 255}), image.Point{}, draw.Src)
	draw.Draw(out, img.Bounds().Sub(img.Bounds().Min), img, img.Bounds().Min, draw.Src)
	for i := 0; i < len(out.Pix); i += 4 {
		p := out.Pix[i : i+4]
		gray := (uint16(p[0])*3 + uint16(p[1])*6 + uint16(p[2])) / 10
		p[0], p[1], p[2] = uint8(gray/3), uint8(gray/3), uint8(gray/3)
	}
	for y := range b.Dy() {
		for x := range b.Dx() {
			if mask.Pix[y*mask.Stride+x] != 0 {
				i := y*out.Stride + x*4
				out.Pix[i], out.Pix[i+1], out.Pix[i+2] = 255, 48, 48
			}
		}
	}
	for _, r := range d.Regions {
		outline(out, r.Image().Inset(-2), color.RGBA{255, 214, 0, 255})
	}
	return out
}

func outline(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	r = r.Intersect(img.Bounds())
	if r.Empty() {
		return
	}
	for x := r.Min.X; x < r.Max.X; x++ {
		img.SetRGBA(x, r.Min.Y, c)
		img.SetRGBA(x, r.Max.Y-1, c)
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		img.SetRGBA(r.Min.X, y, c)
		img.SetRGBA(r.Max.X-1, y, c)
	}
}
