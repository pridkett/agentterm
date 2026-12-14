// Package mcpserver exposes an agentterm terminal over the Model Context
// Protocol, so an agent can run a terminal program, type into it, click it,
// resize it, wait for it, and look at it, text and pixels, Kitty images
// included.
//
// A server is either locked to one program, chosen by whoever launched the
// server (the agent can start, restart and drive it but run nothing else), or
// open, where the start tool takes a command. Locked is the default; see
// Options.Open.
//
// Cells are numbered from 1 in every tool, as terminals number them.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pridkett/agentterm/audio"
	"github.com/pridkett/agentterm/capture"
	"github.com/pridkett/agentterm/input"
	"github.com/pridkett/agentterm/session"
	"github.com/pridkett/agentterm/term"
)

// Options configure a server.
type Options struct {
	// Defaults is the terminal to start: program, size, cell size and
	// profile. In a locked server Argv is the only program the agent runs.
	Defaults term.Options
	// Open lets the start tool run any command the agent names.
	Open bool
	// Settle is how long a program must be quiet before an input tool
	// returns the screen (default 150ms); MaxSettle caps the wait (2s).
	Settle, MaxSettle time.Duration
	// Version is reported to clients.
	Version string
	// Starter replaces term.Start, for transports such as SSH.
	Starter func(term.Options) (*term.Terminal, error)
}

// Server is an MCP server driving one terminal at a time.
type Server struct {
	opts Options
	mcp  *mcp.Server
	mu   sync.Mutex
	t    *term.Terminal
	// lastShot is the previous screenshot, for diff_previous; lastCapture is
	// the previous capture's directory, for baseline previous.
	lastShot    image.Image
	lastCapture string
	// soundMark is the audio event before the last input, so results and
	// wait_for report the sounds that input caused.
	soundMark int
}

// New builds a server and registers its tools.
func New(o Options) *Server {
	if o.Settle <= 0 {
		o.Settle = 150 * time.Millisecond
	}
	if o.MaxSettle <= 0 {
		o.MaxSettle = 2 * time.Second
	}
	if o.Version == "" {
		o.Version = "dev"
	}
	if o.Starter == nil {
		o.Starter = term.Start
	}
	s := &Server{opts: o}
	s.mcp = mcp.NewServer(&mcp.Implementation{Name: "agentterm", Version: o.Version},
		&mcp.ServerOptions{Instructions: s.instructions()})
	s.register()
	return s
}

// MCP returns the protocol server, to run on a transport.
func (s *Server) MCP() *mcp.Server { return s.mcp }

// Run serves on stdin and stdout until the client disconnects, then hangs up
// the program.
func (s *Server) Run(ctx context.Context) error {
	defer s.Close()
	return s.mcp.Run(ctx, &mcp.StdioTransport{})
}

// Current returns the running terminal, or nil.
func (s *Server) Current() *term.Terminal {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.t
}

// Close hangs up the running program, if any.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.t != nil {
		s.t.Close()
		s.t = nil
	}
}

func (s *Server) instructions() string {
	d := s.opts.Defaults
	what := "any command passed to the start tool"
	if !s.opts.Open {
		what = "`" + strings.Join(d.Argv, " ") + "`"
	}
	return fmt.Sprintf(`agentterm is a terminal emulator for agents. It runs %s in a %dx%d terminal with the %q profile (Kitty graphics are answered and drawn when the profile is kitty).
Start with the start tool; keys, type and mouse return the screen text after the program settles, and screenshot returns a PNG of what a person would see, images included. Cells are numbered from 1. Use wait_for rather than sleeping, graphics_log to see the Kitty graphics commands the program sent and how each was answered, and capture to record animation as timed frames (with keys to start it, and a baseline to compare against an earlier run). screenshot with diff_previous, and diff_images, show what changed between two pictures.
Sound is captured, never played: results list the sounds that started since your last input, wait_for takes sound, and audio_log shows every audio command and saves the clips. Start with audio "mix" so a program that asks for sound support gets it, and audio_names so sounds have names.`,
		what, max(d.Cols, 1), max(d.Rows, 1), string(orDefault(d.Profile, term.Kitty)))
}

func orDefault(p, def term.Profile) term.Profile {
	if p == "" {
		return def
	}
	return p
}

