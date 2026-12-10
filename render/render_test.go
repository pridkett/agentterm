package render

import (
	"bytes"
	"flag"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/pridkett/agentterm/vt"
)

var update = flag.Bool("update", false, "rewrite golden files")

const cw, ch = 10, 20

func snap(cols, rows int, ansi string) vt.Snapshot {
	t := vt.New(cols, rows, vt.Options{CellSize: image.Pt(cw, ch)})
	_, _ = t.WriteString(ansi)
	return t.Snapshot()
}

func render(cols, rows int, ansi string) *image.RGBA {
	return Render(snap(cols, rows, ansi), nil, Options{})
}

func cellRect(x, y int) image.Rectangle { return image.Rect(x*cw, y*ch, (x+1)*cw, (y+1)*ch) }

// count returns how many pixels of r in img equal c.
func count(img *image.RGBA, r image.Rectangle, c color.RGBA) int {
	n := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if img.RGBAAt(x, y) == c {
				n++
			}
		}
	}
	return n
}

func all(img *image.RGBA, r image.Rectangle, c color.RGBA) bool {
	return count(img, r, c) == r.Dx()*r.Dy()
}

var (
	red   = PaletteColor(1)
	black = DefaultBg
	blue  = color.RGBA{0, 0, 0xff, 0xff}
	green = color.RGBA{0, 0xff, 0, 0xff}
)

func TestFullBlockFillsCell(t *testing.T) {
	img := render(2, 1, "\x1b[31m██")
	if !all(img, image.Rect(0, 0, 2*cw, ch), red) {
		t.Fatal("█ does not fill its cells with the foreground color")
	}
}

func TestHalfAndPartialBlocks(t *testing.T) {
	img := render(4, 1, "\x1b[31m▀▄▌▐")
	top, bottom := image.Rect(0, 0, cw, ch/2), image.Rect(0, ch/2, cw, ch)
	if !all(img, top, red) || !all(img, bottom, black) {
		t.Error("▀ should fill exactly the top half")
	}
	if !all(img, top.Add(image.Pt(cw, 0)), black) || !all(img, bottom.Add(image.Pt(cw, 0)), red) {
		t.Error("▄ should fill exactly the bottom half")
	}
	left, right := image.Rect(2*cw, 0, 2*cw+cw/2, ch), image.Rect(2*cw+cw/2, 0, 3*cw, ch)
	if !all(img, left, red) || !all(img, right, black) {
		t.Error("▌ should fill exactly the left half")
	}
	if !all(img, left.Add(image.Pt(cw, 0)), black) || !all(img, right.Add(image.Pt(cw, 0)), red) {
		t.Error("▐ should fill exactly the right half")
	}

	img = render(3, 1, "\x1b[31m▁▏▚")
	if got := count(img, cellRect(0, 0), red); got != cw*3 { // (20+4)/8 = 3 rows
		t.Errorf("▁ covers %d pixels, want %d", got, cw*3)
	}
	if got := count(img, cellRect(1, 0), red); got != ch*1 {
		t.Errorf("▏ covers %d pixels, want %d", got, ch)
	}
	q := cellRect(2, 0)
	ul := image.Rect(q.Min.X, 0, q.Min.X+cw/2, ch/2)
	if !all(img, ul, red) || !all(img, ul.Add(image.Pt(cw/2, ch/2)), red) ||
		!all(img, ul.Add(image.Pt(cw/2, 0)), black) || !all(img, ul.Add(image.Pt(0, ch/2)), black) {
		t.Error("▚ should fill upper left and lower right quadrants")
	}
}

func TestShadesIncrease(t *testing.T) {
	img := render(4, 1, "\x1b[97m░▒▓█")
	prev := -1
	for x := range 4 {
		c := img.RGBAAt(x*cw+cw/2, ch/2)
		for _, p := range [][2]int{{0, 0}, {cw - 1, ch - 1}} {
			if img.RGBAAt(x*cw+p[0], p[1]) != c {
				t.Errorf("cell %d is not uniform", x)
			}
		}
		if int(c.R) <= prev {
			t.Errorf("cell %d brightness %d not above %d", x, c.R, prev)
		}
		prev = int(c.R)
	}
}

