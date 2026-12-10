package vt

import (
	"bytes"
	"image"
	"strings"
	"testing"
)

func run(cols, rows int, out string) *Terminal {
	t := New(cols, rows, Options{})
	t.WriteString(out)
	return t
}

func lines(t *Terminal) string { return strings.Join(t.Lines(), "|") }

func TestPrintWrapAndScroll(t *testing.T) {
	// "abcde" fills row 0 and "fg" wraps; two more lines scroll both rows off.
	term := run(5, 3, "abcdefg\r\nhi\r\nxyz\r\nend")
	if got := lines(term); got != "hi|xyz|end" {
		t.Fatalf("lines = %q", got)
	}
}

func TestScrollKeepsLastRows(t *testing.T) {
	term := run(5, 3, "1\r\n2\r\n3\r\n4")
	if got := lines(term); got != "2|3|4" {
		t.Fatalf("lines = %q", got)
	}
	if c := term.Cursor(); c != (Pos{1, 2}) {
		t.Fatalf("cursor = %v", c)
	}
}

func TestPendingWrap(t *testing.T) {
	term := run(3, 2, "abc")
	if c := term.Cursor(); c != (Pos{2, 0}) {
		t.Fatalf("cursor after filling the row = %v", c)
	}
	term.WriteString("\r\nd") // CR clears the pending wrap: no blank line
	if got := lines(term); got != "abc|d" {
		t.Fatalf("lines = %q", got)
	}
	term = run(3, 2, "\x1b[?7labcdef")
	if got := lines(term); got != "abf|" {
		t.Fatalf("without autowrap = %q", got)
	}
}

func TestWideAndCombining(t *testing.T) {
	term := run(6, 2, "日本é")
	if got := lines(term); got != "日本e\u0301|" {
		t.Fatalf("lines = %q", got)
	}
	if c := term.Cell(0, 0); c.Width != 2 || term.Cell(1, 0).Width != 0 {
		t.Fatalf("wide cell widths = %d %d", c.Width, term.Cell(1, 0).Width)
	}
	// A wide character that does not fit wraps whole.
	term = run(3, 2, "ab日")
	if got := lines(term); got != "ab|日" {
		t.Fatalf("wrap wide = %q", got)
	}
	// Overwriting half of a wide character blanks the other half.
	term = run(4, 1, "日本\x1b[2Gx")
	if got := lines(term); got != " x本" {
		t.Fatalf("overwrite half = %q", got)
	}
}

func TestCursorMovementAndErase(t *testing.T) {
	term := run(10, 4, "line1\r\nline2\r\nline3\x1b[2;3H\x1b[K")
	if got := lines(term); got != "line1|li|line3|" {
		t.Fatalf("EL 0 = %q", got)
	}
	term.WriteString("\x1b[1;3H\x1b[1K")
	if got := lines(term); got != "   e1|li|line3|" {
		t.Fatalf("EL 1 = %q", got)
	}
	term.WriteString("\x1b[3;1H\x1b[2K\x1b[A\x1b[2C!")
	if got := lines(term); got != "   e1|li!||" {
		t.Fatalf("CUU/CUF = %q", got)
	}
	term.WriteString("\x1b[2;1H\x1b[J")
	if got := lines(term); got != "   e1|||" {
		t.Fatalf("ED 0 = %q", got)
	}
	term.WriteString("\x1b[10;10H")
	if c := term.Cursor(); c != (Pos{9, 3}) {
		t.Fatalf("CUP clamps to %v", c)
	}
}

func TestInsertDeleteCharsAndLines(t *testing.T) {
	term := run(6, 3, "abcdef\x1b[1;2H\x1b[2@")
	if got := lines(term); got != "a  bcd||" {
		t.Fatalf("ICH = %q", got)
	}
	term.WriteString("\x1b[2P")
	if got := lines(term); got != "abcd||" {
		t.Fatalf("DCH = %q", got)
	}
	term = run(3, 3, "a\r\nb\r\nc\x1b[1;1H\x1b[L")
	if got := lines(term); got != "|a|b" {
		t.Fatalf("IL = %q", got)
	}
	term.WriteString("\x1b[M")
	if got := lines(term); got != "a|b|" {
		t.Fatalf("DL = %q", got)
	}
	term = run(4, 1, "abcd\x1b[1G\x1b[2X")
	if got := lines(term); got != "  cd" {
		t.Fatalf("ECH = %q", got)
	}
	term = run(5, 1, "x\x1b[3b")
	if got := lines(term); got != "xxxx" {
		t.Fatalf("REP = %q", got)
	}
}