// errNotRunning tells the agent how to begin.
var errNotRunning = errors.New("no program is running; call start first")

func (s *Server) current() (*term.Terminal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.t == nil {
		return nil, errNotRunning
	}
	return s.t, nil
}

// addTool registers a tool whose result is built by the handler.
func addTool[In any](s *Server, name, desc string, readOnly bool, fn func(context.Context, In) (*mcp.CallToolResult, error)) {
	mcp.AddTool(s.mcp, &mcp.Tool{Name: name, Description: desc,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly}},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
			res, err := fn(ctx, in)
			if err != nil {
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil, nil
			}
			return res, nil, nil
		})
}

type startIn struct {
	Command    []string `json:"command,omitempty" jsonschema:"program and arguments to run (open servers only)"`
	Dir        string   `json:"dir,omitempty" jsonschema:"working directory for the program (open servers only; default the server's)"`
	Cols       int      `json:"cols,omitempty" jsonschema:"columns (default from the server)"`
	Rows       int      `json:"rows,omitempty" jsonschema:"rows"`
	CellWidth  int      `json:"cell_width,omitempty" jsonschema:"cell width in pixels; programs use it to size images"`
	CellHeight int      `json:"cell_height,omitempty" jsonschema:"cell height in pixels"`
	Profile    string   `json:"profile,omitempty" jsonschema:"kitty, kitty-silent (claims kitty, never answers graphics), ansi or plain"`
	Env        []string `json:"env,omitempty" jsonschema:"extra KEY=VALUE environment entries"`
	ReplyDelay int      `json:"reply_delay_ms,omitempty" jsonschema:"answer the program's terminal queries this many ms late, like a slow or remote terminal, to test probe timeouts"`
	Audio      string   `json:"audio,omitempty" jsonschema:"how to answer a program that asks whether the terminal plays sound (Terminal Audio Protocol): off (never answer), clips (effects only) or mix (effects and music). Audio commands are captured in every mode"`
	AudioNames []string `json:"audio_names,omitempty" jsonschema:"directories of the program's sound files (.ogg, .opus, .s16le, .pcm, .raw); a sound with the same bytes is reported by file name instead of hash"`
	WaitFor    string   `json:"wait_for,omitempty" jsonschema:"text to wait for before returning"`
	TimeoutMS  int      `json:"timeout_ms,omitempty" jsonschema:"how long to wait for wait_for (default 10000)"`
	Screenshot bool     `json:"screenshot,omitempty" jsonschema:"also return a PNG"`
}

type keysIn struct {
	Keys       []string `json:"keys,omitempty" jsonschema:"key names sent in order: a single character, or enter, tab, esc, backspace, space, up, down, left, right, home, end, insert, delete, pgup, pgdn, f1-f12, with ctrl+, alt+ and shift+ prefixes"`
	Screenshot bool     `json:"screenshot,omitempty" jsonschema:"also return a PNG"`
	settleIn
}

type typeIn struct {
	Text       string `json:"text" jsonschema:"text to send; newlines are sent as Enter"`
	Paste      bool   `json:"paste,omitempty" jsonschema:"send as a bracketed paste when the program enabled it"`
	Enter      bool   `json:"enter,omitempty" jsonschema:"press Enter after the text"`
	Screenshot bool   `json:"screenshot,omitempty" jsonschema:"also return a PNG"`
	settleIn
}

type settleIn struct {
	SettleMS int `json:"settle_ms,omitempty" jsonschema:"quiet time before the screen is read (default 150; -1 to return at once)"`
}

type mouseIn struct {
	Action     string `json:"action,omitempty" jsonschema:"click (default), press, release, move, drag, scroll_up, scroll_down"`
	Button     string `json:"button,omitempty" jsonschema:"left (default), middle or right"`
	Col        int    `json:"col" jsonschema:"column, from 1"`
	Row        int    `json:"row" jsonschema:"row, from 1"`
	PixelX     int    `json:"pixel_x,omitempty" jsonschema:"exact pixel within the screen, from 0, for SGR-pixel programs"`
	PixelY     int    `json:"pixel_y,omitempty" jsonschema:"exact pixel within the screen, from 0"`
	Shift      bool   `json:"shift,omitempty"`
	Alt        bool   `json:"alt,omitempty"`
	Ctrl       bool   `json:"ctrl,omitempty"`
	Screenshot bool   `json:"screenshot,omitempty" jsonschema:"also return a PNG"`
	settleIn
}

