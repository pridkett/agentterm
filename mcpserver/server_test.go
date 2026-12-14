package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	bbskitty "github.com/pridkett/bbs-common/kitty"
	"github.com/pridkett/bbs-common/tap"
	"golang.org/x/term"

	agentterm "github.com/pridkett/agentterm/term"
)

func TestMain(m *testing.M) {
	if os.Getenv("AGENTTERM_MCP_HELPER") == "1" {
		helper()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// beep is the PCM clip the helper's S key plays.
const beep = "\x00\x10\x00\x20\x00\x10\x00\x00"

// helper is a tiny menu program: it draws a picture when the terminal
// answers the Kitty probe, enables mouse reporting, and reacts to keys.
func helper() {
	old, err := term.MakeRaw(0)
	if err != nil {
		os.Exit(2)
	}
	defer term.Restore(0, old)
	in := bufio.NewReader(os.Stdin)
	fmt.Print(bbskitty.Query(31) + "\x1b_Aa=q\x1b\\\x1b[6n")
	var reply []byte
	for !bytes.HasSuffix(reply, []byte("R")) {
		b, err := in.ReadByte()
		if err != nil {
			return
		}
		reply = append(reply, b)
	}
	sound := bytes.Contains(reply, []byte("\x1b_Aa=q;OK"))
	if bytes.Contains(reply, []byte("\x1b_Gi=31;OK")) {
		img := image.NewNRGBA(image.Rect(0, 0, 20, 20))
		for i := range img.Pix {
			img.Pix[i] = 255
			if i%4 == 1 || i%4 == 2 {
				img.Pix[i] = 0
			}
		}
		k, _ := bbskitty.NewImage(img, 9, 2, 1)
		fmt.Print(k.AtSize(1, 30, 2, 1))
	}
	fmt.Print("\x1b[1;1HMAIN MENU\r\n(P)lay  (Q)uit\r\n\x1b[?1000h\x1b[?1006h> ")
	for {
		b, err := in.ReadByte()
		if err != nil {
			return
		}
		switch b {
		case 'p', 'P':
			fmt.Print("\x1b[2J\x1b[HYou walk into the forest.\r\n> ")
		case 's', 'S':
			if sound {
				fmt.Print(tap.Upload(77, tap.Clip{Format: tap.PCM, SampleRate: 48000, Channels: 1, Data: []byte(beep)}) + tap.Play(77))
			}
		case 'x', 'X':
			fmt.Print(tap.Play(404))
		case 'q', 'Q':
			fmt.Print("\r\nBye!\r\n")
			return
		case 'a', 'A':
			// Animate the picture: a green frame, then loop at 10 fps.
			green := image.NewNRGBA(image.Rect(0, 0, 20, 20))
			for i := range green.Pix {
				green.Pix[i] = 0
				if i%4 == 1 || i%4 == 3 {
					green.Pix[i] = 255
				}
			}
			var b bytes.Buffer
			_ = png.Encode(&b, green)
			fmt.Print(bbskitty.SetFrameGap(9, 1, 100) + bbskitty.AddFrame(9, 100, b.Bytes()) + bbskitty.Animate(9, bbskitty.AnimationLoop, 0))
		case 0x1b:
			fmt.Print("[mouse]")
		}
	}
}

func connect(t *testing.T, o Options) *mcp.ClientSession {
	t.Helper()
	if o.Defaults.Argv == nil && !o.Open {
		o.Defaults.Argv = []string{os.Args[0], "-test.run=^$"}
	}
	o.Defaults.Env = append(o.Defaults.Env, "AGENTTERM_MCP_HELPER=1", "GORACE=atexit_sleep_ms=0")
	if o.Defaults.Cols == 0 {
		o.Defaults.Cols, o.Defaults.Rows = 40, 8
	}
	srv := New(o)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := srv.MCP().Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close(); ss.Close(); srv.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, []byte, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var text strings.Builder
	var img []byte
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			text.WriteString(c.Text + "\n")
		case *mcp.ImageContent:
			if c.MIMEType != "image/png" {
				t.Fatalf("image type %q", c.MIMEType)
			}
			img = c.Data
		}
	}
	return text.String(), img, res.IsError
}

