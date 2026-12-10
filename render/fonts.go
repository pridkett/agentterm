package render

import (
	"fmt"
	"image"
	"os"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/gomonobolditalic"
	"golang.org/x/image/font/gofont/gomonoitalic"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Font styles, indexing Fonts.fonts.
const (
	styleRegular = iota
	styleBold
	styleItalic
	styleBoldItalic
)

// maxGlyphs bounds the glyph cache; it is emptied when it grows past this.
const maxGlyphs = 8192

// Fonts are the four faces text is drawn with, plus a cache of rasterized
// glyphs per cell size. A Fonts is safe for concurrent use.
type Fonts struct {
	fonts [4]*sfnt.Font

	mu     sync.Mutex
	buf    sfnt.Buffer
	sets   map[image.Point]*faceSet
	glyphs map[glyphKey]*image.Alpha
}

type glyphKey struct {
	text  string
	style uint8
	size  image.Point // mask size in pixels
}

// faceSet is the faces sized for one cell size.
type faceSet struct {
	faces     [4]font.Face
	baseline  int // y of the baseline within a cell
	underline int // top of the underline
	strike    int // top of the strikethrough
	thick     int // line thickness
}

var defaultFonts = sync.OnceValue(func() *Fonts {
	f, err := newFonts([4][]byte{gomono.TTF, gomonobold.TTF, gomonoitalic.TTF, gomonobolditalic.TTF})
	if err != nil {
		panic("render: parsing embedded Go Mono: " + err.Error())
	}
	return f
})

// DefaultFonts returns the embedded Go Mono regular, bold, italic and bold
// italic faces. The result is shared, so its glyph cache is too.
func DefaultFonts() *Fonts { return defaultFonts() }

// LoadFonts reads TrueType or OpenType fonts from the given paths. An empty
// path uses the embedded Go Mono face of that style.
func LoadFonts(regular, bold, italic, boldItalic string) (*Fonts, error) {
	defaults := [4][]byte{gomono.TTF, gomonobold.TTF, gomonoitalic.TTF, gomonobolditalic.TTF}
	var data [4][]byte
	for i, p := range []string{regular, bold, italic, boldItalic} {
		if p == "" {
			data[i] = defaults[i]
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		data[i] = b
	}
	return newFonts(data)
}

func newFonts(data [4][]byte) (*Fonts, error) {
	f := &Fonts{sets: map[image.Point]*faceSet{}, glyphs: map[glyphKey]*image.Alpha{}}
	for i, b := range data {
		ft, err := opentype.Parse(b)
		if err != nil {
			return nil, fmt.Errorf("render: font %d: %w", i, err)
		}
		f.fonts[i] = ft
	}
	return f, nil
}

// faceSet returns faces sized to fit a cell. f.mu must be held.
func (f *Fonts) faceSet(cell image.Point) (*faceSet, error) {
	if s, ok := f.sets[cell]; ok {
		return s, nil
	}
	// Measure at a reference size, then scale so ascent+descent fills the
	// cell height and the advance of "0" fits its width.
	const ref = 100
	face, err := opentype.NewFace(f.fonts[styleRegular], &opentype.FaceOptions{Size: ref, DPI: 72})
	if err != nil {
		return nil, err
	}
	m := face.Metrics()
	adv, _ := face.GlyphAdvance('0')
	_ = face.Close()
	size := ref * float64(cell.Y) / float64((m.Ascent + m.Descent).Ceil())
	if adv > 0 {
		size = min(size, ref*float64(cell.X)/(float64(adv)/64))
	}
	s := &faceSet{thick: lineThickness(cell.X)}
	for i, ft := range f.fonts {
		if s.faces[i], err = opentype.NewFace(ft, &opentype.FaceOptions{Size: size, DPI: 72}); err != nil {
			return nil, err
		}
	}
	m = s.faces[styleRegular].Metrics()
	asc, desc := m.Ascent.Round(), m.Descent.Round()
	s.baseline = (cell.Y-(asc+desc))/2 + asc
	s.underline = min(s.baseline+max(1, desc/2), cell.Y-s.thick)
	xh := m.XHeight.Round()
	if xh <= 0 {
		xh = asc / 2
	}
	s.strike = s.baseline - xh/2 - s.thick/2
	f.sets[cell] = s
	return s, nil
}

// mask returns the alpha mask for a cell's text, cells wide, or nil when it
// draws nothing.
func (f *Fonts) mask(text string, style uint8, cells int, cell image.Point) *image.Alpha {
	size := image.Pt(cell.X*cells, cell.Y)
	rs := []rune(text)
	if len(rs) == 1 && procedural(rs[0]) {
		style = 0
	}
	key := glyphKey{text, style, size}
	f.mu.Lock()
	defer f.mu.Unlock()
	if m, ok := f.glyphs[key]; ok {
		return m
	}
	var m *image.Alpha
	if len(rs) == 1 && procedural(rs[0]) {
		m = proceduralMask(rs[0], size.X, size.Y)
	} else if s, err := f.faceSet(cell); err == nil {
		m = f.textMask(s, rs, style, size)
	}
	if len(f.glyphs) >= maxGlyphs {
		clear(f.glyphs)
	}
	f.glyphs[key] = m
	return m
}

// textMask rasterizes runes with the face of the given style, falling back
// to the regular face for runes it lacks. A missing first rune is drawn as a
// hollow box; later missing runes (variation selectors and the like) are
// skipped. f.mu must be held.
func (f *Fonts) textMask(s *faceSet, rs []rune, style uint8, size image.Point) *image.Alpha {
	m := image.NewAlpha(image.Rect(0, 0, size.X, size.Y))
	pick := func(r rune) font.Face {
		for _, st := range []uint8{style, styleRegular} {
			if i, err := f.fonts[st].GlyphIndex(&f.buf, r); err == nil && i != 0 {
				return s.faces[st]
			}
		}
		return nil
	}
	first := pick(rs[0])
	if first == nil {
		t := s.thick
		r := image.Rect(1, 1, size.X-1, size.Y-1)
		fill(m, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+t), 0xff)
		fill(m, image.Rect(r.Min.X, r.Max.Y-t, r.Max.X, r.Max.Y), 0xff)
		fill(m, image.Rect(r.Min.X, r.Min.Y, r.Min.X+t, r.Max.Y), 0xff)
		fill(m, image.Rect(r.Max.X-t, r.Min.Y, r.Max.X, r.Max.Y), 0xff)
		return m
	}
	adv, _ := first.GlyphAdvance(rs[0])
	x := (fixed.I(size.X) - adv) / 2
	d := font.Drawer{Dst: m, Src: image.Opaque, Dot: fixed.Point26_6{X: fixed.I(x.Round()), Y: fixed.I(s.baseline)}}
	for _, r := range rs {
		if d.Face = pick(r); d.Face != nil {
			d.DrawString(string(r))
		}
	}
	return m
}
