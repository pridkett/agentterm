package vt

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/pridkett/bbs-common/cells"
)

// decGraphics maps DEC special graphics characters to Unicode.
var decGraphics = map[rune]string{
	'`': "◆", 'a': "▒", 'f': "°", 'g': "±", 'h': "␤", 'i': "␋", 'j': "┘", 'k': "┐",
	'l': "┌", 'm': "└", 'n': "┼", 'o': "⎺", 'p': "⎻", 'q': "─", 'r': "⎼", 's': "⎽",
	't': "├", 'u': "┤", 'v': "┴", 'w': "┬", 'x': "│", 'y': "≤", 'z': "≥", '{': "π",
	'|': "≠", '}': "£", '~': "·",
}

func (t *Terminal) print(r rune) {
	cur := &t.scr.cur
	text := string(r)
	if cur.charset[cur.gl] {
		if g, ok := decGraphics[r]; ok {
			text = g
		}
	}
	w := cells.RuneWidth(r)
	if w == 0 {
		t.combine(text)
		return
	}
	if cur.wrap && t.modes.AutoWrap {
		t.carriageReturn()
		t.lineFeed()
	}
	if cur.X+w > t.cols {
		if t.modes.AutoWrap && cur.X > 0 {
			t.carriageReturn()
			t.lineFeed()
		} else {
			cur.X = max(t.cols-w, 0)
		}
	}
	row := t.scr.cells[cur.Y]
	if t.modes.Insert {
		t.insertChars(w)
	}
	t.clearWide(row, cur.X)
	if w == 2 {
		t.clearWide(row, cur.X+1)
	}
	cell := cur.pen
	cell.Text, cell.Width = text, uint8(w)
	row[cur.X] = cell
	if w == 2 {
		row[cur.X+1] = Cell{Width: 0, Fg: cell.Fg, Bg: cell.Bg, Attr: cell.Attr}
	}
	t.lastChar = text
	if cur.X+w >= t.cols {
		cur.X = t.cols - 1
		cur.wrap = true
	} else {
		cur.X += w
		cur.wrap = false
	}
}

// combine attaches a zero-width character to the previous cell.
func (t *Terminal) combine(text string) {
	cur := &t.scr.cur
	x, y := cur.X-1, cur.Y
	if cur.wrap {
		x = cur.X
	}
	row := t.scr.cells[y]
	if x >= 0 && row[x].Width == 0 && x > 0 {
		x--
	}
	if x < 0 || row[x].Text == "" {
		return
	}
	row[x].Text += text
	t.lastChar = row[x].Text
}

// clearWide blanks both halves of a wide character that covers column x.
func (t *Terminal) clearWide(row []Cell, x int) {
	if x < 0 || x >= len(row) {
		return
	}
	switch {
	case row[x].Width == 2 && x+1 < len(row):
		row[x+1] = blank(row[x+1])
	case row[x].Width == 0 && x > 0:
		row[x-1] = blank(row[x-1])
	}
}

func (t *Terminal) execute(b byte) {
	cur := &t.scr.cur
	switch b {
	case 0x07:
		t.bells++
	case 0x08:
		if cur.wrap {
			cur.wrap = false
		} else if cur.X > 0 {
			cur.X--
		}
	case 0x09:
		t.tab(1)
	case 0x0a, 0x0b, 0x0c:
		if t.modes.NewLine {
			t.carriageReturn()
		}
		t.lineFeed()
	case 0x0d:
		t.carriageReturn()
	case 0x0e:
		cur.gl = 1
	case 0x0f:
		cur.gl = 0
	}
}

func (t *Terminal) carriageReturn() {
	t.scr.cur.X = 0
	t.scr.cur.wrap = false
}

// lineFeed moves down a row, scrolling at the bottom margin.
func (t *Terminal) lineFeed() {
	cur := &t.scr.cur
	cur.wrap = false
	switch {
	case cur.Y == t.bot-1:
		t.scrollUp(t.top, t.bot, 1)
	case cur.Y < t.rows-1:
		cur.Y++
	}
}

