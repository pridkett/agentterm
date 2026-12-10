// Package vt is a headless terminal emulator. It keeps the screen a terminal
// would show for a program's output: a grid of cells with colors and
// attributes, the cursor, the modes the program has set, and an alternate
// screen. It answers the questions programs ask a terminal (device attributes,
// cursor position, cell and window size in pixels) through a reply writer.
//
// Hooks report scrolling, screen clears and APC strings so a graphics layer,
// such as the Kitty image store, can keep images attached to lines.
//
// A Terminal is not safe for concurrent use; callers serialize access.
package vt

import (
	"image"
	"io"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// ColorKind says how a Color is specified.
type ColorKind uint8

const (
	// DefaultColor is the terminal's default foreground or background.
	DefaultColor ColorKind = iota
	// IndexedColor is one of the 256 palette colors.
	IndexedColor
	// RGBColor is a 24-bit color.
	RGBColor
)

// Color is a cell color.
type Color struct {
	Kind    ColorKind
	Index   uint8
	R, G, B uint8
}

// Indexed returns palette color i.
func Indexed(i uint8) Color { return Color{Kind: IndexedColor, Index: i} }

// RGB returns a 24-bit color.
func RGB(r, g, b uint8) Color { return Color{Kind: RGBColor, R: r, G: g, B: b} }

// Attr is a set of text attributes.
type Attr uint16

const (
	Bold Attr = 1 << iota
	Faint
	Italic
	Underline
	Blink
	Reverse
	Hidden
	Strike
)

// Cell is one character cell. Text holds a grapheme cluster, or "" for a
// blank cell. A wide character occupies its cell (Width 2) and the cell to
// its right (Width 0, Text "").
type Cell struct {
	Text   string
	Width  uint8
	Fg, Bg Color
	Attr   Attr
}

// Blank reports whether the cell shows no character.
func (c Cell) Blank() bool { return c.Text == "" || c.Text == " " }

// Modes are the terminal modes a program has set.
type Modes struct {
	AppCursor      bool // DECCKM: arrow keys send ESC O
	AppKeypad      bool // DECKPAM
	Origin         bool // DECOM
	AutoWrap       bool // DECAWM
	Insert         bool // IRM
	NewLine        bool // LNM
	CursorVisible  bool // DECTCEM
	AltScreen      bool // 47, 1047 or 1049
	BracketedPaste bool // 2004
	FocusEvents    bool // 1004
	SyncOutput     bool // 2026: the program is between frame updates
	MouseX10       bool // 9: report presses only
	MouseNormal    bool // 1000: presses and releases
	MouseButton    bool // 1002: plus motion with a button held
	MouseAny       bool // 1003: plus all motion
	MouseSGR       bool // 1006: SGR encoding
	MouseUTF8      bool // 1005
	MouseURXVT     bool // 1015
	MouseSGRPixels bool // 1016: SGR encoding with pixel coordinates
}

// MouseTracking reports whether the program asked for any mouse reports.
func (m Modes) MouseTracking() bool {
	return m.MouseX10 || m.MouseNormal || m.MouseButton || m.MouseAny
}

// Hooks are called while output is processed. Rows are zero-based.
type Hooks struct {
	// APC receives each APC string, such as a Kitty graphics command
	// ("G..."). It may move the cursor with MoveCursor.
	APC func(data []byte)
	// Scroll reports that rows [top, bottom) of the active screen moved up by
	// n rows (down when n is negative), as by a line feed at the bottom
	// margin, SU/SD, or inserting or deleting lines.
	Scroll func(alt bool, top, bottom, n int)
	// Clear reports that the active screen was erased (ED 2 or 3) or, when
	// both is true, that the terminal was reset.
	Clear func(alt, both bool)
	// Title reports a window title change.
	Title func(title string)
}

// Options configure a Terminal.
type Options struct {
	// Reply receives the terminal's answers to queries. Nil discards them.
	Reply io.Writer
	// CellSize is the size of a cell in pixels, reported to programs.
	// The default is 10 by 20.
	CellSize image.Point
	// Hooks observe output processing.
	Hooks Hooks
	// Name is reported by XTVERSION. The default is "agentterm".
	Name string
}

// Pos is a zero-based cell position.
type Pos struct{ X, Y int }

type cursor struct {
	Pos
	pen     Cell // attributes and colors for new text
	wrap    bool // the last column was written; the next character wraps
	origin  bool
	charset [4]bool // DEC special graphics designated per G0..G3
	gl      int     // charset shifted in (SO/SI)
}

type screen struct {
	cells  [][]Cell
	cur    cursor
	saved  cursor
	hasSav bool
}

// Terminal is the emulator.
type Terminal struct {
	cols, rows int
	main, alt  screen
	scr        *screen
	top, bot   int // scroll region [top, bot)
	tabs       []bool
	modes      Modes
	title      string
	lastChar   string
	bells      int
	gen        uint64
	parser     *ansi.Parser
	opts       Options
}

// New returns a terminal of cols by rows cells.
func New(cols, rows int, opts Options) *Terminal {
	if opts.CellSize.X <= 0 || opts.CellSize.Y <= 0 {
		opts.CellSize = image.Pt(10, 20)
	}
	if opts.Name == "" {
		opts.Name = "agentterm"
	}
	t := &Terminal{opts: opts}
	t.parser = ansi.NewParser()
	t.parser.SetDataSize(0) // unlimited: Kitty images may arrive unchunked
	t.parser.SetHandler(ansi.Handler{
		Print:     t.print,
		Execute:   t.execute,
		HandleCsi: t.csi,
		HandleEsc: t.esc,
		HandleOsc: t.osc,
		HandleApc: t.apc,
		HandleDcs: func(ansi.Cmd, ansi.Params, []byte) {},
		HandlePm:  func([]byte) {},
		HandleSos: func([]byte) {},
	})
	t.cols, t.rows = max(cols, 1), max(rows, 1)
	t.reset()
	return t
}

// Write processes program output. It never fails.
func (t *Terminal) Write(p []byte) (int, error) {
	if len(p) > 0 {
		t.parser.Parse(p)
		t.gen++
	}
	return len(p), nil
}

// WriteString processes program output.
func (t *Terminal) WriteString(s string) (int, error) { return t.Write([]byte(s)) }

// Size returns the screen size in cells.
func (t *Terminal) Size() (cols, rows int) { return t.cols, t.rows }

// CellSize returns the size of a cell in pixels.
func (t *Terminal) CellSize() image.Point { return t.opts.CellSize }

// SetCellSize changes the cell size reported to programs.
func (t *Terminal) SetCellSize(p image.Point) {
	if p.X > 0 && p.Y > 0 {
		t.opts.CellSize = p
		t.gen++
	}
}

// Cell returns the cell at (x, y) on the active screen.
func (t *Terminal) Cell(x, y int) Cell {
	if x < 0 || y < 0 || x >= t.cols || y >= t.rows {
		return Cell{}
	}
	return t.scr.cells[y][x]
}

// Cursor returns the cursor position on the active screen.
func (t *Terminal) Cursor() Pos { return t.scr.cur.Pos }

// MoveCursor places the cursor, clamped to the screen. Graphics hooks use
// it to move past an image.
func (t *Terminal) MoveCursor(x, y int) {
	t.scr.cur.X = clamp(x, 0, t.cols-1)
	t.scr.cur.Y = clamp(y, 0, t.rows-1)
	t.scr.cur.wrap = false
}

// Reply sends an answer to the program, as the terminal's own replies do.
// Graphics hooks use it to acknowledge commands.
func (t *Terminal) Reply(s string) { t.reply(s) }

// LineFeed moves the cursor down a row, scrolling at the bottom margin as a
// line feed would. Graphics hooks use it to move below an image.
func (t *Terminal) LineFeed() { t.lineFeed() }

// Modes returns the modes the program has set.
func (t *Terminal) Modes() Modes { return t.modes }

// AltScreen reports whether the alternate screen is active.
func (t *Terminal) AltScreen() bool { return t.scr == &t.alt }

// Title returns the window title the program set.
func (t *Terminal) Title() string { return t.title }

// Bells returns how many times the program rang the bell.
func (t *Terminal) Bells() int { return t.bells }

// Generation changes whenever output is processed or the terminal resized.
func (t *Terminal) Generation() uint64 { return t.gen }

// Lines returns each row's text with trailing blanks removed.
func (t *Terminal) Lines() []string {
	lines := make([]string, t.rows)
	for y := range t.rows {
		var b strings.Builder
		for _, c := range t.scr.cells[y] {
			switch {
			case c.Width == 0:
			case c.Text == "":
				b.WriteByte(' ')
			default:
				b.WriteString(c.Text)
			}
		}
		lines[y] = strings.TrimRight(b.String(), " ")
	}
	return lines
}

// Text returns the screen's text, one line per row, without trailing blank
// rows.
func (t *Terminal) Text() string {
	lines := t.Lines()
	n := len(lines)
	for n > 0 && lines[n-1] == "" {
		n--
	}
	return strings.Join(lines[:n], "\n")
}

// Snapshot is a copy of the visible screen.
type Snapshot struct {
	Cols, Rows    int
	Cells         [][]Cell
	Cursor        Pos
	CursorVisible bool
	Alt           bool
	Modes         Modes
	Title         string
	CellSize      image.Point
	Generation    uint64
}

// Snapshot copies the visible screen.
func (t *Terminal) Snapshot() Snapshot {
	cells := make([][]Cell, t.rows)
	for y := range cells {
		cells[y] = append([]Cell(nil), t.scr.cells[y]...)
	}
	return Snapshot{
		Cols: t.cols, Rows: t.rows, Cells: cells, Cursor: t.scr.cur.Pos,
		CursorVisible: t.modes.CursorVisible, Alt: t.AltScreen(), Modes: t.modes,
		Title: t.title, CellSize: t.opts.CellSize, Generation: t.gen,
	}
}

// Resize changes the screen size. Content keeps its top-left position; if
// the cursor would fall off the bottom, rows scroll up to keep it visible.
func (t *Terminal) Resize(cols, rows int) {
	cols, rows = max(cols, 1), max(rows, 1)
	if cols == t.cols && rows == t.rows {
		return
	}
	for _, s := range []*screen{&t.main, &t.alt} {
		alt := s == &t.alt
		if over := s.cur.Y - rows + 1; over > 0 {
			s.cells = s.cells[over:]
			s.cur.Y -= over
			s.saved.Y = max(s.saved.Y-over, 0)
			if t.opts.Hooks.Scroll != nil {
				t.opts.Hooks.Scroll(alt, 0, t.rows, over)
			}
		}
		grid := make([][]Cell, rows)
		for y := range grid {
			row := make([]Cell, cols)
			for x := range row {
				row[x] = blank(Cell{})
			}
			if y < len(s.cells) {
				copy(row, s.cells[y])
				if n := len(s.cells[y]); cols < n && row[cols-1].Width == 2 {
					row[cols-1] = blank(row[cols-1])
				}
			}
			grid[y] = row
		}
		s.cells = grid
		s.cur.X, s.cur.Y = min(s.cur.X, cols-1), min(s.cur.Y, rows-1)
		s.saved.X, s.saved.Y = min(s.saved.X, cols-1), min(s.saved.Y, rows-1)
		s.cur.wrap = false
	}
	t.cols, t.rows = cols, rows
	t.top, t.bot = 0, rows
	t.resetTabs()
	t.gen++
}

func (t *Terminal) reset() {
	t.main = screen{cells: t.grid()}
	t.alt = screen{cells: t.grid()}
	t.scr = &t.main
	t.top, t.bot = 0, t.rows
	t.modes = Modes{AutoWrap: true, CursorVisible: true}
	t.lastChar = ""
	t.resetTabs()
}

func (t *Terminal) grid() [][]Cell {
	g := make([][]Cell, t.rows)
	for y := range g {
		g[y] = make([]Cell, t.cols)
		for x := range g[y] {
			g[y][x] = blank(Cell{})
		}
	}
	return g
}

func (t *Terminal) resetTabs() {
	t.tabs = make([]bool, t.cols)
	for x := 8; x < t.cols; x += 8 {
		t.tabs[x] = true
	}
}

func (t *Terminal) reply(s string) {
	if t.opts.Reply != nil {
		_, _ = io.WriteString(t.opts.Reply, s)
	}
}

// blank returns an empty cell that keeps pen's background (BCE).
func blank(pen Cell) Cell { return Cell{Width: 1, Bg: pen.Bg} }

func clamp(v, lo, hi int) int { return max(lo, min(v, hi)) }
