package input

import (
	"fmt"
	"image"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/pridkett/agentterm/vt"
)

// decodeAll decodes b with a real terminal-input decoder.
func decodeAll(t *testing.T, b []byte) []uv.Event {
	t.Helper()
	var d uv.EventDecoder
	var evs []uv.Event
	for len(b) > 0 {
		n, ev := d.Decode(b)
		if n == 0 {
			t.Fatalf("decoder made no progress on %q", b)
		}
		if ev != nil {
			evs = append(evs, ev)
		}
		b = b[n:]
	}
	return evs
}

// TestDecodeKeys checks that ultraviolet's decoder reads back the key we
// meant from the bytes we encode.
func TestDecodeKeys(t *testing.T) {
	tests := []struct {
		name  string
		modes vt.Modes
		want  string // uv's Keystroke()
	}{
		{"enter", normal, "enter"},
		{"tab", normal, "tab"},
		{"shift+tab", normal, "shift+tab"},
		{"esc", normal, "esc"},
		{"backspace", normal, "backspace"},
		{"ctrl+backspace", normal, "ctrl+h"},
		{"space", normal, "space"},
		{"delete", normal, "delete"},
		{"insert", normal, "insert"},
		{"pgup", normal, "pgup"},
		{"pgdn", normal, "pgdown"},
		{"up", normal, "up"},
		{"up", appCursor, "up"},
		{"left", appCursor, "left"},
		{"home", normal, "home"},
		{"end", appCursor, "end"},
		{"shift+up", normal, "shift+up"},
		{"ctrl+left", normal, "ctrl+left"},
		{"ctrl+alt+shift+right", normal, "ctrl+alt+shift+right"},
		{"ctrl+delete", normal, "ctrl+delete"},
		{"shift+pgdn", normal, "shift+pgdown"},
		{"f1", normal, "f1"},
		{"f4", normal, "f4"},
		{"shift+f2", normal, "shift+f2"},
		{"f5", normal, "f5"},
		{"f12", normal, "f12"},
		{"ctrl+f9", normal, "ctrl+f9"},
		{"a", normal, "a"},
		{"shift+a", normal, "shift+a"}, // uv reports "A" as shift+a
		{"ctrl+a", normal, "ctrl+a"},
		{"ctrl+z", normal, "ctrl+z"},
		{"alt+x", normal, "alt+x"},
		{"alt+ctrl+c", normal, "ctrl+alt+c"},
		{"é", normal, "é"},
		{"日", normal, "日"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := Key(tt.name, tt.modes)
			if err != nil {
				t.Fatal(err)
			}
			evs := decodeAll(t, b)
			if len(evs) != 1 {
				t.Fatalf("%q decoded to %d events: %v", b, len(evs), evs)
			}
			k, ok := evs[0].(uv.KeyPressEvent)
			if !ok {
				t.Fatalf("%q decoded to %T", b, evs[0])
			}
			if got := k.Keystroke(); got != tt.want {
				t.Errorf("%q decoded to %q, want %q", b, got, tt.want)
			}
		})
	}
}

