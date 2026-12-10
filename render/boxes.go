package render

import "image"

// Block elements and box drawing are drawn from geometry rather than the
// font, so neighbouring cells join without gaps.

// boxArms holds the arms of U+2500..U+257F as four digits, left, right, up,
// down: 0 none, 1 light, 2 heavy, 3 double. Dashed lines are drawn solid and
// rounded corners square. "" falls back to the font.
var boxArms = [0x80]string{
	"1100", "2200", "0011", "0022", "1100", "2200", "0011", "0022", // ─━│┃┄┅┆┇
	"1100", "2200", "0011", "0022", "0101", "0201", "0102", "0202", // ┈┉┊┋┌┍┎┏
	"1001", "2001", "1002", "2002", "0110", "0210", "0120", "0220", // ┐┑┒┓└┕┖┗
	"1010", "2010", "1020", "2020", "0111", "0211", "0121", "0112", // ┘┙┚┛├┝┞┟
	"0122", "0221", "0212", "0222", "1011", "2011", "1021", "1012", // ┠┡┢┣┤┥┦┧
	"1022", "2021", "2012", "2022", "1101", "2101", "1201", "2201", // ┨┩┪┫┬┭┮┯
	"1102", "2102", "1202", "2202", "1110", "2110", "1210", "2210", // ┰┱┲┳┴┵┶┷
	"1120", "2120", "1220", "2220", "1111", "2111", "1211", "2211", // ┸┹┺┻┼┽┾┿
	"1121", "1112", "1122", "2121", "1221", "2112", "1212", "2221", // ╀╁╂╃╄╅╆╇
	"2212", "2122", "1222", "2222", "1100", "2200", "0011", "0022", // ╈╉╊╋╌╍╎╏
	"3300", "0033", "0301", "0103", "0303", "3001", "1003", "3003", // ═║╒╓╔╕╖╗
	"0310", "0130", "0330", "3010", "1030", "3030", "0311", "0133", // ╘╙╚╛╜╝╞╟
	"0333", "3011", "1033", "3033", "3301", "1103", "3303", "3310", // ╠╡╢╣╤╥╦╧
	"1130", "3330", "3311", "1133", "3333", "0101", "1001", "1010", // ╨╩╪╫╬╭╮╯
	"0110", "", "", "", "1000", "0010", "0100", "0001", // ╰╱╲╳╴╵╶╷
	"2000", "0020", "0200", "0002", "1200", "0012", "2100", "0021", // ╸╹╺╻╼╽╾╿
}

// procedural reports whether r is drawn from geometry.
func procedural(r rune) bool {
	switch {
	case r >= 0x2580 && r <= 0x259f:
		return true
	case r >= 0x2500 && r <= 0x257f:
		return boxArms[r-0x2500] != ""
	}
	return false
}

// lineThickness is the width of a light line in a cell w pixels wide.
func lineThickness(w int) int { return max(1, (w+5)/10) }

// proceduralMask draws r into a w by h alpha mask.
func proceduralMask(r rune, w, h int) *image.Alpha {
	m := image.NewAlpha(image.Rect(0, 0, w, h))
	if r >= 0x2580 {
		drawBlock(m, r, w, h)
	} else {
		drawBox(m, boxArms[r-0x2500], w, h)
	}
	return m
}

func fill(m *image.Alpha, r image.Rectangle, a uint8) {
	r = r.Intersect(m.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := m.Pix[m.PixOffset(r.Min.X, y):m.PixOffset(r.Max.X, y)]
		for i := range row {
			row[i] = a
		}
	}
}