type resizeIn struct {
	Cols       int  `json:"cols,omitempty" jsonschema:"new columns (default: unchanged)"`
	Rows       int  `json:"rows,omitempty" jsonschema:"new rows"`
	CellWidth  int  `json:"cell_width,omitempty" jsonschema:"new cell width in pixels, as when a person changes font size"`
	CellHeight int  `json:"cell_height,omitempty" jsonschema:"new cell height in pixels"`
	Screenshot bool `json:"screenshot,omitempty" jsonschema:"also return a PNG"`
	settleIn
}

type waitIn struct {
	Text       string `json:"text,omitempty" jsonschema:"substring to appear"`
	Regex      string `json:"regex,omitempty" jsonschema:"regular expression to match the screen text"`
	Gone       string `json:"gone,omitempty" jsonschema:"substring to disappear"`
	QuietMS    int    `json:"quiet_ms,omitempty" jsonschema:"no output for this long"`
	Images     int    `json:"images,omitempty" jsonschema:"this many new Kitty image placements"`
	Sound      string `json:"sound,omitempty" jsonschema:"a sound started since your last keys, type, mouse or start call: its file name from audio_names, any, bus:effects, bus:music, or sha:HASH"`
	Exit       bool   `json:"exit,omitempty" jsonschema:"the program exits"`
	TimeoutMS  int    `json:"timeout_ms,omitempty" jsonschema:"give up after this long (default 10000)"`
	Screenshot bool   `json:"screenshot,omitempty" jsonschema:"also return a PNG"`
}

type shotIn struct {
	DiffPrevious bool    `json:"diff_previous,omitempty" jsonschema:"also compare with the previous screenshot and return what changed, with a highlight image"`
	Col          int     `json:"col,omitempty" jsonschema:"crop: first column, from 1"`
	Row          int     `json:"row,omitempty" jsonschema:"crop: first row, from 1"`
	Cols         int     `json:"cols,omitempty" jsonschema:"crop: columns (default: to the right edge)"`
	Rows         int     `json:"rows,omitempty" jsonschema:"crop: rows (default: to the bottom)"`
	Scale        float64 `json:"scale,omitempty" jsonschema:"scale factor, e.g. 0.5 (default 1)"`
	Cursor       bool    `json:"cursor,omitempty" jsonschema:"draw the cursor"`
}

type inspectIn struct {
	Col  int `json:"col,omitempty" jsonschema:"first column, from 1 (default 1)"`
	Row  int `json:"row,omitempty" jsonschema:"first row, from 1 (default 1)"`
	Cols int `json:"cols,omitempty" jsonschema:"columns (default: to the right edge)"`
	Rows int `json:"rows,omitempty" jsonschema:"rows (default: to the bottom)"`
}

type logIn struct {
	Last int `json:"last,omitempty" jsonschema:"only the most recent N commands (default 50)"`
}

