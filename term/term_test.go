package term

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	bbskitty "github.com/pridkett/bbs-common/kitty"
	"golang.org/x/term"

	"github.com/pridkett/agentterm/input"
	"github.com/pridkett/agentterm/session"
)

// The test binary doubles as a Kitty-aware program: it probes for graphics,
// draws a red square when the probe is answered, then echoes keys.
func TestMain(m *testing.M) {
	if os.Getenv("AGENTTERM_TERM_HELPER") == "1" {
		helper()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func helper() {
	old, err := term.MakeRaw(0)
	if err != nil {
		os.Exit(2)
	}
	defer term.Restore(0, old)
	in := bufio.NewReader(os.Stdin)
	// Probe, then ask for the cursor position: a terminal without graphics
	// answers only the second, as kitty-detection code in the games expects.
	fmt.Print(bbskitty.Query(31) + "\x1b[6n")
	graphics := false
	var reply []byte
	for !bytes.HasSuffix(reply, []byte("R")) {
		b, err := in.ReadByte()
		if err != nil {
			return
		}
		reply = append(reply, b)
	}
	graphics = bytes.Contains(reply, []byte("_Gi=31;OK"))
	fmt.Printf("graphics=%v TERM=%s\r\n", graphics, os.Getenv("TERM"))
	if graphics {
		img := image.NewNRGBA(image.Rect(0, 0, 40, 40))
		for y := range 40 {
			for x := range 40 {
				img.Set(x, y, color.NRGBA{255, 0, 0, 255})
			}
		}
		k, _ := bbskitty.NewImage(img, 77, 4, 2)
		fmt.Print(k.AtSize(3, 2, 4, 2))
	}
	fmt.Print("\x1b[6;1H\x1b[?1000h\x1b[?1006hready>")
	for {
		b, err := in.ReadByte()
		if err != nil || b == 'q' {
			return
		}
		fmt.Printf("%q ", b)
	}
}

func start(t *testing.T, p Profile) *Terminal {
	t.Helper()
	tm, err := Start(Options{
		Argv: []string{os.Args[0], "-test.run=^$"}, Profile: p, Cols: 40, Rows: 10,
		Env: []string{"AGENTTERM_TERM_HELPER=1", "GORACE=atexit_sleep_ms=0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tm.Close() })
	return tm
}

func wait(t *testing.T, tm *Terminal, c Cond) session.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := tm.Wait(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestKittyProgramEndToEnd(t *testing.T) {
	tm := start(t, Kitty)
	r := wait(t, tm, Cond{Images: 1})
	if r.Matched != "images" {
		t.Fatalf("matched %q", r.Matched)
	}
	wait(t, tm, Cond{Cond: session.Cond{Text: "ready>"}})
	s, err := tm.Snapshot(SnapshotOptions{Image: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.Text, "graphics=true TERM=xterm-kitty") {
		t.Fatalf("text = %q", s.Text)
	}
	if len(s.Images) != 1 || s.Images[0].ID != 77 || s.Images[0].Col != 1 || s.Images[0].Row != 2 ||
		s.Images[0].Cols != 4 || s.Images[0].Rows != 2 {
		t.Fatalf("images = %+v", s.Images)
	}
	if s.Mouse != "press-release,sgr" {
		t.Fatalf("mouse = %q", s.Mouse)
	}
	img, err := png.Decode(bytes.NewReader(s.PNG))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 400 || img.Bounds().Dy() != 200 {
		t.Fatalf("png size = %v", img.Bounds())
	}
	// The image covers cells (1,2)-(4,3): pixel (25, 50) lies inside it.
	if r, g, b, _ := img.At(25, 50).RGBA(); r>>8 != 255 || g != 0 || b != 0 {
		t.Fatalf("image pixel = %d,%d,%d", r>>8, g>>8, b>>8)
	}
	// Cropped and scaled snapshot of just the image's cells.
	s, _ = tm.Snapshot(SnapshotOptions{Image: true, Crop: image.Rect(1, 2, 5, 4), Scale: 0.5})
	if s.ImageWidth != 20 || s.ImageHeight != 20 {
		t.Fatalf("crop size = %dx%d", s.ImageWidth, s.ImageHeight)
	}

	if err := tm.Keys("x", "enter"); err != nil {
		t.Fatal(err)
	}
	wait(t, tm, Cond{Cond: session.Cond{Text: `'x' '\r'`}})
	if err := tm.Click(input.Left, 2, 4); err != nil {
		t.Fatal(err)
	}
	wait(t, tm, Cond{Cond: session.Cond{Text: `'<'`}})
	if err := tm.Keys("q"); err != nil {
		t.Fatal(err)
	}
	wait(t, tm, Cond{Cond: session.Cond{Exit: true}})
	s, _ = tm.Snapshot(SnapshotOptions{})
	if s.Exited == nil || s.Exited.Code != 0 {
		t.Fatalf("exit = %+v", s.Exited)
	}
}

func TestProfilesWithoutGraphics(t *testing.T) {
	for _, c := range []struct {
		p    Profile
		term string
	}{{KittySilent, "xterm-kitty"}, {ANSI, "xterm-256color"}, {Plain, "xterm"}} {
		tm := start(t, c.p)
		wait(t, tm, Cond{Cond: session.Cond{Text: "ready>"}})
		s, _ := tm.Snapshot(SnapshotOptions{})
		if !strings.Contains(s.Text, "graphics=false TERM="+c.term) || len(s.Images) != 0 {
			t.Errorf("%s: text %q images %d", c.p, s.Text, len(s.Images))
		}
		events, _ := tm.Graphics()
		if len(events) != 0 {
			t.Errorf("%s: graphics events logged: %+v", c.p, events)
		}
	}
}

func TestResizeAndErrors(t *testing.T) {
	tm := start(t, Kitty)
	wait(t, tm, Cond{Cond: session.Cond{Text: "ready>"}})
	if err := tm.Resize(60, 12, image.Pt(8, 16)); err != nil {
		t.Fatal(err)
	}
	s, _ := tm.Snapshot(SnapshotOptions{Image: true})
	if s.Cols != 60 || s.Rows != 12 || s.ImageWidth != 480 || s.ImageHeight != 192 {
		t.Fatalf("after resize %dx%d, png %dx%d", s.Cols, s.Rows, s.ImageWidth, s.ImageHeight)
	}
	if len(s.Images) != 1 || s.Images[0].Width != 32 || s.Images[0].Height != 32 {
		t.Fatalf("image after cell resize = %+v", s.Images)
	}
	if err := tm.Keys("entr"); err == nil || !strings.Contains(err.Error(), "enter") {
		t.Fatalf("bad key error = %v", err)
	}
	if _, err := Start(Options{}); err != ErrNoProgram {
		t.Fatalf("no program: %v", err)
	}
	if _, err := Start(Options{Argv: []string{"true"}, Profile: "sixel"}); err == nil {
		t.Fatal("unknown profile accepted")
	}
}

func TestReplyDelay(t *testing.T) {
	tm, err := Start(Options{
		Argv: []string{os.Args[0], "-test.run=^$"}, Cols: 40, Rows: 10, ReplyDelay: 300 * time.Millisecond,
		Env: []string{"AGENTTERM_TERM_HELPER=1", "GORACE=atexit_sleep_ms=0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	r := wait(t, tm, Cond{Cond: session.Cond{Text: "graphics=true"}})
	if r.Waited < 300*time.Millisecond {
		t.Fatalf("answered after %v, before the delay", r.Waited)
	}
}