func TestBoxLinesJoin(t *testing.T) {
	fg := DefaultFg
	img := render(3, 2, "┌─┐\r\n└─┘")
	// The top line runs from the left corner's vertical to the right one's,
	// and the left vertical from the top line to the bottom line.
	if !all(img, image.Rect(cw/2, ch/2, 2*cw+cw/2+1, ch/2+1), fg) {
		t.Error("top line is broken")
	}
	if !all(img, image.Rect(cw/2, ch+ch/2, 2*cw+cw/2+1, ch+ch/2+1), fg) {
		t.Error("bottom line is broken")
	}
	for _, x := range []int{cw / 2, 2*cw + cw/2} {
		if !all(img, image.Rect(x, ch/2, x+1, ch+ch/2+1), fg) {
			t.Errorf("vertical at x=%d is broken", x)
		}
	}
	// Corners do not overshoot.
	if count(img, image.Rect(0, 0, 3*cw, ch/2), fg) != 0 || count(img, image.Rect(0, 0, cw/2, 2*ch), fg) != 0 {
		t.Error("corner lines overshoot")
	}

	img = render(2, 2, "──\r\n│")
	if !all(img, image.Rect(0, ch/2, 2*cw, ch/2+1), fg) {
		t.Error("─ ─ not continuous")
	}
	img = render(1, 2, "│\r\n│")
	if !all(img, image.Rect(cw/2, 0, cw/2+1, 2*ch), fg) {
		t.Error("│ above │ not continuous")
	}
	img = render(1, 1, "┼")
	if !all(img, image.Rect(0, ch/2, cw, ch/2+1), fg) || !all(img, image.Rect(cw/2, 0, cw/2+1, ch), fg) {
		t.Error("┼ arms do not reach the edges")
	}
}

func TestHeavyAndDoubleLines(t *testing.T) {
	fg := DefaultFg
	img := render(1, 1, "━")
	if !all(img, image.Rect(0, ch/2-1, cw, ch/2+1), fg) || count(img, cellRect(0, 0), fg) != 2*cw {
		t.Error("━ should be two pixels thick")
	}

	img = render(2, 2, "══\r\n║")
	if !all(img, image.Rect(0, ch/2-1, 2*cw, ch/2), fg) || !all(img, image.Rect(0, ch/2+1, 2*cw, ch/2+2), fg) {
		t.Error("═ lines broken")
	}
	if count(img, image.Rect(0, ch/2, 2*cw, ch/2+1), fg) != 0 {
		t.Error("═ has no gap")
	}
	v := cellRect(0, 1)
	if !all(img, image.Rect(cw/2-1, v.Min.Y, cw/2, v.Max.Y), fg) || !all(img, image.Rect(cw/2+1, v.Min.Y, cw/2+2, v.Max.Y), fg) ||
		count(img, image.Rect(cw/2, v.Min.Y, cw/2+1, v.Max.Y), fg) != 0 {
		t.Error("║ should be two lines with a gap")
	}

	img = render(3, 2, "╔═╗\r\n╚═╝")
	// Outer top line from the outer left vertical to the outer right one.
	if !all(img, image.Rect(cw/2-1, ch/2-1, 2*cw+cw/2+2, ch/2), fg) {
		t.Error("╔═╗ outer line broken")
	}
	// Inner top line only between the inner verticals.
	if !all(img, image.Rect(cw/2+1, ch/2+1, 2*cw+cw/2, ch/2+2), fg) || img.RGBAAt(cw/2, ch/2+1) == fg {
		t.Error("╔═╗ inner line wrong")
	}
	// Outer left vertical runs down to the bottom outer line.
	if !all(img, image.Rect(cw/2-1, ch/2-1, cw/2, ch+ch/2+2), fg) {
		t.Error("╔/╚ outer vertical broken")
	}
	// The gap stays open inside the corner.
	if img.RGBAAt(cw/2, ch/2+3) == fg || img.RGBAAt(cw/2+3, ch/2) == fg {
		t.Error("╔ gap filled")
	}
}