func (s *Server) register() {
	desc := "Start the program in a fresh terminal (stopping any running one) and return its first screen."
	if s.opts.Open {
		desc = "Start a command in a fresh terminal (stopping any running one) and return its first screen."
	}
	addTool(s, "start", desc, false, s.start)
	addTool(s, "keys", "Press keys and return the screen once the program settles.", false,
		func(ctx context.Context, in keysIn) (*mcp.CallToolResult, error) {
			t, err := s.current()
			if err != nil {
				return nil, err
			}
			if len(in.Keys) == 0 {
				return nil, errors.New("keys is empty; " + input.KeyHelp)
			}
			s.markSound(t)
			if err := t.Keys(in.Keys...); err != nil {
				return nil, err
			}
			return s.frame(t, in.settleIn, in.Screenshot)
		})
	addTool(s, "type", "Type text (or paste it) and return the screen once the program settles.", false,
		func(ctx context.Context, in typeIn) (*mcp.CallToolResult, error) {
			t, err := s.current()
			if err != nil {
				return nil, err
			}
			s.markSound(t)
			if err := t.Type(in.Text, in.Paste); err != nil {
				return nil, err
			}
			if in.Enter {
				if err := t.Keys("enter"); err != nil {
					return nil, err
				}
			}
			return s.frame(t, in.settleIn, in.Screenshot)
		})
	addTool(s, "mouse", "Click, press, release, move, drag or scroll at a cell. Fails if the program has not turned on mouse reporting.", false, s.mouse)
	addTool(s, "resize", "Resize the window in cells and/or change the cell size in pixels, then return the screen.", false, s.resize)
	addTool(s, "wait_for", "Wait until any given condition holds: text appears, regex matches, text is gone, output is quiet, N images are placed, a sound plays, or the program exits.", true, s.waitFor)
	addTool(s, "screenshot", "Return a PNG of the terminal as a person would see it, Kitty images included, plus its text and state. Crop to cells or scale to save tokens.", true, s.screenshot)
	addTool(s, "screen", "Return the screen text and terminal state (cursor, modes, mouse mode, placed images) without a picture.", true,
		func(ctx context.Context, _ struct{}) (*mcp.CallToolResult, error) {
			t, err := s.current()
			if err != nil {
				return nil, err
			}
			return s.result(t, term.SnapshotOptions{}, true)
		})
	addTool(s, "inspect", "Report the exact colors and attributes of a region as runs of same-styled text (palette index or #rrggbb, plus the color drawn), and which images cover it. Use it to check styling that a screenshot only suggests.", true, s.inspect)
	addTool(s, "graphics_log", "List the Kitty graphics commands the program sent and how each was answered, newest last.", true, s.graphicsLog)
	addTool(s, "audio_log", "List the sounds the program played and every audio command (Terminal Audio Protocol), with bus, volume, loops, timing and how each was answered, plus what plays now. Optionally save the clips to files.", false, s.audioLog)
	s.registerCapture()
	addTool(s, "stop", "Hang up the program and report how it ended.", false,
		func(ctx context.Context, _ struct{}) (*mcp.CallToolResult, error) {
			t, err := s.current()
			if err != nil {
				return nil, err
			}
			t.Close()
			res, err := s.result(t, term.SnapshotOptions{}, false)
			s.mu.Lock()
			if s.t == t {
				s.t = nil
			}
			s.mu.Unlock()
			return res, err
		})
}

func (s *Server) start(ctx context.Context, in startIn) (*mcp.CallToolResult, error) {
	o := s.opts.Defaults
	if len(in.Command) > 0 {
		if !s.opts.Open {
			return nil, fmt.Errorf("this server only runs %q; omit command", strings.Join(o.Argv, " "))
		}
		o.Argv = in.Command
	}
	if in.Dir != "" {
		if !s.opts.Open {
			return nil, errors.New("this server runs in a fixed directory; omit dir")
		}
		o.Dir = in.Dir
	}
	if len(o.Argv) == 0 && o.Transport == nil {
		return nil, errors.New("command is required")
	}
	if in.Cols > 0 {
		o.Cols = in.Cols
	}
	if in.Rows > 0 {
		o.Rows = in.Rows
	}
	if in.CellWidth > 0 {
		o.CellSize.X = in.CellWidth
	}
	if in.CellHeight > 0 {
		o.CellSize.Y = in.CellHeight
	}
	if in.Profile != "" {
		o.Profile = term.Profile(in.Profile)
	}
	o.Env = append(append([]string(nil), o.Env...), in.Env...)
	if in.ReplyDelay > 0 {
		o.ReplyDelay = time.Duration(in.ReplyDelay) * time.Millisecond
	}
	if in.Audio != "" {
		o.Audio = audio.Mode(in.Audio)
	}
	if err := o.Audio.Valid(); err != nil {
		return nil, err
	}
	if len(in.AudioNames) > 0 {
		o.AudioNames = in.AudioNames
	}
	s.Close()
	t, err := s.opts.Starter(o)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.t, s.soundMark = t, 0
	s.mu.Unlock()
	if in.WaitFor != "" {
		wctx, cancel := withTimeout(ctx, in.TimeoutMS)
		_, err := t.Wait(wctx, term.Cond{Cond: session.Cond{Text: in.WaitFor}})
		cancel()
		if err != nil {
			return nil, waitErr(err)
		}
	}
	return s.frame(t, settleIn{}, in.Screenshot)
}

func withTimeout(ctx context.Context, ms int) (context.Context, context.CancelFunc) {
	if ms <= 0 {
		ms = 10000
	}
	return context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
}

