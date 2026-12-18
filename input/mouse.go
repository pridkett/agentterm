package input

import (
	"errors"
	"fmt"
	"image"
	"unicode/utf8"

	"github.com/pridkett/agentterm/vt"
)

// Button is a mouse button or wheel direction.
type Button int

// The mouse buttons.
const (
	NoButton Button = iota
	Left
	Middle
	Right
	WheelUp
	WheelDown
	WheelLeft
	WheelRight
)

var buttonNames = [...]string{"none", "left", "middle", "right", "wheelup", "wheeldown", "wheelleft", "wheelright"}

func (b Button) String() string {
	if b >= 0 && int(b) < len(buttonNames) {
		return buttonNames[b]
	}
	return fmt.Sprintf("Button(%d)", int(b))
}

func (b Button) wheel() bool { return b >= WheelUp && b <= WheelRight }

// code is the xterm button number without motion or modifier bits.
func (b Button) code() int {
	switch b {
	case Left:
		return 0
	case Middle:
		return 1
	case Right:
		return 2
	case WheelUp:
		return 64
	case WheelDown:
		return 65
	case WheelLeft:
		return 66
	case WheelRight:
		return 67
	}
	return 3 // NoButton
}

// Action is what happened to the mouse.
type Action int

// The mouse actions. Move with a Button set is a drag.
const (
	Press Action = iota
	Release
	Move
)

func (a Action) String() string {
	switch a {
	case Press:
		return "press"
	case Release:
		return "release"
	case Move:
		return "move"
	}
	return fmt.Sprintf("Action(%d)", int(a))
}

// Mouse is one mouse event.
type Mouse struct {
	Action Action
	Button Button
	X, Y   int // zero-based cell
	// PX and PY are the zero-based pixel position, used by SGR-pixels mode
	// (1016). When both are zero they are derived from the cell: the middle
	// of cell (X, Y) given the cell size.
	PX, PY           int
	Shift, Alt, Ctrl bool
}

var (
	// ErrMouseOff means the program has not enabled mouse reporting.
	ErrMouseOff = errors.New("input: the program has not enabled mouse reporting")
	// ErrNotReported means the program's mouse mode does not report this
	// event, such as motion under mode 1000 or a release under mode 9.
	ErrNotReported = errors.New("input: the program's mouse mode does not report this event")
)

// trackingLevel is the most permissive tracking mode set.
func trackingLevel(m vt.Modes) int {
	switch {
	case m.MouseAny:
		return 1003
	case m.MouseButton:
		return 1002
	case m.MouseNormal:
		return 1000
	case m.MouseX10:
		return 9
	}
	return 0
}

// EncodeMouse encodes a mouse event as the program asked for it. It returns
// ErrMouseOff when no tracking mode is set and ErrNotReported when the mode
// set does not report the event.
func EncodeMouse(ev Mouse, m vt.Modes, cellSize image.Point) ([]byte, error) {
	level := trackingLevel(m)
	if level == 0 {
		return nil, ErrMouseOff
	}
	if ev.Button < NoButton || ev.Button > WheelRight {
		return nil, fmt.Errorf("input: unknown mouse button %d", int(ev.Button))
	}
	if ev.X < 0 || ev.Y < 0 {
		return nil, fmt.Errorf("input: mouse position (%d,%d) is negative", ev.X, ev.Y)
	}
	switch ev.Action {
	case Press:
		if ev.Button == NoButton {
			return nil, errors.New("input: a mouse press needs a button")
		}
	case Release:
		if level == 9 || ev.Button.wheel() {
			return nil, fmt.Errorf("%w: %s release under mode %d", ErrNotReported, ev.Button, level)
		}
	case Move:
		if ev.Button.wheel() {
			return nil, errors.New("input: a wheel cannot be held during motion")
		}
		if level < 1002 || (ev.Button == NoButton && level < 1003) {
			return nil, fmt.Errorf("%w: motion with button %s under mode %d", ErrNotReported, ev.Button, level)
		}
	default:
		return nil, fmt.Errorf("input: unknown mouse action %d", int(ev.Action))
	}

	b := ev.Button.code()
	if ev.Action == Move {
		b += 32
	}
	if level != 9 {
		if ev.Shift {
			b += 4
		}
		if ev.Alt {
			b += 8
		}
		if ev.Ctrl {
			b += 16
		}
	}
	final := byte('M')
	if ev.Action == Release {
		final = 'm'
	}

	switch {
	case m.MouseSGRPixels:
		px, py := ev.PX, ev.PY
		if px == 0 && py == 0 {
			px = ev.X*cellSize.X + cellSize.X/2
			py = ev.Y*cellSize.Y + cellSize.Y/2
		}
		if px < 0 || py < 0 {
			return nil, fmt.Errorf("input: mouse pixel position (%d,%d) is negative", px, py)
		}
		return fmt.Appendf(nil, "\x1b[<%d;%d;%d%c", b, px+1, py+1, final), nil
	case m.MouseSGR:
		return fmt.Appendf(nil, "\x1b[<%d;%d;%d%c", b, ev.X+1, ev.Y+1, final), nil
	}

	// The older encodings cannot say which button was released.
	if ev.Action == Release {
		b = b&^3 | 3
	}
	switch {
	case m.MouseURXVT:
		return fmt.Appendf(nil, "\x1b[%d;%d;%dM", b+32, ev.X+1, ev.Y+1), nil
	case m.MouseUTF8:
		// xterm limits each value to a two-byte UTF-8 sequence.
		const limit = 0x7ff
		if ev.X+33 > limit || ev.Y+33 > limit {
			return nil, fmt.Errorf("input: mouse position (%d,%d) is beyond what UTF-8 mouse mode can report", ev.X, ev.Y)
		}
		out := []byte("\x1b[M")
		out = utf8.AppendRune(out, rune(b+32))
		out = utf8.AppendRune(out, rune(ev.X+33))
		out = utf8.AppendRune(out, rune(ev.Y+33))
		return out, nil
	}
	if ev.X+33 > 255 || ev.Y+33 > 255 {
		return nil, fmt.Errorf("input: mouse position (%d,%d) is beyond column/row 223, which X10 mouse encoding cannot report", ev.X, ev.Y)
	}
	return []byte{0x1b, '[', 'M', byte(b + 32), byte(ev.X + 33), byte(ev.Y + 33)}, nil
}

// Click returns the bytes for pressing and releasing button b at cell (x, y).
// When the mode does not report releases (mode 9, or a wheel), only the
// press is returned.
func Click(b Button, x, y int, m vt.Modes, cellSize image.Point) ([]byte, error) {
	return (Mouse{Button: b, X: x, Y: y}).Click(m, cellSize)
}

// Click encodes a press and release with the same modifiers and pixel
// position. It ignores ev.Action and omits unsupported releases.
func (ev Mouse) Click(m vt.Modes, cellSize image.Point) ([]byte, error) {
	ev.Action = Press
	press, err := EncodeMouse(ev, m, cellSize)
	if err != nil {
		return nil, err
	}
	ev.Action = Release
	release, err := EncodeMouse(ev, m, cellSize)
	if errors.Is(err, ErrNotReported) {
		return press, nil
	}
	if err != nil {
		return nil, err
	}
	return append(press, release...), nil
}

// Focus returns the focus-in (CSI I) or focus-out (CSI O) report when the
// program enabled focus events (1004), and nil otherwise.
func Focus(in bool, m vt.Modes) []byte {
	if !m.FocusEvents {
		return nil
	}
	if in {
		return []byte("\x1b[I")
	}
	return []byte("\x1b[O")
}