func (t *Terminal) reverseIndex() {
	cur := &t.scr.cur
	cur.wrap = false
	switch {
	case cur.Y == t.top:
		t.scrollUp(t.top, t.bot, -1)
	case cur.Y > 0:
		cur.Y--
	}
}

// scrollUp moves rows [top, bot) up by n (down when negative), filling with
// blank rows in the current background.
func (t *Terminal) scrollUp(top, bot, n int) {
	if n == 0 || top >= bot {
		return
	}
	height := bot - top
	if n > height {
		n = height
	} else if n < -height {
		n = -height
	}
	g := t.scr.cells
	fill := func(y int) {
		g[y] = make([]Cell, t.cols)
		for x := range g[y] {
			g[y][x] = blank(t.scr.cur.pen)
		}
	}
	if n > 0 {
		copy(g[top:bot], g[top+n:bot])
		for y := bot - n; y < bot; y++ {
			fill(y)
		}
	} else {
		copy(g[top-n:bot], g[top:bot+n])
		for y := top; y < top-n; y++ {
			fill(y)
		}
	}
	if t.opts.Hooks.Scroll != nil {
		t.opts.Hooks.Scroll(t.AltScreen(), top, bot, n)
	}
}

func (t *Terminal) tab(n int) {
	cur := &t.scr.cur
	if cur.wrap {
		return // already past the last column, as in kitty
	}
	for ; n > 0; n-- {
		x := cur.X + 1
		for x < t.cols-1 && !t.tabs[x] {
			x++
		}
		cur.X = min(x, t.cols-1)
	}
	cur.wrap = false
}

func (t *Terminal) backTab(n int) {
	cur := &t.scr.cur
	for ; n > 0; n-- {
		x := cur.X - 1
		for x > 0 && !t.tabs[x] {
			x--
		}
		cur.X = max(x, 0)
	}
	cur.wrap = false
}

// setCursor moves to a zero-based position, relative to the scroll region
// in origin mode.
func (t *Terminal) setCursor(x, y int) {
	cur := &t.scr.cur
	if t.modes.Origin {
		y = clamp(y+t.top, t.top, t.bot-1)
	} else {
		y = clamp(y, 0, t.rows-1)
	}
	cur.X, cur.Y = clamp(x, 0, t.cols-1), y
	cur.wrap = false
}

// moveVertical moves by dy rows, stopping at the margins when inside them.
func (t *Terminal) moveVertical(dy int) {
	cur := &t.scr.cur
	lo, hi := 0, t.rows-1
	if cur.Y >= t.top && cur.Y < t.bot {
		lo, hi = t.top, t.bot-1
	}
	cur.Y = clamp(cur.Y+dy, lo, hi)
	cur.wrap = false
}

func (t *Terminal) eraseCells(y, from, to int) {
	row := t.scr.cells[y]
	from, to = clamp(from, 0, t.cols), clamp(to, 0, t.cols)
	if from >= to {
		return
	}
	t.clearWide(row, from)
	t.clearWide(row, to-1)
	for x := from; x < to; x++ {
		row[x] = blank(t.scr.cur.pen)
	}
}

func (t *Terminal) insertChars(n int) {
	cur := &t.scr.cur
	row := t.scr.cells[cur.Y]
	n = min(n, t.cols-cur.X)
	t.clearWide(row, cur.X)
	copy(row[cur.X+n:], row[cur.X:t.cols-n])
	for x := cur.X; x < cur.X+n; x++ {
		row[x] = blank(cur.pen)
	}
	if row[t.cols-1].Width == 2 {
		row[t.cols-1] = blank(row[t.cols-1])
	}
}

func (t *Terminal) deleteChars(n int) {
	cur := &t.scr.cur
	row := t.scr.cells[cur.Y]
	n = min(n, t.cols-cur.X)
	t.clearWide(row, cur.X)
	t.clearWide(row, cur.X+n-1)
	copy(row[cur.X:], row[cur.X+n:])
	for x := t.cols - n; x < t.cols; x++ {
		row[x] = blank(cur.pen)
	}
}

