package script

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pridkett/agentterm/session"
	"github.com/pridkett/agentterm/term"
)

// A shell loop stands in for a door game: it prints a menu, echoes what it
// reads and turns on mouse reporting.
const prog = `printf 'MENU\r\n\033[?1000h\033[?1006h> '; while IFS= read -r l; do printf 'got:%s\r\n> ' "$l"; [ "$l" = quit ] && exit 4; done`

func start(t *testing.T) *term.Terminal {
	t.Helper()
	tm, err := term.Start(term.Options{Argv: []string{"/bin/sh", "-c", prog}, Cols: 30, Rows: 6, Profile: term.ANSI})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tm.Close() })
	return tm
}

func TestScript(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	r := &Runner{T: start(t), Out: &out, Dir: dir}
	err := r.Run(context.Background(), strings.NewReader(`
# play a little
wait MENU
wait >
line Zoë
wait got:Zoë
expect got:Zoë
reject Error
type quit
keys enter
wait-exit
screen
shot full.png
shot part.png 1 1 4 2
`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "got:quit") {
		t.Fatalf("screen output: %s", out.String())
	}
	for name, w := range map[string]int{"full.png": 300, "part.png": 40} {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		f.Close()
		if err != nil || img.Bounds().Dx() != w {
			t.Fatalf("%s: %v %v", name, err, img.Bounds())
		}
	}
	if e, _ := r.T.Exit(); e.Code != 4 {
		t.Fatalf("exit = %+v", e)
	}
}

func TestScriptFailures(t *testing.T) {
	for _, c := range []struct{ script, want string }{
		{"wait MENU\nexpect dragon", `line 2 (expect dragon): screen lacks "dragon"`},
		{"wait MENU\nreject MENU", `screen contains "MENU"`},
		{"timeout 100ms\nwait dragon", "deadline exceeded after"},
		{"frobnicate", `unknown command "frobnicate"`},
		{"keys entr", "did you mean enter"},
		{"click 0 1", "positive numbers"},
		{"click 1 2 ctl", `unknown mouse modifier "ctl"`},
		{"mouse left move 1 2 meta", `unknown mouse modifier "meta"`},
		{"mouse left squeeze 1 1", `unknown action "squeeze"`},
	} {
		r := &Runner{T: start(t)}
		err := r.Run(context.Background(), strings.NewReader(c.script))
		var se *Error
		if !errors.As(err, &se) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v", c.script, err)
			continue
		}
		if se.Screen == "" && c.script != "frobnicate" && !strings.HasPrefix(c.script, "keys") && !strings.HasPrefix(c.script, "click") && !strings.HasPrefix(c.script, "mouse") {
			t.Errorf("%q: no screen in error", c.script)
		}
	}
	r := &Runner{T: start(t), Timeout: 100}
	err := r.Run(context.Background(), strings.NewReader("timeout 50ms\nwait nothing"))
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, session.ErrExited) {
		t.Fatalf("unwrap: %v", err)
	}
}

func TestScriptMouseResizeAndCell(t *testing.T) {
	var out bytes.Buffer
	r := &Runner{T: start(t), Out: &out}
	err := r.Run(context.Background(), strings.NewReader(`
wait MENU
click 2 1
mouse right press 3 2
mouse right release 3 2
resize 40 8
cell 8 16
settle
log
inspect 1 1 4 1
`))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := r.T.Snapshot(term.SnapshotOptions{})
	if s.Cols != 40 || s.Rows != 8 || s.CellWidth != 8 {
		t.Fatalf("size %dx%d cell %d", s.Cols, s.Rows, s.CellWidth)
	}
	if !strings.Contains(out.String(), "0 graphics commands") || !strings.Contains(out.String(), `row 1 col 1-4 fg=default(#d0d0d0) bg=default(#000000)  "MENU"`) {
		t.Fatalf("log: %s", out.String())
	}
}

// Check the reports received by a program with SGR mouse tracking. A
// modified click must carry the same bits on press and release. The
// next ordinary click must not inherit them.
func TestScriptMouseModifiers(t *testing.T) {
	const read = `stty -echo
printf '\033[?1003h\033[?1006hready'
IFS= read -r line
want=$(printf '\033[<16;10;3M\033[<16;10;3m\033[<14;7;5M\033[<14;7;5m\033[<48;6;4M\033[<0;1;1M\033[<0;1;1m')
if [ "$line" = "$want" ]; then echo matched; else echo mismatch; fi`
	tm, err := term.Start(term.Options{Argv: []string{"/bin/sh", "-c", read}, Cols: 30, Rows: 6, Profile: term.ANSI})
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	r := Runner{T: tm}
	if err := r.Run(t.Context(), strings.NewReader(`
wait ready
click 10 3 ctrl
mouse right click 7 5 shift alt
mouse left move 6 4 ctrl
click 1 1
keys enter
wait-exit
expect matched
`)); err != nil {
		t.Fatal(err)
	}
}
