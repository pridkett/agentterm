package render

import (
	"image/color"

	"github.com/pridkett/agentterm/vt"
)

// Default colors for cells that use the terminal's default foreground or
// background.
var (
	DefaultFg = color.RGBA{0xd0, 0xd0, 0xd0, 0xff}
	DefaultBg = color.RGBA{0x00, 0x00, 0x00, 0xff}
)

var base16 = [16]color.RGBA{
	{0x00, 0x00, 0x00, 0xff}, {0xcd, 0x00, 0x00, 0xff}, {0x00, 0xcd, 0x00, 0xff}, {0xcd, 0xcd, 0x00, 0xff},
	{0x00, 0x00, 0xee, 0xff}, {0xcd, 0x00, 0xcd, 0xff}, {0x00, 0xcd, 0xcd, 0xff}, {0xe5, 0xe5, 0xe5, 0xff},
	{0x7f, 0x7f, 0x7f, 0xff}, {0xff, 0x00, 0x00, 0xff}, {0x00, 0xff, 0x00, 0xff}, {0xff, 0xff, 0x00, 0xff},
	{0x5c, 0x5c, 0xff, 0xff}, {0xff, 0x00, 0xff, 0xff}, {0x00, 0xff, 0xff, 0xff}, {0xff, 0xff, 0xff, 0xff},
}

var cubeLevels = [6]uint8{0, 95, 135, 175, 215, 255}

// PaletteColor returns color i of the standard xterm 256-color palette: the
// 16 base colors, a 6x6x6 color cube and a 24-step grayscale ramp.
func PaletteColor(i uint8) color.RGBA {
	switch {
	case i < 16:
		return base16[i]
	case i < 232:
		n := i - 16
		return color.RGBA{cubeLevels[n/36], cubeLevels[n/6%6], cubeLevels[n%6], 0xff}
	default:
		g := 8 + 10*(i-232)
		return color.RGBA{g, g, g, 0xff}
	}
}

func resolve(c vt.Color, def color.RGBA) color.RGBA {
	switch c.Kind {
	case vt.IndexedColor:
		return PaletteColor(c.Index)
	case vt.RGBColor:
		return color.RGBA{c.R, c.G, c.B, 0xff}
	default:
		return def
	}
}

// cellColors returns the foreground and background a cell is drawn with.
// invert swaps them once more, for the cursor.
func cellColors(c vt.Cell, invert bool) (fg, bg color.RGBA) {
	f := c.Fg
	if c.Attr&vt.Bold != 0 && f.Kind == vt.IndexedColor && f.Index < 8 {
		f.Index += 8
	}
	fg, bg = resolve(f, DefaultFg), resolve(c.Bg, DefaultBg)
	if (c.Attr&vt.Reverse != 0) != invert {
		fg, bg = bg, fg
	}
	if c.Attr&vt.Faint != 0 {
		fg = color.RGBA{avg(fg.R, bg.R), avg(fg.G, bg.G), avg(fg.B, bg.B), 0xff}
	}
	return fg, bg
}

func avg(a, b uint8) uint8 { return uint8((uint16(a) + uint16(b)) / 2) }