func (t *Terminal) saveCursor() {
	t.scr.saved = t.scr.cur
	t.scr.saved.origin = t.modes.Origin
	t.scr.hasSav = true
}

func (t *Terminal) restoreCursor() {
	if !t.scr.hasSav {
		t.scr.cur = cursor{}
		t.modes.Origin = false
		return
	}
	t.scr.cur = t.scr.saved
	t.modes.Origin = t.scr.saved.origin
	t.scr.cur.X = min(t.scr.cur.X, t.cols-1)
	t.scr.cur.Y = min(t.scr.cur.Y, t.rows-1)
}

func (t *Terminal) switchScreen(alt, clear bool) {
	target := &t.main
	if alt {
		target = &t.alt
	}
	if t.scr == target {
		return
	}
	pen := t.scr.cur.pen
	t.scr = target
	t.modes.AltScreen = alt
	if clear {
		for y := range t.rows {
			for x := range t.cols {
				t.scr.cells[y][x] = blank(Cell{})
			}
		}
		if t.opts.Hooks.Clear != nil {
			t.opts.Hooks.Clear(alt, false)
		}
	}
	t.scr.cur.pen = pen
}

func (t *Terminal) esc(cmd ansi.Cmd) {
	inter, final := cmd.Intermediate(), cmd.Final()
	switch inter {
	case '(', ')', '*', '+':
		g := int(inter - '(')
		if inter == ')' {
			g = 1
		} else if inter == '*' {
			g = 2
		} else if inter == '+' {
			g = 3
		}
		t.scr.cur.charset[g] = final == '0'
		return
	case '#':
		if final == '8' { // DECALN
			for y := range t.rows {
				for x := range t.cols {
					t.scr.cells[y][x] = Cell{Text: "E", Width: 1}
				}
			}
		}
		return
	}
	switch final {
	case '7':
		t.saveCursor()
	case '8':
		t.restoreCursor()
	case 'D':
		t.lineFeed()
	case 'E':
		t.carriageReturn()
		t.lineFeed()
	case 'H':
		t.tabs[t.scr.cur.X] = true
	case 'M':
		t.reverseIndex()
	case 'c':
		t.reset()
		t.title = ""
		if t.opts.Hooks.Clear != nil {
			t.opts.Hooks.Clear(false, true)
		}
	case '=':
		t.modes.AppKeypad = true
	case '>':
		t.modes.AppKeypad = false
	}
}

func (t *Terminal) osc(cmd int, data []byte) {
	_, text, _ := strings.Cut(string(data), ";")
	switch cmd {
	case 0, 2:
		t.title = text
		if t.opts.Hooks.Title != nil {
			t.opts.Hooks.Title(text)
		}
	case 10, 11:
		if text == "?" {
			c := "ffff/ffff/ffff"
			if cmd == 11 {
				c = "0000/0000/0000"
			}
			t.reply(fmt.Sprintf("\x1b]%d;rgb:%s\x1b\\", cmd, c))
		}
	}
}

func (t *Terminal) apc(data []byte) {
	if t.opts.Hooks.APC != nil {
		t.opts.Hooks.APC(data)
	}
}