func TestScrollRegionAndHooks(t *testing.T) {
	var scrolls []string
	term := New(4, 5, Options{Hooks: Hooks{Scroll: func(alt bool, top, bot, n int) {
		scrolls = append(scrolls, strings.Join([]string{boolStr(alt), itoa(top), itoa(bot), itoa(n)}, ","))
	}}})
	term.WriteString("A\r\nB\r\nC\r\nD\r\nE\x1b[2;4r\x1b[4;1H\nx")
	if got := lines(term); got != "A|C|D|x|E" {
		t.Fatalf("region scroll = %q", got)
	}
	term.WriteString("\x1b[2;1H\x1bM")
	if got := lines(term); got != "A||C|D|E" {
		t.Fatalf("reverse index = %q", got)
	}
	term.WriteString("\x1b[r\x1b[2S")
	if got := lines(term); got != "C|D|E||" {
		t.Fatalf("SU = %q", got)
	}
	if want := "false,1,4,1|false,1,4,-1|false,0,5,2"; strings.Join(scrolls, "|") != want {
		t.Fatalf("scroll hooks = %q, want %q", strings.Join(scrolls, "|"), want)
	}
}

func TestOriginMode(t *testing.T) {
	term := run(5, 5, "\x1b[2;4r\x1b[?6h\x1b[1;1Hx\x1b[9;1Hy")
	if got := lines(term); got != "|x||y|" {
		t.Fatalf("origin = %q", got)
	}
}

func TestAltScreen(t *testing.T) {
	var clears []string
	term := New(5, 2, Options{Hooks: Hooks{Clear: func(alt, both bool) { clears = append(clears, boolStr(alt)+boolStr(both)) }}})
	term.WriteString("main\x1b[?1049hALT")
	if !term.AltScreen() || lines(term) != "ALT|" {
		t.Fatalf("alt = %v %q", term.AltScreen(), lines(term))
	}
	term.WriteString("\x1b[?1049l")
	if term.AltScreen() || lines(term) != "main|" || term.Cursor() != (Pos{4, 0}) {
		t.Fatalf("back on main = %q %v", lines(term), term.Cursor())
	}
	term.WriteString("\x1b[2J\x1bc")
	if strings.Join(clears, " ") != "truefalse falsefalse falsetrue" {
		t.Fatalf("clear hooks = %v", clears)
	}
}

func TestSGR(t *testing.T) {
	term := run(20, 1, "\x1b[1;31;44mA\x1b[38;5;200;48;2;1;2;3mB\x1b[38:2::9:8:7;4;7mC\x1b[0mD\x1b[92;103mE")
	cases := []Cell{
		{Text: "A", Width: 1, Fg: Indexed(1), Bg: Indexed(4), Attr: Bold},
		{Text: "B", Width: 1, Fg: Indexed(200), Bg: RGB(1, 2, 3), Attr: Bold},
		{Text: "C", Width: 1, Fg: RGB(9, 8, 7), Bg: RGB(1, 2, 3), Attr: Bold | Underline | Reverse},
		{Text: "D", Width: 1},
		{Text: "E", Width: 1, Fg: Indexed(10), Bg: Indexed(11)},
	}
	for i, want := range cases {
		if got := term.Cell(i, 0); got != want {
			t.Errorf("cell %d = %+v, want %+v", i, got, want)
		}
	}
}

func TestEraseKeepsBackground(t *testing.T) {
	term := run(3, 1, "\x1b[44m\x1b[2J")
	if c := term.Cell(2, 0); c.Bg != Indexed(4) {
		t.Fatalf("erased cell background = %+v", c.Bg)
	}
}

func TestTabs(t *testing.T) {
	term := run(20, 1, "a\tb\x1b[3g\x1b[1;4H\x1bH\x1b[1G\tc")
	if got := lines(term); got != "a  c    b" {
		t.Fatalf("tabs = %q", got)
	}
}

func TestDECSpecialGraphics(t *testing.T) {
	term := run(6, 1, "\x1b(0lqk\x1b(Bq\x0e")
	if got := lines(term); got != "┌─┐q" {
		t.Fatalf("line drawing = %q", got)
	}
}

