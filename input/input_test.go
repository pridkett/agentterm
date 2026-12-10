package input

import (
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/pridkett/agentterm/vt"
)

var (
	normal    = vt.Modes{}
	appCursor = vt.Modes{AppCursor: true}
)

func TestKey(t *testing.T) {
	tests := []struct {
		name  string
		modes vt.Modes
		want  string
	}{
		// Plain named keys and aliases.
		{"enter", normal, "\r"},
		{"Enter", normal, "\r"},
		{"RETURN", normal, "\r"},
		{"tab", normal, "\t"},
		{"esc", normal, "\x1b"},
		{"escape", normal, "\x1b"},
		{"backspace", normal, "\x7f"},
		{"bs", normal, "\x7f"},
		{"space", normal, " "},
		{"delete", normal, "\x1b[3~"},
		{"del", normal, "\x1b[3~"},
		{"insert", normal, "\x1b[2~"},
		{"ins", normal, "\x1b[2~"},
		{"pgup", normal, "\x1b[5~"},
		{"pageup", normal, "\x1b[5~"},
		{"pgdn", normal, "\x1b[6~"},
		{"pagedown", normal, "\x1b[6~"},
		{"pgdown", normal, "\x1b[6~"},

		// Legacy keys with modifiers.
		{"shift+tab", normal, "\x1b[Z"},
		{"alt+shift+tab", normal, "\x1b\x1b[Z"},
		{"alt+tab", normal, "\x1b\t"},
		{"ctrl+backspace", normal, "\x08"},
		{"alt+backspace", normal, "\x1b\x7f"},
		{"alt+enter", normal, "\x1b\r"},
		{"shift+enter", normal, "\r"},
		{"alt+esc", normal, "\x1b\x1b"},
		{"ctrl+space", normal, "\x00"},
		{"alt+space", normal, "\x1b "},

		// Cursor keys, normal and application mode.
		{"up", normal, "\x1b[A"},
		{"down", normal, "\x1b[B"},
		{"right", normal, "\x1b[C"},
		{"left", normal, "\x1b[D"},
		{"home", normal, "\x1b[H"},
		{"end", normal, "\x1b[F"},
		{"up", appCursor, "\x1bOA"},
		{"down", appCursor, "\x1bOB"},
		{"right", appCursor, "\x1bOC"},
		{"left", appCursor, "\x1bOD"},
		{"home", appCursor, "\x1bOH"},
		{"end", appCursor, "\x1bOF"},
		// Modified cursor keys always use CSI 1;mod.
		{"shift+up", normal, "\x1b[1;2A"},
		{"alt+down", normal, "\x1b[1;3B"},
		{"alt+shift+right", normal, "\x1b[1;4C"},
		{"ctrl+left", appCursor, "\x1b[1;5D"},
		{"ctrl+shift+home", normal, "\x1b[1;6H"},
		{"ctrl+alt+end", normal, "\x1b[1;7F"},
		{"ctrl+alt+shift+up", appCursor, "\x1b[1;8A"},
		{"meta+up", normal, "\x1b[1;3A"},
		{"opt+up", normal, "\x1b[1;3A"},

		// Function keys, unaffected by AppCursor.
		{"f1", normal, "\x1bOP"},
		{"f2", appCursor, "\x1bOQ"},
		{"f3", normal, "\x1bOR"},
		{"F4", normal, "\x1bOS"},
		{"f5", normal, "\x1b[15~"},
		{"f6", normal, "\x1b[17~"},
		{"f7", normal, "\x1b[18~"},
		{"f8", normal, "\x1b[19~"},
		{"f9", normal, "\x1b[20~"},
		{"f10", normal, "\x1b[21~"},
		{"f11", normal, "\x1b[23~"},
		{"f12", normal, "\x1b[24~"},
		{"shift+f1", normal, "\x1b[1;2P"},
		{"ctrl+f4", normal, "\x1b[1;5S"},
		{"shift+f5", normal, "\x1b[15;2~"},
		{"ctrl+alt+f12", normal, "\x1b[24;7~"},
		{"ctrl+delete", normal, "\x1b[3;5~"},
		{"shift+pgup", normal, "\x1b[5;2~"},
		{"alt+insert", normal, "\x1b[2;3~"},

		// Characters.
		{"a", normal, "a"},
		{"A", normal, "A"},
		{"shift+a", normal, "A"},
		{"Shift+A", normal, "A"},
		{"1", normal, "1"},
		{"+", normal, "+"},
		{"é", normal, "é"},
		{"日", normal, "日"},
		{"shift+é", normal, "É"},
		{"ctrl+a", normal, "\x01"},
		{"ctrl+c", normal, "\x03"},
		{"ctrl+C", normal, "\x03"},
		{"CTRL+z", normal, "\x1a"},
		{"ctrl+shift+c", normal, "\x03"},
		{"ctrl+@", normal, "\x00"},
		{"ctrl+[", normal, "\x1b"},
		{"ctrl+\\", normal, "\x1c"},
		{"ctrl+]", normal, "\x1d"},
		{"ctrl+^", normal, "\x1e"},
		{"ctrl+_", normal, "\x1f"},
		{"ctrl+?", normal, "\x7f"},
		{"alt+x", normal, "\x1bx"},
		{"alt+X", normal, "\x1bX"},
		{"alt+shift+x", normal, "\x1bX"},
		{"alt+ctrl+c", normal, "\x1b\x03"},
		{"ctrl+alt+c", normal, "\x1b\x03"},
		{"meta+é", normal, "\x1bé"},
		{"alt++", normal, "\x1b+"},
		{" ctrl + c ", normal, "\x03"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Key(tt.name, tt.modes)
			if err != nil {
				t.Fatalf("Key(%q) error: %v", tt.name, err)
			}
			if string(got) != tt.want {
				t.Errorf("Key(%q, AppCursor=%v) = %q, want %q", tt.name, tt.modes.AppCursor, got, tt.want)
			}
		})
	}
}