func (t *Terminal) csi(cmd ansi.Cmd, params ansi.Params) {
	prefix, inter, final := cmd.Prefix(), cmd.Intermediate(), cmd.Final()
	p := func(i, def int) int {
		v, _, _ := params.Param(i, def)
		if v == 0 && def > 0 {
			return def
		}
		return v
	}
	cur := &t.scr.cur
	if inter == '$' && final == 'p' {
		t.reportMode(prefix == '?', p(0, 0))
		return
	}
	if inter == ' ' && final == 'q' { // DECSCUSR cursor style
		return
	}
	switch prefix {
	case '?':
		switch final {
		case 'h', 'l':
			params.ForEach(0, func(_, mode int, _ bool) { t.setPrivateMode(mode, final == 'h') })
		case 'J':
			t.eraseDisplay(p(0, 0))
		case 'K':
			t.eraseLine(p(0, 0))
		case 'n':
			if p(0, 0) == 6 {
				t.reply(fmt.Sprintf("\x1b[?%d;%dR", t.reportRow(), cur.X+1))
			}
		case 'u': // Kitty keyboard protocol query: no enhancements
			t.reply("\x1b[?0u")
		}
		return
	case '>':
		switch final {
		case 'c':
			t.reply("\x1b[>1;10;0c")
		case 'q':
			t.reply("\x1bP>|" + t.opts.Name + "\x1b\\")
		}
		return
	case '<', '=':
		return
	}
	switch final {
	case '@':
		t.insertChars(p(0, 1))
	case 'A':
		t.moveVertical(-p(0, 1))
	case 'B', 'e':
		t.moveVertical(p(0, 1))
	case 'C', 'a':
		cur.X = min(cur.X+p(0, 1), t.cols-1)
		cur.wrap = false
	case 'D':
		cur.X = max(cur.X-p(0, 1), 0)
		cur.wrap = false
	case 'E':
		t.moveVertical(p(0, 1))
		cur.X = 0
	case 'F':
		t.moveVertical(-p(0, 1))
		cur.X = 0
	case 'G', '`':
		cur.X = clamp(p(0, 1)-1, 0, t.cols-1)
		cur.wrap = false
	case 'H', 'f':
		t.setCursor(p(1, 1)-1, p(0, 1)-1)
	case 'I':
		t.tab(p(0, 1))
	case 'J':
		t.eraseDisplay(p(0, 0))
	case 'K':
		t.eraseLine(p(0, 0))
	case 'L':
		if cur.Y >= t.top && cur.Y < t.bot {
			t.scrollUp(cur.Y, t.bot, -p(0, 1))
			cur.X = 0
			cur.wrap = false
		}
	case 'M':
		if cur.Y >= t.top && cur.Y < t.bot {
			t.scrollUp(cur.Y, t.bot, p(0, 1))
			cur.X = 0
			cur.wrap = false
		}
	case 'P':
		t.deleteChars(p(0, 1))
	case 'S':
		t.scrollUp(t.top, t.bot, p(0, 1))
	case 'T':
		t.scrollUp(t.top, t.bot, -p(0, 1))
	case 'X':
		t.eraseCells(cur.Y, cur.X, cur.X+p(0, 1))
	case 'Z':
		t.backTab(p(0, 1))
	case 'b':
		if t.lastChar != "" {
			r, _ := utf8.DecodeRuneInString(t.lastChar)
			for range min(p(0, 1), t.cols*t.rows) {
				t.print(r)
			}
		}
	case 'c':
		if p(0, 0) == 0 {
			t.reply("\x1b[?62;22c")
		}
	case 'd':
		row := p(0, 1) - 1
		if t.modes.Origin {
			row = clamp(row+t.top, t.top, t.bot-1)
		}
		cur.Y = clamp(row, 0, t.rows-1)
		cur.wrap = false
	case 'g':
		switch p(0, 0) {
		case 0:
			t.tabs[cur.X] = false
		case 3:
			t.tabs = make([]bool, t.cols)
		}
	case 'h', 'l':
		params.ForEach(0, func(_, mode int, _ bool) {
			switch mode {
			case 4:
				t.modes.Insert = final == 'h'
			case 20:
				t.modes.NewLine = final == 'h'
			}
		})
	case 'm':
		t.sgr(params)
	case 'n':
		switch p(0, 0) {
		case 5:
			t.reply("\x1b[0n")
		case 6:
			t.reply(fmt.Sprintf("\x1b[%d;%dR", t.reportRow(), cur.X+1))
		}
	case 'r':
		top, bot := p(0, 1)-1, p(1, t.rows)
		if bot > t.rows {
			bot = t.rows
		}
		if top < bot-1 {
			t.top, t.bot = top, bot
			t.setCursor(0, 0)
		}
	case 's':
		t.saveCursor()
	case 'u':
		t.restoreCursor()
	case 't':
		cs := t.opts.CellSize
		switch p(0, 0) {
		case 14:
			t.reply(fmt.Sprintf("\x1b[4;%d;%dt", t.rows*cs.Y, t.cols*cs.X))
		case 16:
			t.reply(fmt.Sprintf("\x1b[6;%d;%dt", cs.Y, cs.X))
		case 18:
			t.reply(fmt.Sprintf("\x1b[8;%d;%dt", t.rows, t.cols))
		}
	}
}

