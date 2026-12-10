package term

import (
	"fmt"
	"image"
	"image/color"
	"strings"

	"github.com/pridkett/agentterm/render"
	"github.com/pridkett/agentterm/vt"
)

// Run is a stretch of cells on one row that share a style.
type Run struct {
	Row   int    `json:"row"` // zero-based
	Col   int    `json:"col"` // zero-based first column
	Cols  int    `json:"cols"`
	Text  string `json:"text"`
	Fg    string `json:"fg"`              // default, palette index (e.g. "9"), or #rrggbb
	Bg    string `json:"bg"`              //
	FgRGB string `json:"fg_rgb"`          // the color drawn, #rrggbb
	BgRGB string `json:"bg_rgb"`          //
	Attrs string `json:"attrs,omitempty"` // bold,italic,...
}

// Inspection describes a region of the screen.
type Inspection struct {
	Runs   []Run       `json:"runs"`
	Images []ImageInfo `json:"images,omitempty"` // placements overlapping the region
}

// Inspect reports the cells of a zero-based cell rectangle as runs of equal
// style, and the images that overlap it. An empty rectangle means the whole
// screen.
func (t *Terminal) Inspect(r image.Rectangle) (Inspection, error) {
	snap, err := t.Snapshot(SnapshotOptions{})
	if err != nil {
		return Inspection{}, err
	}
	var vs vt.Snapshot
	t.sess.Do(func(v *vt.Terminal) { vs = v.Snapshot() })
	screen := image.Rect(0, 0, vs.Cols, vs.Rows)
	if r.Empty() {
		r = screen
	}
	r = r.Intersect(screen)
	var in Inspection
	for y := r.Min.Y; y < r.Max.Y; y++ {
		var cur *Run
		var curKey string
		for x := r.Min.X; x < r.Max.X; x++ {
			c := vs.Cells[y][x]
			if c.Width == 0 {
				if cur != nil {
					cur.Cols++
				}
				continue
			}
			run := styleRun(c)
			key := run.Fg + "|" + run.Bg + "|" + run.Attrs
			text := c.Text
			if text == "" {
				text = " "
			}
			if cur == nil || key != curKey {
				run.Row, run.Col = y, x
				in.Runs = append(in.Runs, run)
				cur, curKey = &in.Runs[len(in.Runs)-1], key
			}
			cur.Text += text
			cur.Cols++
		}
	}
	// Trim trailing blanks where they would not show, and drop runs that
	// are only such blanks.
	kept := in.Runs[:0]
	for _, run := range in.Runs {
		if run.Bg == "default" && !strings.Contains(run.Attrs, "reverse") && !strings.Contains(run.Attrs, "underline") {
			trimmed := strings.TrimRight(run.Text, " ")
			run.Cols -= len(run.Text) - len(trimmed)
			run.Text = trimmed
			if run.Text == "" {
				continue
			}
		}
		kept = append(kept, run)
	}
	in.Runs = kept
	for _, im := range snap.Images {
		if image.Rect(im.Col, im.Row, im.Col+im.Cols, im.Row+im.Rows).Overlaps(r) {
			in.Images = append(in.Images, im)
		}
	}
	return in, nil
}

func styleRun(c vt.Cell) Run {
	fg, bg := c.Fg, c.Bg
	fgRGB, bgRGB := resolve(fg, render.DefaultFg), resolve(bg, render.DefaultBg)
	if c.Attr&vt.Bold != 0 && fg.Kind == vt.IndexedColor && fg.Index < 8 {
		fgRGB = render.PaletteColor(fg.Index + 8) // bold brightens the 8 base colors
	}
	if c.Attr&vt.Reverse != 0 {
		fgRGB, bgRGB = bgRGB, fgRGB
	}
	return Run{Fg: colorName(fg), Bg: colorName(bg), FgRGB: hex(fgRGB), BgRGB: hex(bgRGB), Attrs: attrNames(c.Attr)}
}

func resolve(c vt.Color, def colorRGBA) colorRGBA {
	switch c.Kind {
	case vt.IndexedColor:
		return render.PaletteColor(c.Index)
	case vt.RGBColor:
		return colorRGBA{R: c.R, G: c.G, B: c.B, A: 255}
	}
	return def
}

func colorName(c vt.Color) string {
	switch c.Kind {
	case vt.IndexedColor:
		return fmt.Sprint(c.Index)
	case vt.RGBColor:
		return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
	}
	return "default"
}

func hex(c colorRGBA) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

func attrNames(a vt.Attr) string {
	var out []string
	for _, n := range []struct {
		a    vt.Attr
		name string
	}{{vt.Bold, "bold"}, {vt.Faint, "faint"}, {vt.Italic, "italic"}, {vt.Underline, "underline"},
		{vt.Blink, "blink"}, {vt.Reverse, "reverse"}, {vt.Hidden, "hidden"}, {vt.Strike, "strike"}} {
		if a&n.a != 0 {
			out = append(out, n.name)
		}
	}
	return strings.Join(out, ",")
}

type colorRGBA = color.RGBA