func TestKeyKeypadModeIgnored(t *testing.T) {
	for _, name := range []string{"up", "enter", "f5", "a"} {
		a, _ := Key(name, vt.Modes{})
		b, _ := Key(name, vt.Modes{AppKeypad: true})
		if string(a) != string(b) {
			t.Errorf("Key(%q) differs with AppKeypad: %q vs %q", name, a, b)
		}
	}
}

func TestKeyErrors(t *testing.T) {
	tests := []struct {
		name    string
		mention []string
	}{
		{"", []string{"empty"}},
		{"entr", []string{"enter"}},
		{"pgdwn", []string{"pgdn"}},
		{"f13", []string{"f1"}},
		{"hyper+a", []string{"modifier"}},
		{"ctrl+", []string{"unknown key"}},
		{"ctrl+1", []string{"control code"}},
		{"ctrl+++", []string{"modifier"}},
		{"ctrl++", []string{"control code"}},
		{"ctrl+é", []string{"control code"}},
		{"\xff", []string{"UTF-8"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Key(tt.name, normal)
			if err == nil {
				t.Fatalf("Key(%q) succeeded, want error", tt.name)
			}
			for _, s := range tt.mention {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("Key(%q) error %q does not mention %q", tt.name, err, s)
				}
			}
		})
	}
}

func TestKeys(t *testing.T) {
	got, err := Keys([]string{"h", "i", "enter", "up"}, appCursor)
	if err != nil {
		t.Fatal(err)
	}
	if want := "hi\r\x1bOA"; string(got) != want {
		t.Errorf("Keys = %q, want %q", got, want)
	}
	if _, err := Keys([]string{"a", "bogus"}, normal); err == nil || !strings.Contains(err.Error(), "key 2") {
		t.Errorf("Keys with a bad name: err = %v, want one naming key 2", err)
	}
	if got, err := Keys(nil, normal); err != nil || len(got) != 0 {
		t.Errorf("Keys(nil) = %q, %v", got, err)
	}
}

func TestKeyNamesAllEncode(t *testing.T) {
	for _, n := range KeyNames() {
		for _, mod := range []string{"", "ctrl+", "alt+", "shift+", "ctrl+alt+shift+"} {
			if _, err := Key(mod+n, normal); err != nil {
				t.Errorf("Key(%q): %v", mod+n, err)
			}
		}
	}
}