func (t *Terminal) reportRow() int {
	y := t.scr.cur.Y + 1
	if t.modes.Origin {
		y -= t.top
	}
	return y
}

func (t *Terminal) eraseDisplay(mode int) {
	cur := &t.scr.cur
	switch mode {
	case 0:
		t.eraseCells(cur.Y, cur.X, t.cols)
		for y := cur.Y + 1; y < t.rows; y++ {
			t.eraseCells(y, 0, t.cols)
		}
	case 1:
		for y := 0; y < cur.Y; y++ {
			t.eraseCells(y, 0, t.cols)
		}
		t.eraseCells(cur.Y, 0, cur.X+1)
	case 2, 3:
		for y := range t.rows {
			t.eraseCells(y, 0, t.cols)
		}
		if t.opts.Hooks.Clear != nil {
			t.opts.Hooks.Clear(t.AltScreen(), false)
		}
	}
}

func (t *Terminal) eraseLine(mode int) {
	cur := &t.scr.cur
	switch mode {
	case 0:
		t.eraseCells(cur.Y, cur.X, t.cols)
	case 1:
		t.eraseCells(cur.Y, 0, cur.X+1)
	case 2:
		t.eraseCells(cur.Y, 0, t.cols)
	}
}

func (t *Terminal) setPrivateMode(mode int, on bool) {
	m := &t.modes
	switch mode {
	case 1:
		m.AppCursor = on
	case 6:
		m.Origin = on
		t.setCursor(0, 0)
	case 7:
		m.AutoWrap = on
	case 9:
		m.MouseX10 = on
	case 25:
		m.CursorVisible = on
	case 47:
		t.switchScreen(on, false)
	case 1000:
		m.MouseNormal = on
	case 1002:
		m.MouseButton = on
	case 1003:
		m.MouseAny = on
	case 1004:
		m.FocusEvents = on
	case 1005:
		m.MouseUTF8 = on
	case 1006:
		m.MouseSGR = on
	case 1015:
		m.MouseURXVT = on
	case 1016:
		m.MouseSGRPixels = on
	case 1047:
		if on {
			t.switchScreen(true, true)
		} else {
			t.switchScreen(false, false)
		}
	case 1048:
		if on {
			t.saveCursor()
		} else {
			t.restoreCursor()
		}
	case 1049:
		if on {
			t.saveCursor()
			t.switchScreen(true, true)
		} else {
			t.switchScreen(false, false)
			t.restoreCursor()
		}
	case 2004:
		m.BracketedPaste = on
	case 2026:
		m.SyncOutput = on
	}
}

func (t *Terminal) reportMode(private bool, mode int) {
	state := 0
	set := func(v bool) {
		state = 2
		if v {
			state = 1
		}
	}
	m := t.modes
	if private {
		switch mode {
		case 1:
			set(m.AppCursor)
		case 6:
			set(m.Origin)
		case 7:
			set(m.AutoWrap)
		case 9:
			set(m.MouseX10)
		case 25:
			set(m.CursorVisible)
		case 47, 1047, 1049:
			set(m.AltScreen)
		case 1000:
			set(m.MouseNormal)
		case 1002:
			set(m.MouseButton)
		case 1003:
			set(m.MouseAny)
		case 1004:
			set(m.FocusEvents)
		case 1006:
			set(m.MouseSGR)
		case 2004:
			set(m.BracketedPaste)
		case 2026:
			set(m.SyncOutput)
		}
		t.reply(fmt.Sprintf("\x1b[?%d;%d$y", mode, state))
		return
	}
	switch mode {
	case 4:
		set(m.Insert)
	case 20:
		set(m.NewLine)
	}
	t.reply(fmt.Sprintf("\x1b[%d;%d$y", mode, state))
}