func drawBlock(m *image.Alpha, r rune, w, h int) {
	// x(n) and y(n) split the cell at n eighths from the left and from the
	// bottom, so complementary blocks share their edges.
	x := func(n int) int { return (w*n + 4) / 8 }
	y := func(n int) int { return h - (h*n+4)/8 }
	mx, my := x(4), y(4)
	rect := func(x0, y0, x1, y1 int) { fill(m, image.Rect(x0, y0, x1, y1), 0xff) }
	switch {
	case r == 0x2580: // ▀
		rect(0, 0, w, my)
	case r >= 0x2581 && r <= 0x2588: // ▁..█
		rect(0, y(int(r-0x2580)), w, h)
	case r >= 0x2589 && r <= 0x258f: // ▉..▏
		rect(0, 0, x(int(0x2590-r)), h)
	case r == 0x2590: // ▐
		rect(mx, 0, w, h)
	case r >= 0x2591 && r <= 0x2593: // ░▒▓
		fill(m, m.Rect, [...]uint8{0x40, 0x80, 0xc0}[r-0x2591])
	case r == 0x2594: // ▔
		rect(0, 0, w, h-y(1))
	case r == 0x2595: // ▕
		rect(w-x(1), 0, w, h)
	default: // quadrants ▖..▟: bits are upper left, upper right, lower left, lower right
		q := [...]uint8{0b0010, 0b0001, 0b1000, 0b1011, 0b1001, 0b1110, 0b1101, 0b0100, 0b0110, 0b0111}[r-0x2596]
		if q&0b1000 != 0 {
			rect(0, 0, mx, my)
		}
		if q&0b0100 != 0 {
			rect(mx, 0, w, my)
		}
		if q&0b0010 != 0 {
			rect(0, my, mx, h)
		}
		if q&0b0001 != 0 {
			rect(mx, my, w, h)
		}
	}
}

func drawBox(m *image.Alpha, arms string, w, h int) {
	l, r, u, d := arms[0]-'0', arms[1]-'0', arms[2]-'0', arms[3]-'0'
	t := lineThickness(w)
	// Horizontal lines run along x; the vertical lines are perpendicular.
	linePass(w, h, l, r, u, d, t, func(a0, a1, c0, c1 int) {
		fill(m, image.Rect(a0, c0, a1, c1), 0xff)
	})
	linePass(h, w, u, d, l, r, t, func(a0, a1, c0, c1 int) {
		fill(m, image.Rect(c0, a0, c1, a1), 0xff)
	})
}

type span struct{ lo, hi int }

func band(c, thick int) span { return span{c - thick/2, c - thick/2 + thick} }

// linePass draws the arms that run along one axis. along and across are the
// cell's length along that axis and across it; lo and hi are the arms
// reaching the edges at along 0 and along end; pLo and pHi are the
// perpendicular arms on the across 0 and across end sides. set fills
// [a0, a1) along by [c0, c1) across.
func linePass(along, across int, lo, hi, pLo, pHi uint8, t int, set func(a0, a1, c0, c1 int)) {
	thick := func(w uint8) int {
		if w == 2 {
			return 2 * t
		}
		return t
	}
	pc := along / 2
	pw := max(pLo, pHi)
	pb := band(pc, thick(pw))
	pdLo := span{pb.lo - t, pb.lo}       // double perpendicular line nearer along 0
	pdHi := span{pb.lo + t, pb.lo + 2*t} // and nearer along end
	cb := band(across/2, t)              // centre of a double line pair
	dLo, dHi := span{cb.lo - t, cb.lo}, span{cb.lo + t, cb.lo + 2*t}

	arm := func(w uint8, atLo bool) {
		if w == 0 {
			return
		}
		type line struct {
			s    span
			side int // 0 single, 1 across-low line of a double, 2 across-high line
		}
		lines := []line{{band(across/2, thick(w)), 0}}
		if w == 3 {
			lines = []line{{dLo, 1}, {dHi, 2}}
		}
		for _, ln := range lines {
			var end, start int // end of a low arm, start of a high arm
			switch {
			case pw == 0:
				b := band(pc, thick(w))
				end, start = b.hi, b.lo
			case pw == 3 && w == 3:
				same := (ln.side == 1 && pLo != 0) || (ln.side == 2 && pHi != 0)
				if same { // turns into the nearer perpendicular line
					end, start = pdLo.hi, pdHi.lo
				} else {
					end, start = pdHi.hi, pdLo.lo
				}
			case pw == 3:
				through := pLo != 0 && pHi != 0
				end, start = pdHi.hi, pdLo.lo
				if through && hi == 0 {
					end = pdLo.hi
				}
				if through && lo == 0 {
					start = pdHi.lo
				}
			default:
				end, start = pb.hi, pb.lo
			}
			if atLo {
				set(0, end, ln.s.lo, ln.s.hi)
			} else {
				set(start, along, ln.s.lo, ln.s.hi)
			}
		}
	}
	arm(lo, true)
	arm(hi, false)
}