func TestAllBoxCharsDraw(t *testing.T) {
	for r := rune(0x2500); r <= 0x259f; r++ {
		img := render(1, 1, string(r))
		if count(img, cellRect(0, 0), black) == cw*ch {
			t.Errorf("%U %c draws nothing", r, r)
		}
	}
}

func TestColors(t *testing.T) {
	cases := []struct {
		name string
		ansi string
		fg   color.RGBA // color of a full block
		bg   color.RGBA // background of the cell
	}{
		{"default", "█", DefaultFg, DefaultBg},
		{"indexed", "\x1b[32;44m█", PaletteColor(2), PaletteColor(4)},
		{"bright", "\x1b[95m█", color.RGBA{0xff, 0, 0xff, 0xff}, DefaultBg},
		{"cube", "\x1b[38;5;196;48;5;21m█", color.RGBA{0xff, 0, 0, 0xff}, color.RGBA{0, 0, 0xff, 0xff}},
		{"cube mid", "\x1b[38;5;110m█", color.RGBA{135, 175, 215, 0xff}, DefaultBg},
		{"gray", "\x1b[38;5;232;48;5;255m█", color.RGBA{8, 8, 8, 0xff}, color.RGBA{238, 238, 238, 0xff}},
		{"rgb", "\x1b[38;2;1;2;3;48;2;4;5;6m█", color.RGBA{1, 2, 3, 0xff}, color.RGBA{4, 5, 6, 0xff}},
		{"bold brightens", "\x1b[1;31m█", PaletteColor(9), DefaultBg},
		{"bold keeps 256", "\x1b[1;38;5;100m█", PaletteColor(100), DefaultBg},
		{"reverse", "\x1b[7;31;42m█", PaletteColor(2), PaletteColor(1)},
		{"faint", "\x1b[2;97m█", color.RGBA{0x7f, 0x7f, 0x7f, 0xff}, DefaultBg},
		{"hidden", "\x1b[8;31m█", DefaultBg, DefaultBg},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			img := render(2, 1, c.ansi)
			if got := img.RGBAAt(cw/2, ch/2); got != c.fg {
				t.Errorf("fg = %v, want %v", got, c.fg)
			}
			// A space after the block keeps the pen's background.
			img = render(2, 1, c.ansi[:len(c.ansi)-len("█")]+" ")
			if !all(img, cellRect(0, 0), c.bg) {
				t.Errorf("bg = %v, want %v", img.RGBAAt(0, 0), c.bg)
			}
		})
	}
}

func TestUnderlineAndStrike(t *testing.T) {
	img := render(2, 1, "\x1b[4;31m \x1b[0;9;31m ")
	for x := range 2 {
		r := cellRect(x, 0)
		if n := count(img, r, red); n != cw {
			t.Errorf("cell %d has %d red pixels, want one row of %d", x, n, cw)
		}
	}
	if count(img, image.Rect(0, 0, cw, ch/2), red) != 0 {
		t.Error("underline is in the top half")
	}
	if img := render(1, 1, "\x1b[4;8;31m "); count(img, cellRect(0, 0), red) != 0 {
		t.Error("hidden underline was drawn")
	}
}

func TestTextGlyphs(t *testing.T) {
	img := render(3, 1, "\x1b[31mX\x1b[1mX\x1b[3mX")
	for x := range 3 {
		n := count(img, cellRect(x, 0), PaletteColor(1)) + count(img, cellRect(x, 0), PaletteColor(9))
		if n == 0 {
			t.Errorf("cell %d: no solid glyph pixels", x)
		}
		if count(img, cellRect(x, 0), black) == 0 {
			t.Errorf("cell %d: glyph fills the cell", x)
		}
	}
	a, b := img.SubImage(cellRect(0, 0)).(*image.RGBA), img.SubImage(cellRect(2, 0)).(*image.RGBA)
	if count(a, a.Rect, black) == count(b, b.Rect, black) {
		t.Error("italic X looks like regular X")
	}
}