func TestPlayThroughMCP(t *testing.T) {
	cs := connect(t, Options{})
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	if got := strings.Join(names, " "); got != "audio_log capture diff_images graphics_log inspect keys mouse resize screen screenshot start stop type wait_for" {
		t.Fatalf("tools = %s", got)
	}

	text, _, isErr := call(t, cs, "keys", map[string]any{"keys": []string{"p"}})
	if !isErr || !strings.Contains(text, "call start first") {
		t.Fatalf("keys before start: %q", text)
	}
	text, _, isErr = call(t, cs, "start", map[string]any{"wait_for": "> "})
	if isErr || !strings.Contains(text, "MAIN MENU") || !strings.Contains(text, "1 image(s): #9 at 30,1 2x1 cells") ||
		!strings.Contains(text, "mouse press-release,sgr") {
		t.Fatalf("start: %s", text)
	}

	text, shot, isErr := call(t, cs, "screenshot", map[string]any{"col": 30, "row": 1, "cols": 2, "rows": 1})
	if isErr || shot == nil {
		t.Fatalf("screenshot: %s", text)
	}
	img, err := png.Decode(bytes.NewReader(shot))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 20 || img.Bounds().Dy() != 20 {
		t.Fatalf("crop is %v", img.Bounds())
	}
	if c := color.RGBAModel.Convert(img.At(10, 10)).(color.RGBA); c.R != 255 || c.G != 0 {
		t.Fatalf("image pixel %v", c)
	}
	if !strings.Contains(text, `"images":[{"id":9`) {
		t.Fatalf("screenshot state: %s", text)
	}

	text, _, _ = call(t, cs, "inspect", map[string]any{"row": 1, "rows": 1})
	if !strings.Contains(text, `row 1 col 1-9 fg=default(#d0d0d0) bg=default(#000000) "MAIN MENU"`) ||
		!strings.Contains(text, "image #9 covers col 30-31, row 1-1") {
		t.Fatalf("inspect: %s", text)
	}
	text, _, _ = call(t, cs, "mouse", map[string]any{"col": 3, "row": 2})
	if !strings.Contains(text, "[mouse]") {
		t.Fatalf("click: %s", text)
	}
	text, _, _ = call(t, cs, "keys", map[string]any{"keys": []string{"P"}})
	if !strings.Contains(text, "forest") || strings.Contains(text, "image(s)") {
		t.Fatalf("after P (the clear should drop the image): %s", text)
	}
	text, _, isErr = call(t, cs, "keys", map[string]any{"keys": []string{"entr"}})
	if !isErr || !strings.Contains(text, "did you mean enter") {
		t.Fatalf("bad key: %s", text)
	}
	text, _, isErr = call(t, cs, "wait_for", map[string]any{"text": "dragon", "timeout_ms": 200})
	if !isErr || !strings.Contains(text, "timed out") || !strings.Contains(text, "forest") {
		t.Fatalf("wait timeout: %s", text)
	}
	text, _, _ = call(t, cs, "resize", map[string]any{"cols": 50, "cell_width": 8, "cell_height": 16})
	if !strings.HasPrefix(text, "50x8, cell 8x16px") {
		t.Fatalf("resize: %s", text)
	}
	text, _, _ = call(t, cs, "graphics_log", nil)
	if !strings.Contains(text, "a=q i=31") || !strings.Contains(text, "a=T i=9") {
		t.Fatalf("graphics log: %s", text)
	}
	call(t, cs, "type", map[string]any{"text": "q", "settle_ms": -1})
	text, _, isErr = call(t, cs, "wait_for", map[string]any{"exit": true})
	if isErr || !strings.Contains(text, "matched exit") || !strings.Contains(text, "exited with code 0") || !strings.Contains(text, "Bye!") {
		t.Fatalf("exit: %s", text)
	}
}

func TestLockedAndOpenServers(t *testing.T) {
	cs := connect(t, Options{})
	text, _, isErr := call(t, cs, "start", map[string]any{"command": []string{"sh"}})
	if !isErr || !strings.Contains(text, "only runs") {
		t.Fatalf("locked server ran another command: %s", text)
	}
	open := connect(t, Options{Open: true})
	if text, _, isErr := call(t, cs, "start", map[string]any{"dir": t.TempDir()}); !isErr || !strings.Contains(text, "fixed directory") {
		t.Fatalf("locked server changed directory: %s", text)
	}
	dir := t.TempDir()
	text, _, isErr = call(t, open, "start", map[string]any{"command": []string{"pwd"}, "dir": dir})
	if isErr {
		t.Fatal(text)
	}
	text, _, _ = call(t, open, "wait_for", map[string]any{"exit": true})
	// The path is wider than the 40-column screen, so it wraps: join the
	// lines before looking for the directory's name.
	if real, _ := filepath.EvalSymlinks(dir); !strings.Contains(strings.ReplaceAll(text, "\n", ""), filepath.Base(real)) {
		t.Fatalf("dir not used: %s", text)
	}
	text, _, isErr = call(t, open, "start", map[string]any{"command": []string{"echo", "hello there"}})
	if isErr {
		t.Fatal(text)
	}
	text, _, _ = call(t, open, "wait_for", map[string]any{"exit": true})
	if !strings.Contains(text, "hello there") {
		t.Fatalf("open server: %s", text)
	}
}

func TestProfilesAndRestart(t *testing.T) {
	cs := connect(t, Options{Defaults: agentterm.Options{Profile: agentterm.ANSI}})
	text, _, _ := call(t, cs, "start", map[string]any{"wait_for": "> "})
	if strings.Contains(text, "image(s)") {
		t.Fatalf("ansi profile drew an image: %s", text)
	}
	text, _, _ = call(t, cs, "start", map[string]any{"wait_for": "> ", "profile": "kitty", "rows": 10})
	if !strings.Contains(text, "40x10") || !strings.Contains(text, "image(s)") {
		t.Fatalf("restart with kitty: %s", text)
	}
	text, _, _ = call(t, cs, "stop", nil)
	if !strings.Contains(text, "SIGHUP") {
		t.Fatalf("stop: %s", text)
	}
	text, _, isErr := call(t, cs, "screen", nil)
	if !isErr {
		t.Fatalf("screen after stop: %s", text)
	}
}
