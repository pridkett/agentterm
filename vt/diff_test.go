package vt

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"

	xvt "github.com/charmbracelet/x/vt"
)

// randomStream builds output from the sequences real full-screen programs
// use, so both emulators can be compared on it.
func randomStream(r *rand.Rand, cols, rows int) string {
	// Wide characters are left out: x/vt drops or splits them at the right
	// margin, where xterm wraps them. TestWideAndCombining covers them.
	words := []string{"hello", "Zoë", "Ørsted", "│box│", "═══", "x", "  ", "abcdefghij"}
	var b strings.Builder
	for range 60 {
		switch r.IntN(14) {
		case 0, 1, 2, 3:
			// Place each word where it fits, so the comparison avoids the
			// last-column pending-wrap state, where x/vt is not consistent
			// (its EL 0 clears the wrap, EL 1 keeps it). Unit tests cover wrap.
			w := words[r.IntN(len(words))]
			if n := utf8.RuneCountInString(w); n < cols-1 {
				fmt.Fprintf(&b, "\x1b[%d;%dH%s", r.IntN(rows)+1, r.IntN(cols-1-n)+1, w)
			}
		case 4:
			b.WriteString("\r\n")
		case 5:
			fmt.Fprintf(&b, "\x1b[%d;%dH", r.IntN(rows+2)+1, r.IntN(cols+2)+1)
		case 6:
			fmt.Fprintf(&b, "\x1b[%dK", r.IntN(3))
		case 7:
			// ED 1 is left out: x/vt erases the whole cursor line, not up to
			// the cursor. TestCursorMovementAndErase covers it.
			fmt.Fprintf(&b, "\x1b[%dJ", 0)
		case 8:
			fmt.Fprintf(&b, "\x1b[%d%c", r.IntN(3)+1, "ABCD"[r.IntN(4)])
		case 9:
			fmt.Fprintf(&b, "\x1b[%dL", r.IntN(2)+1)
		case 10:
			fmt.Fprintf(&b, "\x1b[%dM", r.IntN(2)+1)
		case 11:
			fmt.Fprintf(&b, "\x1b[%d@", r.IntN(3)+1)
		case 12:
			fmt.Fprintf(&b, "\x1b[%dP", r.IntN(3)+1)
		case 13:
			fmt.Fprintf(&b, "\x1b[%d;1H\t", r.IntN(rows)+1)
		}
	}
	return b.String()
}

func xvtLines(cols, rows int, out string) []string {
	e := xvt.NewEmulator(cols, rows)
	_, _ = e.WriteString(out)
	got := make([]string, rows)
	for y := range rows {
		var b strings.Builder
		for x := 0; x < cols; x++ {
			c := e.CellAt(x, y)
			switch {
			case c == nil || c.Width == 0:
			case c.Content == "":
				b.WriteByte(' ')
			default:
				b.WriteString(c.Content)
			}
		}
		got[y] = strings.TrimRight(b.String(), " ")
	}
	return got
}

// TestAgreesWithXVT compares text grids with charmbracelet/x/vt, an
// independent emulator, on reproducible random streams.
func TestAgreesWithXVT(t *testing.T) {
	failures := 0
	for seed := range uint64(400) {
		r := rand.New(rand.NewPCG(seed, 7))
		cols, rows := 8+r.IntN(30), 3+r.IntN(10)
		out := randomStream(r, cols, rows)
		ours := New(cols, rows, Options{}).with(out).Lines()
		theirs := xvtLines(cols, rows, out)
		if strings.Join(ours, "\n") != strings.Join(theirs, "\n") {
			failures++
			if failures <= 3 {
				t.Errorf("seed %d (%dx%d) stream %q\nours:   %q\ntheirs: %q", seed, cols, rows, out, ours, theirs)
			}
		}
	}
	if failures > 0 {
		t.Errorf("%d of 400 streams differ", failures)
	}
}

func (t *Terminal) with(out string) *Terminal { t.WriteString(out); return t }