func TestWideAndTofu(t *testing.T) {
	s := snap(4, 1, "\x1b[31m中x")
	if s.Cells[0][0].Width != 2 || s.Cells[0][1].Width != 0 {
		t.Fatalf("unexpected cells %+v", s.Cells[0][:2])
	}
	img := Render(s, nil, Options{})
	// Go Mono has no CJK, so a two-cell box is drawn.
	if count(img, cellRect(0, 0), red) == 0 || count(img, cellRect(1, 0), red) == 0 {
		t.Error("wide tofu does not span both cells")
	}
	if img.RGBAAt(2*cw-2, ch/2) != red {
		t.Error("wide tofu right edge not at the second cell's edge")
	}
	if count(img, cellRect(2, 0), red) == 0 {
		t.Error("x after wide char missing")
	}

	img = render(1, 1, "\x1b[31m")
	if count(img, cellRect(0, 0), red) == 0 {
		t.Error("tofu for private-use rune is blank")
	}
}

func solid(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillRGBA(img, img.Rect, c)
	return img
}

func TestImageLayering(t *testing.T) {
	s := snap(2, 1, "\x1b[31mX")
	under := Render(s, []Image{{Img: solid(cw, ch, blue), Z: -1}}, Options{})
	if count(under, cellRect(0, 0), red) == 0 || count(under, cellRect(0, 0), blue) == 0 || count(under, cellRect(0, 0), black) != 0 {
		t.Error("Z<0 image should be under the glyph and over the background")
	}
	over := Render(s, []Image{{Img: solid(cw, ch, blue), Z: 1}}, Options{})
	if !all(over, cellRect(0, 0), blue) {
		t.Error("Z>=0 image should hide the glyph")
	}
	if !all(over, cellRect(1, 0), black) {
		t.Error("image drew outside its area")
	}

	both := Render(s, []Image{
		{Img: solid(cw, ch, red), Z: 2},
		{Img: solid(cw, ch, green), Z: 1},
		{Img: solid(cw, ch, blue), Z: 2, Cell: image.Pt(1, 0)},
		{Img: solid(cw, ch, green), Z: 2, Cell: image.Pt(1, 0)}, // same z: later wins
	}, Options{})
	if !all(both, cellRect(0, 0), red) || !all(both, cellRect(1, 0), green) {
		t.Error("images not ordered by z, then by position")
	}

	// Half block over an under-text image: the image shows through the
	// bottom half only.
	s = snap(1, 1, "\x1b[31m▀")
	img := Render(s, []Image{{Img: solid(cw, ch, blue), Z: -5}}, Options{})
	if !all(img, image.Rect(0, 0, cw, ch/2), red) || !all(img, image.Rect(0, ch/2, cw, ch), blue) {
		t.Error("▀ over image wrong")
	}
}

func TestImageGeometry(t *testing.T) {
	s := snap(3, 2, "")
	// Scrolled partly off the top: rows -1 and 0 are covered, only 0 shows.
	img := Render(s, []Image{{Img: solid(cw, 2*ch, blue), Cell: image.Pt(1, -1)}}, Options{})
	if !all(img, cellRect(1, 0), blue) || !all(img, cellRect(1, 1), black) {
		t.Error("negative row not clipped correctly")
	}
	// Entirely off screen.
	_ = Render(s, []Image{{Img: solid(cw, ch, blue), Cell: image.Pt(5, -9)}, {Img: nil}}, Options{})

	// Source rectangle: right half of a two-color image.
	src := solid(2*cw, ch, red)
	fillRGBA(src, image.Rect(cw, 0, 2*cw, ch), green)
	img = Render(s, []Image{{Img: src, Src: image.Rect(cw, 0, 2*cw, ch)}}, Options{})
	if !all(img, cellRect(0, 0), green) || !all(img, cellRect(1, 0), black) {
		t.Error("source rectangle not honored")
	}

	// Scaled to Size, with a pixel offset.
	img = Render(s, []Image{{Img: solid(1, 1, blue), Size: image.Pt(2*cw, ch), Offset: image.Pt(cw, ch)}}, Options{})
	if !all(img, image.Rect(cw, ch, 3*cw, 2*ch), blue) || count(img, image.Rect(0, 0, 3*cw, ch), blue) != 0 {
		t.Error("image not scaled to Size at its offset")
	}
}