func TestDecodeMouse(t *testing.T) {
	type want struct {
		kind   string // click, release, motion, wheel
		button uv.MouseButton
		mod    uv.KeyMod
	}
	modes := map[string]vt.Modes{
		"x10":  {MouseAny: true},
		"sgr":  {MouseAny: true, MouseSGR: true},
		"utf8": {MouseAny: true, MouseUTF8: true}, // same bytes as x10 for small positions
		// uv does not decode URXVT (1015) reports, so they are only checked
		// byte-for-byte in TestEncodeMouseEncodings.
	}
	tests := []struct {
		ev   Mouse
		want want
	}{
		{Mouse{Action: Press, Button: Left, X: 7, Y: 3}, want{"click", uv.MouseLeft, 0}},
		{Mouse{Action: Press, Button: Right, X: 7, Y: 3, Ctrl: true}, want{"click", uv.MouseRight, uv.ModCtrl}},
		{Mouse{Action: Press, Button: Middle, X: 7, Y: 3, Shift: true, Alt: true}, want{"click", uv.MouseMiddle, uv.ModShift | uv.ModAlt}},
		{Mouse{Action: Press, Button: WheelUp, X: 7, Y: 3}, want{"wheel", uv.MouseWheelUp, 0}},
		{Mouse{Action: Press, Button: WheelDown, X: 7, Y: 3}, want{"wheel", uv.MouseWheelDown, 0}},
		{Mouse{Action: Press, Button: WheelLeft, X: 7, Y: 3}, want{"wheel", uv.MouseWheelLeft, 0}},
		{Mouse{Action: Press, Button: WheelRight, X: 7, Y: 3}, want{"wheel", uv.MouseWheelRight, 0}},
		{Mouse{Action: Move, Button: Left, X: 7, Y: 3}, want{"motion", uv.MouseLeft, 0}},
		{Mouse{Action: Move, X: 7, Y: 3}, want{"motion", uv.MouseNone, 0}},
		{Mouse{Action: Release, Button: Left, X: 7, Y: 3}, want{"release", uv.MouseLeft, 0}},
	}
	for name, m := range modes {
		for _, tt := range tests {
			t.Run(name+"/"+tt.ev.Action.String()+"-"+tt.ev.Button.String(), func(t *testing.T) {
				b, err := EncodeMouse(tt.ev, m, image.Pt(8, 16))
				if err != nil {
					t.Fatal(err)
				}
				evs := decodeAll(t, b)
				if len(evs) != 1 {
					t.Fatalf("%q decoded to %d events: %v", b, len(evs), evs)
				}
				var got uv.Mouse
				var kind string
				switch e := evs[0].(type) {
				case uv.MouseClickEvent:
					kind, got = "click", uv.Mouse(e)
				case uv.MouseReleaseEvent:
					kind, got = "release", uv.Mouse(e)
				case uv.MouseMotionEvent:
					kind, got = "motion", uv.Mouse(e)
				case uv.MouseWheelEvent:
					kind, got = "wheel", uv.Mouse(e)
				default:
					t.Fatalf("%q decoded to %T", b, evs[0])
				}
				if got.X != tt.ev.X || got.Y != tt.ev.Y {
					t.Errorf("%q decoded at (%d,%d), want (%d,%d)", b, got.X, got.Y, tt.ev.X, tt.ev.Y)
				}
				wantButton := tt.want.button
				if kind == "release" && name != "sgr" {
					wantButton = uv.MouseNone // older encodings do not say which button
				}
				if kind != tt.want.kind || got.Button != wantButton || got.Mod != tt.want.mod {
					t.Errorf("%q decoded to %s %v mod %v, want %s %v mod %v", b, kind, got.Button, got.Mod, tt.want.kind, wantButton, tt.want.mod)
				}
			})
		}
	}
}

func TestDecodeFocusAndPaste(t *testing.T) {
	on := vt.Modes{FocusEvents: true, BracketedPaste: true}
	if evs := decodeAll(t, Focus(true, on)); len(evs) != 1 {
		t.Fatalf("focus in: %v", evs)
	} else if _, ok := evs[0].(uv.FocusEvent); !ok {
		t.Errorf("focus in decoded to %T", evs[0])
	}
	if evs := decodeAll(t, Focus(false, on)); len(evs) != 1 {
		t.Fatalf("focus out: %v", evs)
	} else if _, ok := evs[0].(uv.BlurEvent); !ok {
		t.Errorf("focus out decoded to %T", evs[0])
	}
	// The decoder brackets the paste with start and end events and reports
	// the content as keys; the end marker inside the text must be gone.
	evs := decodeAll(t, Text("hi\x1b[201~ there", true, on))
	var got []string
	for _, ev := range evs {
		switch e := ev.(type) {
		case uv.PasteStartEvent:
			got = append(got, "<start>")
		case uv.PasteEndEvent:
			got = append(got, "<end>")
		case uv.KeyPressEvent:
			got = append(got, e.Keystroke())
		default:
			got = append(got, fmt.Sprintf("%T", ev))
		}
	}
	if want := "<start> h i space t h e r e <end>"; strings.Join(got, " ") != want {
		t.Errorf("paste decoded to %v, want %s", got, want)
	}
}