func TestText(t *testing.T) {
	bp := vt.Modes{BracketedPaste: true}
	tests := []struct {
		name  string
		s     string
		paste bool
		modes vt.Modes
		want  string
	}{
		{"typed", "hello", false, normal, "hello"},
		{"typed unicode", "héllo 日本", false, normal, "héllo 日本"},
		{"typed newline", "a\nb\r\nc", false, normal, "a\rb\rc"},
		{"typed with bracketed paste on", "hi", false, bp, "hi"},
		{"paste without mode", "hi\n", true, normal, "hi\r"},
		{"paste with mode", "hi\nthere", true, bp, "\x1b[200~hi\rthere\x1b[201~"},
		{"paste empty", "", true, bp, "\x1b[200~\x1b[201~"},
		{"paste strips end marker", "a\x1b[201~b", true, bp, "\x1b[200~ab\x1b[201~"},
		{"paste strips nested end marker", "a\x1b[20\x1b[201~1~b", true, bp, "\x1b[200~ab\x1b[201~"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Text(tt.s, tt.paste, tt.modes); string(got) != tt.want {
				t.Errorf("Text(%q, %v) = %q, want %q", tt.s, tt.paste, got, tt.want)
			}
		})
	}
}

func TestFocus(t *testing.T) {
	on := vt.Modes{FocusEvents: true}
	if got := Focus(true, on); string(got) != "\x1b[I" {
		t.Errorf("Focus(in) = %q", got)
	}
	if got := Focus(false, on); string(got) != "\x1b[O" {
		t.Errorf("Focus(out) = %q", got)
	}
	if got := Focus(true, normal); got != nil {
		t.Errorf("Focus without mode = %q, want nil", got)
	}
	if got := Focus(false, normal); got != nil {
		t.Errorf("Focus without mode = %q, want nil", got)
	}
}

var cell = image.Pt(10, 20)

func x10(b, x, y int) string {
	return string([]byte{0x1b, '[', 'M', byte(b + 32), byte(x + 33), byte(y + 33)})
}