func TestCursor(t *testing.T) {
	s := snap(2, 1, "\x1b[31mA\r")
	on := Render(s, nil, Options{Cursor: true})
	if count(on, cellRect(0, 0), red) < cw*ch/2 {
		t.Error("cursor cell not inverted")
	}
	off := Render(s, nil, Options{})
	if count(off, cellRect(0, 0), red) > cw*ch/2 {
		t.Error("cursor drawn without Options.Cursor")
	}
	s = snap(2, 1, "\x1b[?25l")
	if hidden := Render(s, nil, Options{Cursor: true}); !all(hidden, hidden.Rect, black) {
		t.Error("hidden cursor drawn")
	}
}

func TestCropAndScale(t *testing.T) {
	s := snap(8, 4, "\x1b[31m\x1b[2;3H█")
	img := Render(s, nil, Options{Crop: image.Rect(2, 1, 5, 3)})
	if img.Rect != image.Rect(0, 0, 3*cw, 2*ch) {
		t.Fatalf("crop size %v", img.Rect)
	}
	if !all(img, cellRect(0, 0), red) {
		t.Error("crop origin wrong")
	}
	if img := Render(s, nil, Options{Scale: 0.5}); img.Rect != image.Rect(0, 0, 40, 40) {
		t.Errorf("scaled size %v", img.Rect)
	}
	if img := Render(s, nil, Options{Crop: image.Rect(2, 1, 5, 3), Scale: 2}); img.Rect != image.Rect(0, 0, 60, 80) {
		t.Errorf("crop+scale size %v", img.Rect)
	}
	if img := Render(s, nil, Options{Crop: image.Rect(6, 2, 20, 20)}); img.Rect != image.Rect(0, 0, 2*cw, 2*ch) {
		t.Errorf("crop is not clipped to the screen: %v", img.Rect)
	}
	if img := Render(s, nil, Options{Scale: 1}); img.Rect != image.Rect(0, 0, 80, 80) {
		t.Errorf("unscaled size %v", img.Rect)
	}
}

func TestCellSize(t *testing.T) {
	term := vt.New(3, 2, vt.Options{CellSize: image.Pt(16, 32)})
	_, _ = term.WriteString("─█")
	img := Render(term.Snapshot(), nil, Options{})
	if img.Rect != image.Rect(0, 0, 48, 64) {
		t.Fatalf("size %v", img.Rect)
	}
	if !all(img, image.Rect(16, 0, 32, 32), DefaultFg) {
		t.Error("█ does not fill a 16x32 cell")
	}
	if !all(img, image.Rect(0, 15, 16, 17), DefaultFg) { // light line is 2px at width 16
		t.Error("─ not 2px thick at width 16")
	}
}

func TestEncodePNGRoundTrip(t *testing.T) {
	img := render(10, 3, "\x1b[1;33mHello\x1b[0m ═╬═ \x1b[44m▓▒░")
	data, err := EncodePNG(img)
	if err != nil {
		t.Fatal(err)
	}
	back, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if back.Bounds() != img.Rect {
		t.Fatalf("bounds %v", back.Bounds())
	}
	for y := range img.Rect.Dy() {
		for x := range img.Rect.Dx() {
			r, g, b, a := back.At(x, y).RGBA()
			if c := img.RGBAAt(x, y); uint8(r>>8) != c.R || uint8(g>>8) != c.G || uint8(b>>8) != c.B || uint8(a>>8) != c.A {
				t.Fatalf("pixel %d,%d differs", x, y)
			}
		}
	}
}