func (s *Server) mouse(ctx context.Context, in mouseIn) (*mcp.CallToolResult, error) {
	t, err := s.current()
	if err != nil {
		return nil, err
	}
	if in.Col < 1 || in.Row < 1 {
		return nil, errors.New("col and row start at 1")
	}
	ev := input.Mouse{X: in.Col - 1, Y: in.Row - 1, PX: in.PixelX, PY: in.PixelY, Shift: in.Shift, Alt: in.Alt, Ctrl: in.Ctrl}
	switch in.Button {
	case "", "left":
		ev.Button = input.Left
	case "middle":
		ev.Button = input.Middle
	case "right":
		ev.Button = input.Right
	default:
		return nil, fmt.Errorf("unknown button %q (left, middle or right)", in.Button)
	}
	s.markSound(t)
	switch in.Action {
	case "", "click":
		if in.Shift || in.Alt || in.Ctrl || in.PixelX != 0 || in.PixelY != 0 {
			if err = t.Mouse(ev); err == nil {
				ev.Action = input.Release
				err = t.Mouse(ev)
			}
		} else {
			err = t.Click(ev.Button, ev.X, ev.Y)
		}
	case "press":
		err = t.Mouse(ev)
	case "release":
		ev.Action = input.Release
		err = t.Mouse(ev)
	case "drag":
		ev.Action = input.Move
		err = t.Mouse(ev)
	case "move":
		ev.Action, ev.Button = input.Move, input.NoButton
		err = t.Mouse(ev)
	case "scroll_up", "scroll_down":
		ev.Button = input.WheelUp
		if in.Action == "scroll_down" {
			ev.Button = input.WheelDown
		}
		err = t.Mouse(ev)
	default:
		return nil, fmt.Errorf("unknown action %q", in.Action)
	}
	if errors.Is(err, input.ErrMouseOff) {
		return nil, errors.New("the program has not turned on mouse reporting, so a click would do nothing; use keys instead")
	}
	if err != nil {
		return nil, err
	}
	return s.frame(t, in.settleIn, in.Screenshot)
}

func (s *Server) resize(ctx context.Context, in resizeIn) (*mcp.CallToolResult, error) {
	t, err := s.current()
	if err != nil {
		return nil, err
	}
	snap, _ := t.Snapshot(term.SnapshotOptions{})
	cols, rows := snap.Cols, snap.Rows
	if in.Cols > 0 {
		cols = in.Cols
	}
	if in.Rows > 0 {
		rows = in.Rows
	}
	cell := image.Pt(snap.CellWidth, snap.CellHeight)
	if in.CellWidth > 0 {
		cell.X = in.CellWidth
	}
	if in.CellHeight > 0 {
		cell.Y = in.CellHeight
	}
	if err := t.Resize(cols, rows, cell); err != nil {
		return nil, err
	}
	return s.frame(t, in.settleIn, in.Screenshot)
}

func (s *Server) waitFor(ctx context.Context, in waitIn) (*mcp.CallToolResult, error) {
	t, err := s.current()
	if err != nil {
		return nil, err
	}
	c := term.Cond{Cond: session.Cond{Text: in.Text, Regex: in.Regex, Gone: in.Gone,
		Quiet: time.Duration(in.QuietMS) * time.Millisecond, Exit: in.Exit}, Images: in.Images, Sound: in.Sound, SoundAfter: s.mark()}
	if c.Text == "" && c.Regex == "" && c.Gone == "" && c.Quiet == 0 && !c.Exit && c.Images == 0 && c.Sound == "" {
		return nil, errors.New("give at least one of text, regex, gone, quiet_ms, images, sound or exit")
	}
	wctx, cancel := withTimeout(ctx, in.TimeoutMS)
	defer cancel()
	r, err := t.Wait(wctx, c)
	if err != nil && c.Sound != "" {
		return nil, fmt.Errorf("%w\n%s since your last input", waitErr(err), t.Audio().Heard(c.SoundAfter))
	}
	if err != nil {
		return nil, waitErr(err)
	}
	res, err := s.result(t, term.SnapshotOptions{Image: in.Screenshot}, false)
	if err == nil {
		head := fmt.Sprintf("matched %s after %v", r.Matched, r.Waited.Round(time.Millisecond))
		if r.Match != "" {
			head += fmt.Sprintf(": %q", r.Match)
		}
		res.Content = append([]mcp.Content{&mcp.TextContent{Text: head}}, res.Content...)
	}
	return res, err
}