func TestEncodeMouseReporting(t *testing.T) {
	// Which (mode, action, button) combinations are reported, with SGR
	// encoding so the result is easy to read.
	press := Mouse{Action: Press, Button: Left, X: 1, Y: 2}
	release := Mouse{Action: Release, Button: Left, X: 1, Y: 2}
	wheel := Mouse{Action: Press, Button: WheelUp, X: 1, Y: 2}
	wheelRelease := Mouse{Action: Release, Button: WheelDown, X: 1, Y: 2}
	drag := Mouse{Action: Move, Button: Left, X: 1, Y: 2}
	motion := Mouse{Action: Move, Button: NoButton, X: 1, Y: 2}

	modes := map[string]vt.Modes{
		"9":    {MouseX10: true, MouseSGR: true},
		"1000": {MouseNormal: true, MouseSGR: true},
		"1002": {MouseButton: true, MouseSGR: true},
		"1003": {MouseAny: true, MouseSGR: true},
		// When several are set the most permissive wins.
		"9+1003": {MouseX10: true, MouseAny: true, MouseSGR: true},
	}
	tests := []struct {
		mode string
		ev   Mouse
		want string // "" means ErrNotReported
	}{
		{"9", press, "\x1b[<0;2;3M"},
		{"9", release, ""},
		{"9", wheel, "\x1b[<64;2;3M"},
		{"9", drag, ""},
		{"9", motion, ""},
		{"1000", press, "\x1b[<0;2;3M"},
		{"1000", release, "\x1b[<0;2;3m"},
		{"1000", wheel, "\x1b[<64;2;3M"},
		{"1000", wheelRelease, ""},
		{"1000", drag, ""},
		{"1000", motion, ""},
		{"1002", press, "\x1b[<0;2;3M"},
		{"1002", release, "\x1b[<0;2;3m"},
		{"1002", drag, "\x1b[<32;2;3M"},
		{"1002", motion, ""},
		{"1003", press, "\x1b[<0;2;3M"},
		{"1003", release, "\x1b[<0;2;3m"},
		{"1003", drag, "\x1b[<32;2;3M"},
		{"1003", motion, "\x1b[<35;2;3M"},
		{"1003", wheelRelease, ""},
		{"9+1003", motion, "\x1b[<35;2;3M"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s/%s-%s", tt.mode, tt.ev.Action, tt.ev.Button), func(t *testing.T) {
			got, err := EncodeMouse(tt.ev, modes[tt.mode], cell)
			if tt.want == "" {
				if !errors.Is(err, ErrNotReported) {
					t.Fatalf("got %q, %v; want ErrNotReported", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEncodeMouseOff(t *testing.T) {
	for _, m := range []vt.Modes{{}, {MouseSGR: true}, {MouseSGRPixels: true, MouseUTF8: true, MouseURXVT: true}} {
		if _, err := EncodeMouse(Mouse{Button: Left}, m, cell); !errors.Is(err, ErrMouseOff) {
			t.Errorf("EncodeMouse with %+v: err = %v, want ErrMouseOff", m, err)
		}
		if _, err := Click(Left, 0, 0, m, cell); !errors.Is(err, ErrMouseOff) {
			t.Errorf("Click with %+v: err = %v, want ErrMouseOff", m, err)
		}
	}
}

func TestEncodeMouseEncodings(t *testing.T) {
	anyM := vt.Modes{MouseAny: true}
	with := func(f func(*vt.Modes)) vt.Modes { m := anyM; f(&m); return m }
	sgr := with(func(m *vt.Modes) { m.MouseSGR = true })
	pix := with(func(m *vt.Modes) { m.MouseSGRPixels = true })
	urxvt := with(func(m *vt.Modes) { m.MouseURXVT = true })
	utf := with(func(m *vt.Modes) { m.MouseUTF8 = true })
	all := with(func(m *vt.Modes) {
		m.MouseSGR, m.MouseSGRPixels, m.MouseUTF8, m.MouseURXVT = true, true, true, true
	})
	sgrOverOld := with(func(m *vt.Modes) { m.MouseSGR, m.MouseUTF8, m.MouseURXVT = true, true, true })
	urxvtOverUTF := with(func(m *vt.Modes) { m.MouseUTF8, m.MouseURXVT = true, true })

	tests := []struct {
		name  string
		modes vt.Modes
		ev    Mouse
		want  string
	}{
		// X10 (default) encoding.
		{"x10 press", anyM, Mouse{Action: Press, Button: Left, X: 0, Y: 0}, x10(0, 0, 0)},
		{"x10 middle", anyM, Mouse{Action: Press, Button: Middle, X: 5, Y: 7}, x10(1, 5, 7)},
		{"x10 right", anyM, Mouse{Action: Press, Button: Right, X: 5, Y: 7}, x10(2, 5, 7)},
		{"x10 release", anyM, Mouse{Action: Release, Button: Right, X: 5, Y: 7}, x10(3, 5, 7)},
		{"x10 release mods", anyM, Mouse{Action: Release, Button: Middle, Ctrl: true, Shift: true}, x10(3+4+16, 0, 0)},
		{"x10 wheel up", anyM, Mouse{Action: Press, Button: WheelUp, X: 1, Y: 1}, x10(64, 1, 1)},
		{"x10 wheel down", anyM, Mouse{Action: Press, Button: WheelDown, X: 1, Y: 1}, x10(65, 1, 1)},
		{"x10 wheel left", anyM, Mouse{Action: Press, Button: WheelLeft, X: 1, Y: 1}, x10(66, 1, 1)},
		{"x10 wheel right", anyM, Mouse{Action: Press, Button: WheelRight, X: 1, Y: 1}, x10(67, 1, 1)},
		{"x10 drag", anyM, Mouse{Action: Move, Button: Left, X: 3, Y: 4}, x10(32, 3, 4)},
		{"x10 motion", anyM, Mouse{Action: Move, X: 3, Y: 4}, x10(35, 3, 4)},
		{"x10 shift", anyM, Mouse{Action: Press, Button: Left, Shift: true}, x10(4, 0, 0)},
		{"x10 alt", anyM, Mouse{Action: Press, Button: Left, Alt: true}, x10(8, 0, 0)},
		{"x10 ctrl", anyM, Mouse{Action: Press, Button: Left, Ctrl: true}, x10(16, 0, 0)},
		{"x10 all mods wheel", anyM, Mouse{Action: Press, Button: WheelDown, Shift: true, Alt: true, Ctrl: true}, x10(65+28, 0, 0)},
		{"x10 max", anyM, Mouse{Action: Press, Button: Left, X: 222, Y: 222}, x10(0, 222, 222)},

		// SGR keeps the button on release and has no size limit.
		{"sgr press", sgr, Mouse{Action: Press, Button: Left, X: 9, Y: 4}, "\x1b[<0;10;5M"},
		{"sgr release", sgr, Mouse{Action: Release, Button: Right, X: 9, Y: 4}, "\x1b[<2;10;5m"},
		{"sgr release mods", sgr, Mouse{Action: Release, Button: Middle, X: 9, Y: 4, Alt: true}, "\x1b[<9;10;5m"},
		{"sgr wheel", sgr, Mouse{Action: Press, Button: WheelDown, X: 9, Y: 4, Ctrl: true}, "\x1b[<81;10;5M"},
		{"sgr drag", sgr, Mouse{Action: Move, Button: Right, X: 9, Y: 4}, "\x1b[<34;10;5M"},
		{"sgr motion", sgr, Mouse{Action: Move, X: 9, Y: 4, Shift: true}, "\x1b[<39;10;5M"},
		{"sgr large", sgr, Mouse{Action: Press, Button: Left, X: 999, Y: 499}, "\x1b[<0;1000;500M"},
		{"sgr over utf8 and urxvt", sgrOverOld, Mouse{Action: Release, Button: Left}, "\x1b[<0;1;1m"},

		// SGR pixels derives the pixel from the cell, or uses PX/PY.
		{"pixels derived", pix, Mouse{Action: Press, Button: Left, X: 2, Y: 3}, "\x1b[<0;26;71M"},
		{"pixels explicit", pix, Mouse{Action: Press, Button: Left, X: 2, Y: 3, PX: 21, PY: 62}, "\x1b[<0;22;63M"},
		{"pixels release", pix, Mouse{Action: Release, Button: Right, X: 0, Y: 0}, "\x1b[<2;6;11m"},
		{"pixels motion", pix, Mouse{Action: Move, X: 1, Y: 1, PX: 15, PY: 25}, "\x1b[<35;16;26M"},
		{"pixels over all", all, Mouse{Action: Press, Button: Left, X: 0, Y: 0}, "\x1b[<0;6;11M"},

		// URXVT.
		{"urxvt press", urxvt, Mouse{Action: Press, Button: Left, X: 9, Y: 4}, "\x1b[32;10;5M"},
		{"urxvt release", urxvt, Mouse{Action: Release, Button: Right, X: 9, Y: 4}, "\x1b[35;10;5M"},
		{"urxvt wheel", urxvt, Mouse{Action: Press, Button: WheelUp, X: 300, Y: 4}, "\x1b[96;301;5M"},
		{"urxvt motion", urxvt, Mouse{Action: Move, X: 0, Y: 0, Alt: true}, "\x1b[75;1;1M"},
		{"urxvt over utf8", urxvtOverUTF, Mouse{Action: Press, Button: Left}, "\x1b[32;1;1M"},

		// UTF-8: small values are single bytes, large ones two-byte runes.
		{"utf8 small", utf, Mouse{Action: Press, Button: Left, X: 1, Y: 2}, x10(0, 1, 2)},
		{"utf8 release", utf, Mouse{Action: Release, Button: Left, X: 1, Y: 2}, x10(3, 1, 2)},
		{"utf8 large", utf, Mouse{Action: Press, Button: Left, X: 300, Y: 95}, "\x1b[M " + string(rune(333)) + string(rune(128))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EncodeMouse(tt.ev, tt.modes, cell)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEncodeMouseX10ModeDropsModifiers(t *testing.T) {
	m := vt.Modes{MouseX10: true}
	got, err := EncodeMouse(Mouse{Action: Press, Button: Right, X: 4, Y: 5, Shift: true, Alt: true, Ctrl: true}, m, cell)
	if err != nil {
		t.Fatal(err)
	}
	if want := x10(2, 4, 5); string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestEncodeMouseErrors(t *testing.T) {
	anyM := vt.Modes{MouseAny: true}
	tests := []struct {
		name  string
		modes vt.Modes
		ev    Mouse
	}{
		{"x10 too far right", anyM, Mouse{Action: Press, Button: Left, X: 223}},
		{"x10 too far down", anyM, Mouse{Action: Press, Button: Left, Y: 223}},
		{"utf8 too far", vt.Modes{MouseAny: true, MouseUTF8: true}, Mouse{Action: Press, Button: Left, X: 2015}},
		{"negative", anyM, Mouse{Action: Press, Button: Left, X: -1}},
		{"press without button", anyM, Mouse{Action: Press}},
		{"wheel motion", anyM, Mouse{Action: Move, Button: WheelUp}},
		{"bad button", anyM, Mouse{Action: Press, Button: 99}},
		{"bad action", anyM, Mouse{Action: 99, Button: Left}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EncodeMouse(tt.ev, tt.modes, cell)
			if err == nil {
				t.Fatalf("got %q, want error", got)
			}
			if errors.Is(err, ErrNotReported) || errors.Is(err, ErrMouseOff) {
				t.Errorf("err = %v, want a validation error", err)
			}
		})
	}
	// The largest position UTF-8 mode reports.
	if _, err := EncodeMouse(Mouse{Action: Press, Button: Left, X: 2014, Y: 2014}, vt.Modes{MouseNormal: true, MouseUTF8: true}, cell); err != nil {
		t.Errorf("utf8 at limit: %v", err)
	}
}

func TestClick(t *testing.T) {
	tests := []struct {
		name  string
		modes vt.Modes
		b     Button
		want  string
	}{
		{"normal x10", vt.Modes{MouseNormal: true}, Left, x10(0, 3, 4) + x10(3, 3, 4)},
		{"normal sgr", vt.Modes{MouseNormal: true, MouseSGR: true}, Right, "\x1b[<2;4;5M\x1b[<2;4;5m"},
		{"x10 mode press only", vt.Modes{MouseX10: true}, Left, x10(0, 3, 4)},
		{"wheel press only", vt.Modes{MouseAny: true, MouseSGR: true}, WheelUp, "\x1b[<64;4;5M"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Click(tt.b, 3, 4, tt.modes, cell)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
	if _, err := Click(NoButton, 0, 0, vt.Modes{MouseNormal: true}, cell); err == nil {
		t.Error("Click(NoButton) succeeded")
	}
}

func TestStrings(t *testing.T) {
	if Left.String() != "left" || WheelRight.String() != "wheelright" || Button(42).String() != "Button(42)" {
		t.Error("Button.String")
	}
	if Press.String() != "press" || Move.String() != "move" || Action(9).String() != "Action(9)" {
		t.Error("Action.String")
	}
}

func ExampleKey() {
	for _, name := range []string{"enter", "ctrl+c", "alt+x", "shift+tab", "up", "ctrl+up", "f5", "é"} {
		b, _ := Key(name, vt.Modes{})
		fmt.Printf("%-9s %q\n", name, b)
	}
	b, _ := Key("up", vt.Modes{AppCursor: true})
	fmt.Printf("up (DECCKM) %q\n", b)
	// Output:
	// enter     "\r"
	// ctrl+c    "\x03"
	// alt+x     "\x1bx"
	// shift+tab "\x1b[Z"
	// up        "\x1b[A"
	// ctrl+up   "\x1b[1;5A"
	// f5        "\x1b[15~"
	// é         "é"
	// up (DECCKM) "\x1bOA"
}

func ExampleEncodeMouse() {
	m := vt.Modes{MouseNormal: true, MouseSGR: true}
	b, _ := EncodeMouse(Mouse{Action: Press, Button: Left, X: 9, Y: 4}, m, image.Pt(8, 16))
	fmt.Printf("%q\n", b)
	_, err := EncodeMouse(Mouse{Action: Move, X: 9, Y: 4}, m, image.Pt(8, 16))
	fmt.Println(err)
	// Output:
	// "\x1b[<0;10;5M"
	// input: the program's mouse mode does not report this event: motion with button none under mode 1000
}