func TestLoadFonts(t *testing.T) {
	f, err := LoadFonts("", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s := snap(3, 1, "abc")
	if !bytes.Equal(Render(s, nil, Options{Fonts: f}).Pix, Render(s, nil, Options{}).Pix) {
		t.Error("LoadFonts defaults differ from DefaultFonts")
	}
	if _, err := LoadFonts(filepath.Join(t.TempDir(), "missing.ttf"), "", "", ""); err == nil {
		t.Error("missing font file accepted")
	}
}

const bbsScreen = "\x1b[44;97m╔══════════════════╗\x1b[0m\r\n" +
	"\x1b[44;97m║\x1b[1;33m  Welcome to the  \x1b[0;44;97m║\x1b[0m\r\n" +
	"\x1b[44;97m║\x1b[36m  ░▒▓ BBS ▓▒░     \x1b[97m║\x1b[0m\r\n" +
	"\x1b[44;97m╟──────────────────╢\x1b[0m\r\n" +
	"\x1b[44;97m║ \x1b[4mQ\x1b[24muit \x1b[38;5;208m[\x1b[38;2;0;255;128mN\x1b[38;5;208m]\x1b[97mext      ║\x1b[0m\r\n" +
	"\x1b[44;97m╚══════════════════╝\x1b[0m▀▄█▌▐▖▗▘▝"

func TestGoldenBBS(t *testing.T) {
	s := snap(30, 6, bbsScreen)
	img := Render(s, nil, Options{})
	if !bytes.Equal(img.Pix, Render(s, nil, Options{}).Pix) {
		t.Fatal("rendering is not deterministic")
	}
	data, err := EncodePNG(img)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "bbs.png")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create)", err)
	}
	defer f.Close()
	want, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if want.Bounds() != img.Rect {
		t.Fatalf("golden size %v, got %v", want.Bounds(), img.Rect)
	}
	diff := 0
	for y := range img.Rect.Dy() {
		for x := range img.Rect.Dx() {
			r, g, b, _ := want.At(x, y).RGBA()
			if c := img.RGBAAt(x, y); uint8(r>>8) != c.R || uint8(g>>8) != c.G || uint8(b>>8) != c.B {
				diff++
			}
		}
	}
	if diff > 0 {
		t.Errorf("%d pixels differ from %s (run with -update after checking the new image)", diff, path)
	}
}

func BenchmarkRender100x30(b *testing.B) {
	var buf bytes.Buffer
	for y := range 30 {
		buf.WriteString("\x1b[" + string(rune('0'+y%8)) + "m")
		for x := range 100 {
			buf.WriteString("\x1b[3" + string(rune('0'+x%8)) + "m")
			buf.WriteRune([]rune("Ab═║▓▀x中")[(x+y)%8])
		}
		if y < 29 {
			buf.WriteString("\r\n")
		}
	}
	s := snap(100, 30, buf.String())
	Render(s, nil, Options{}) // warm the glyph cache
	b.ResetTimer()
	for b.Loop() {
		Render(s, nil, Options{Cursor: true})
	}
}

// Kitty draws images below -1,073,741,824 under cells that set a background
// color, but still over cells left on the default background; above that
// threshold a negative z-index covers cell backgrounds.
func TestBelowBackgroundImages(t *testing.T) {
	s := snap(3, 1, "\x1b[41m \x1b[0m \x1b[7m \x1b[0m")
	images := func(z int32) []Image {
		return []Image{{Img: solid(3*cw, ch, blue), Z: z}}
	}
	below := Render(s, images(BelowBackground-1), Options{})
	if !all(below, cellRect(0, 0), red) || !all(below, cellRect(1, 0), blue) || all(below, cellRect(2, 0), blue) {
		t.Error("a below-background image should show only through default-background cells")
	}
	at := Render(s, images(BelowBackground), Options{})
	if !all(at, cellRect(0, 0), blue) || !all(at, cellRect(2, 0), blue) {
		t.Error("an image at the threshold should cover cell backgrounds")
	}
}