func (s *Server) screenshot(ctx context.Context, in shotIn) (*mcp.CallToolResult, error) {
	t, err := s.current()
	if err != nil {
		return nil, err
	}
	o := term.SnapshotOptions{Image: true, Scale: in.Scale, Cursor: in.Cursor}
	if in.Col > 0 || in.Row > 0 || in.Cols > 0 || in.Rows > 0 {
		snap, _ := t.Snapshot(term.SnapshotOptions{})
		x, y := max(in.Col, 1)-1, max(in.Row, 1)-1
		w, h := in.Cols, in.Rows
		if w <= 0 {
			w = snap.Cols - x
		}
		if h <= 0 {
			h = snap.Rows - y
		}
		o.Crop = image.Rect(x, y, x+w, y+h)
	}
	res, snap, err := s.resultSnap(t, o, true)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	prev := s.lastShot
	s.lastShot = snap.Img
	s.mu.Unlock()
	if in.DiffPrevious {
		if prev == nil {
			res.Content = append(res.Content, &mcp.TextContent{Text: "no previous screenshot to compare with"})
			return res, nil
		}
		d, mask := capture.Compare(prev, s.lastShot, capture.DiffOptions{})
		diff, err := diffResult(d, capture.Highlight(s.lastShot, mask, d), "")
		if err != nil {
			return nil, err
		}
		res.Content = append(res.Content, diff.Content...)
	}
	return res, nil
}