func (t *Terminal) sgr(params ansi.Params) {
	pen := &t.scr.cur.pen
	if len(params) == 0 {
		*pen = Cell{}
		return
	}
	for i := 0; i < len(params); i++ {
		v := params[i].Param(0)
		switch {
		case v == 0:
			*pen = Cell{}
		case v == 1:
			pen.Attr |= Bold
		case v == 2:
			pen.Attr |= Faint
		case v == 3:
			pen.Attr |= Italic
		case v == 4:
			pen.Attr |= Underline
			if params[i].HasMore() && i+1 < len(params) {
				i++
				if params[i].Param(0) == 0 {
					pen.Attr &^= Underline
				}
			}
		case v == 5 || v == 6:
			pen.Attr |= Blink
		case v == 7:
			pen.Attr |= Reverse
		case v == 8:
			pen.Attr |= Hidden
		case v == 9:
			pen.Attr |= Strike
		case v == 21:
			pen.Attr |= Underline
		case v == 22:
			pen.Attr &^= Bold | Faint
		case v == 23:
			pen.Attr &^= Italic
		case v == 24:
			pen.Attr &^= Underline
		case v == 25:
			pen.Attr &^= Blink
		case v == 27:
			pen.Attr &^= Reverse
		case v == 28:
			pen.Attr &^= Hidden
		case v == 29:
			pen.Attr &^= Strike
		case v >= 30 && v <= 37:
			pen.Fg = Indexed(uint8(v - 30))
		case v == 38, v == 48, v == 58:
			c, n := extendedColor(params[i:])
			i += n
			if v == 38 {
				pen.Fg = c
			} else if v == 48 {
				pen.Bg = c
			}
		case v == 39:
			pen.Fg = Color{}
		case v >= 40 && v <= 47:
			pen.Bg = Indexed(uint8(v - 40))
		case v == 49:
			pen.Bg = Color{}
		case v >= 90 && v <= 97:
			pen.Fg = Indexed(uint8(v - 90 + 8))
		case v >= 100 && v <= 107:
			pen.Bg = Indexed(uint8(v - 100 + 8))
		}
	}
}

// extendedColor parses 38/48/58 colors in either "38;5;n" / "38;2;r;g;b" or
// colon form ("38:5:n", "38:2::r:g:b"). It returns the color and how many
// parameters after the first it consumed.
func extendedColor(params ansi.Params) (Color, int) {
	if len(params) < 2 {
		return Color{}, len(params) - 1
	}
	if params[0].HasMore() { // colon form: the group runs until a param without more
		group := []int{}
		n := 0
		for i := 1; i < len(params); i++ {
			group = append(group, params[i].Param(-1))
			n++
			if !params[i].HasMore() {
				break
			}
		}
		switch {
		case len(group) >= 2 && group[0] == 5:
			return Indexed(uint8(group[1])), n
		case len(group) >= 5 && group[0] == 2:
			return RGB(uint8(group[2]), uint8(group[3]), uint8(group[4])), n
		case len(group) == 4 && group[0] == 2:
			return RGB(uint8(group[1]), uint8(group[2]), uint8(group[3])), n
		}
		return Color{}, n
	}
	switch params[1].Param(0) {
	case 5:
		if len(params) > 2 {
			return Indexed(uint8(params[2].Param(0))), 2
		}
	case 2:
		if len(params) > 4 {
			return RGB(uint8(params[2].Param(0)), uint8(params[3].Param(0)), uint8(params[4].Param(0))), 4
		}
	}
	return Color{}, len(params) - 1
}