func TestModes(t *testing.T) {
	term := run(5, 1, "\x1b[?1h\x1b[?25l\x1b[?1000;1006h\x1b[?2004h\x1b[4h\x1b[?2026h")
	m := term.Modes()
	if !m.AppCursor || m.CursorVisible || !m.MouseNormal || !m.MouseSGR || !m.BracketedPaste || !m.Insert || !m.SyncOutput || !m.MouseTracking() {
		t.Fatalf("modes = %+v", m)
	}
	term.WriteString("\x1b[?1000l\x1b[?2026l")
	if term.Modes().MouseTracking() || term.Modes().SyncOutput {
		t.Fatalf("modes after reset = %+v", term.Modes())
	}
}

func TestReplies(t *testing.T) {
	var out bytes.Buffer
	term := New(80, 24, Options{Reply: &out, CellSize: image.Pt(9, 18)})
	term.WriteString("\x1b[c\x1b[5n\x1b[3;7H\x1b[6n\x1b[14t\x1b[16t\x1b[18t\x1b[?2004h\x1b[?2004$p\x1b[?1049$p\x1b[>q\x1b]11;?\x07\x1b[?u")
	want := "\x1b[?62;22c\x1b[0n\x1b[3;7R\x1b[4;432;720t\x1b[6;18;9t\x1b[8;24;80t\x1b[?2004;1$y\x1b[?1049;2$y\x1bP>|agentterm\x1b\\\x1b]11;rgb:0000/0000/0000\x1b\\\x1b[?0u"
	if out.String() != want {
		t.Fatalf("replies = %q\nwant      %q", out.String(), want)
	}
}

func TestAPCHook(t *testing.T) {
	var got []string
	term := New(10, 2, Options{})
	term.opts.Hooks.APC = func(data []byte) {
		got = append(got, string(data))
		term.MoveCursor(term.Cursor().X+3, term.Cursor().Y)
	}
	term.WriteString("a\x1b_Gi=1,a=q;AAAA\x1b\\b")
	if len(got) != 1 || got[0] != "Gi=1,a=q;AAAA" {
		t.Fatalf("apc = %q", got)
	}
	if l := lines(term); l != "a   b|" {
		t.Fatalf("cursor moved by hook: %q", l)
	}
}

func TestResize(t *testing.T) {
	var scrolls int
	term := New(5, 4, Options{Hooks: Hooks{Scroll: func(_ bool, _, _, n int) { scrolls += n }}})
	term.WriteString("1\r\n2\r\n3\r\n4")
	term.Resize(3, 2)
	if got := lines(term); got != "3|4" || term.Cursor() != (Pos{1, 1}) || scrolls != 2 {
		t.Fatalf("shrink = %q cursor %v scrolls %d", got, term.Cursor(), scrolls)
	}
	term.Resize(6, 3)
	if got := lines(term); got != "3|4|" {
		t.Fatalf("grow = %q", got)
	}
	cols, rows := term.Size()
	if cols != 6 || rows != 3 {
		t.Fatalf("size = %d,%d", cols, rows)
	}
}

func TestTitleTextAndSnapshot(t *testing.T) {
	term := run(8, 4, "\x1b]2;Game\x07hello\r\n\r\n")
	if term.Title() != "Game" || term.Text() != "hello" {
		t.Fatalf("title %q text %q", term.Title(), term.Text())
	}
	s := term.Snapshot()
	s.Cells[0][0].Text = "X"
	if term.Cell(0, 0).Text != "h" {
		t.Fatal("snapshot shares cells with the terminal")
	}
	if term.Generation() == 0 {
		t.Fatal("generation did not advance")
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func itoa(n int) string {
	if n < 0 {
		return "-" + itoa(-n)
	}
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

func TestEraseToCursorIsInclusive(t *testing.T) {
	// The cursor is at row 1, column 4 after CUU; ED 1 erases through it.
	term := run(11, 4, "\r\n│box│abcdefghij\x1b[1A\x1b[1J")
	if got := lines(term); got != "|     abcdef|ghij|" {
		t.Fatalf("ED 1 = %q", got)
	}
}

func TestPendingWrapSurvivesEraseAndTab(t *testing.T) {
	// As in kitty, only cursor movement clears the pending wrap.
	term := run(6, 3, "Ørsted\x1b[1K\tx")
	if got := lines(term); got != "|x|" {
		t.Fatalf("erase then tab then print = %q", got)
	}
	term = run(6, 2, "Ørsted\x1b[1Mx") // DL moves to column 0 and clears it
	if got := lines(term); got != "x|" {
		t.Fatalf("DL then print = %q", got)
	}
}