func (s *Server) graphicsLog(ctx context.Context, in logIn) (*mcp.CallToolResult, error) {
	t, err := s.current()
	if err != nil {
		return nil, err
	}
	events, errs := t.Graphics()
	if in.Last <= 0 {
		in.Last = 50
	}
	total := len(events)
	if len(events) > in.Last {
		events = events[len(events)-in.Last:]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d graphics commands, %d errors", total, errs)
	if len(events) < total {
		fmt.Fprintf(&b, " (last %d shown)", len(events))
	}
	b.WriteString("\n")
	for _, e := range events {
		fmt.Fprintf(&b, "%s a=%s", e.Time.Format("15:04:05.000"), e.Action)
		if e.ImageID != 0 {
			fmt.Fprintf(&b, " i=%d", e.ImageID)
		}
		if e.Number != 0 {
			fmt.Fprintf(&b, " I=%d", e.Number)
		}
		if e.PlaceID != 0 {
			fmt.Fprintf(&b, " p=%d", e.PlaceID)
		}
		if e.Detail != "" {
			fmt.Fprintf(&b, " %s", e.Detail)
		}
		fmt.Fprintf(&b, " → %s\n", e.Result)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, nil
}

// frame lets the program settle after input and returns the screen.
func (s *Server) frame(t *term.Terminal, in settleIn, shot bool) (*mcp.CallToolResult, error) {
	if in.SettleMS >= 0 {
		quiet := s.opts.Settle
		if in.SettleMS > 0 {
			quiet = time.Duration(in.SettleMS) * time.Millisecond
		}
		t.Settle(quiet, max(s.opts.MaxSettle, 2*quiet))
	}
	return s.result(t, term.SnapshotOptions{Image: shot}, false)
}

// result renders a snapshot as a header, the screen text and optionally a
// PNG; with state it adds the JSON state.
func (s *Server) result(t *term.Terminal, o term.SnapshotOptions, state bool) (*mcp.CallToolResult, error) {
	res, _, err := s.resultSnap(t, o, state)
	return res, err
}

// resultSnap is result that also returns the snapshot it showed.
func (s *Server) resultSnap(t *term.Terminal, o term.SnapshotOptions, state bool) (*mcp.CallToolResult, term.Snapshot, error) {
	snap, err := t.Snapshot(o)
	if err != nil {
		return nil, snap, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%dx%d, cell %dx%dpx, cursor %d,%d", snap.Cols, snap.Rows, snap.CellWidth, snap.CellHeight, snap.Cursor.Col+1, snap.Cursor.Row+1)
	if !snap.CursorVisible {
		b.WriteString(" (hidden)")
	}
	if snap.AltScreen {
		b.WriteString(", alt screen")
	}
	if snap.Mouse != "off" {
		b.WriteString(", mouse " + snap.Mouse)
	}
	if snap.Animating {
		b.WriteString(", Kitty animation playing (use capture to see it move)")
	}
	if n := len(snap.Images); n > 0 {
		fmt.Fprintf(&b, ", %d image(s):", n)
		for _, im := range snap.Images {
			fmt.Fprintf(&b, " #%d at %d,%d %dx%d cells", im.ID, im.Col+1, im.Row+1, im.Cols, im.Rows)
		}
	}
	if snap.Title != "" {
		fmt.Fprintf(&b, ", title %q", snap.Title)
	}
	rep := t.Audio()
	for _, p := range rep.Playing {
		if p.Bus == audio.Music {
			fmt.Fprintf(&b, ", music %s at %d%%", p.Sound, p.Volume)
		}
	}
	if mark := s.mark(); len(rep.Plays(mark, "any")) > 0 {
		fmt.Fprintf(&b, "\n%s since your last input", rep.Heard(mark))
	}
	if rep.Errors > 0 {
		fmt.Fprintf(&b, "\n%d audio command(s) refused (see audio_log)", rep.Errors)
	}
	if snap.Exited != nil {
		if snap.Exited.Signal != "" {
			fmt.Fprintf(&b, "\nprogram ended by %s", snap.Exited.Signal)
		} else {
			fmt.Fprintf(&b, "\nprogram exited with code %d", snap.Exited.Code)
		}
	}
	b.WriteString("\n" + strings.Repeat("─", min(snap.Cols, 80)) + "\n")
	b.WriteString(snap.Text)
	content := []mcp.Content{&mcp.TextContent{Text: b.String()}}
	if state {
		j, _ := json.Marshal(snap)
		content = append(content, &mcp.TextContent{Text: string(j)})
	}
	if snap.PNG != nil {
		content = append(content, &mcp.ImageContent{Data: snap.PNG, MIMEType: "image/png"})
	}
	return &mcp.CallToolResult{Content: content}, snap, nil
}

// waitErr says what the screen showed when a wait failed.
func waitErr(err error) error {
	var we *session.WaitError
	if errors.As(err, &we) {
		why := "timed out"
		if errors.Is(err, session.ErrExited) {
			why = "the program exited"
		}
		return fmt.Errorf("%s after %v; the screen shows:\n%s", why, we.Waited.Round(time.Millisecond), we.Text)
	}
	return err
}

func (s *Server) inspect(ctx context.Context, in inspectIn) (*mcp.CallToolResult, error) {
	t, err := s.current()
	if err != nil {
		return nil, err
	}
	snap, err := t.Snapshot(term.SnapshotOptions{})
	if err != nil {
		return nil, err
	}
	x, y := max(in.Col, 1)-1, max(in.Row, 1)-1
	w, h := in.Cols, in.Rows
	if w <= 0 {
		w = snap.Cols - x
	}
	if h <= 0 {
		h = snap.Rows - y
	}
	ins, err := t.Inspect(image.Rect(x, y, x+w, y+h))
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d styled runs in columns %d-%d, rows %d-%d (blank default cells omitted)\n", len(ins.Runs), x+1, x+w, y+1, y+h)
	for _, r := range ins.Runs {
		fmt.Fprintf(&b, "row %d col %d-%d fg=%s", r.Row+1, r.Col+1, r.Col+r.Cols, r.Fg)
		if r.Fg != r.FgRGB {
			fmt.Fprintf(&b, "(%s)", r.FgRGB)
		}
		fmt.Fprintf(&b, " bg=%s", r.Bg)
		if r.Bg != r.BgRGB {
			fmt.Fprintf(&b, "(%s)", r.BgRGB)
		}
		if r.Attrs != "" {
			b.WriteString(" " + r.Attrs)
		}
		fmt.Fprintf(&b, " %q\n", r.Text)
	}
	for _, im := range ins.Images {
		fmt.Fprintf(&b, "image #%d covers col %d-%d, row %d-%d (%dx%d px drawn, z=%d)\n",
			im.ID, im.Col+1, im.Col+im.Cols, im.Row+1, im.Row+im.Rows, im.Width, im.Height, im.Z)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, nil
}
