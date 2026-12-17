// Package term ties agentterm together: a program (or remote host) running
// in a session, the emulator, the Kitty graphics store and the renderer.
// A Terminal is what the MCP server and command line drive: send keys, text
// and mouse events, resize, wait for the screen, and take snapshots.
//
// Coordinates in this package are zero-based; the MCP server and command
// line present them one-based, as terminals do.
package term

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/pridkett/agentterm/audio"
	"github.com/pridkett/agentterm/capture"
	"github.com/pridkett/agentterm/input"
	"github.com/pridkett/agentterm/kitty"
	"github.com/pridkett/agentterm/render"
	"github.com/pridkett/agentterm/session"
	"github.com/pridkett/agentterm/vt"
)

// Profile chooses what kind of terminal the program sees.
type Profile string

const (
	// Kitty claims xterm-kitty, truecolor and answers graphics commands.
	Kitty Profile = "kitty"
	// KittySilent claims xterm-kitty but never answers graphics commands,
	// to test how a program handles a probe that times out.
	KittySilent Profile = "kitty-silent"
	// ANSI is a truecolor xterm without graphics.
	ANSI Profile = "ansi"
	// Plain is a 16-color xterm without graphics or truecolor.
	Plain Profile = "plain"
)

// Valid reports whether p is a known profile.
func (p Profile) Valid() error {
	switch p {
	case Kitty, KittySilent, ANSI, Plain:
		return nil
	}
	return fmt.Errorf("unknown profile %q (choose kitty, kitty-silent, ansi or plain)", string(p))
}

// Term is the TERM value the profile claims.
func (p Profile) Term() string {
	switch p {
	case ANSI:
		return "xterm-256color"
	case Plain:
		return "xterm"
	}
	return "xterm-kitty"
}

// Env is the environment the profile sets (COLORTERM).
func (p Profile) Env() []string {
	if p == Plain {
		return []string{"COLORTERM="}
	}
	return []string{"COLORTERM=truecolor"}
}

// Profiles lists the supported profiles.
func Profiles() []Profile { return []Profile{Kitty, KittySilent, ANSI, Plain} }

// Options configure a Terminal.
type Options struct {
	Argv     []string    // program and arguments, run directly
	Dir      string      // working directory
	Env      []string    // KEY=VALUE overrides
	Cols     int         // default 80
	Rows     int         // default 24
	CellSize image.Point // default 10x20 pixels
	Profile  Profile     // default Kitty
	Fonts    *render.Fonts
	// Output receives a copy of the program's raw output (recording).
	Output io.Writer
	// Recorder, if set, is told about input sent and resizes, alongside
	// Output, to record a whole session.
	Recorder Recorder
	// ReplyDelay holds back the terminal's answers to the program's
	// queries, as a slow or remote terminal would.
	ReplyDelay time.Duration
	// Transport, if set, is used instead of starting Argv locally (SSH).
	Transport session.Transport
	// Audio is how the terminal answers a program that asks whether it
	// plays sound (the Terminal Audio Protocol); default audio.Off. The
	// program's audio commands are captured in every mode; see Audio.
	Audio audio.Mode
	// AudioNames are directories of sound files, so captured sounds are
	// reported by file name instead of hash.
	AudioNames []string
}

// Recorder hears what a Terminal sends to its program.
type Recorder interface {
	Input(p []byte)
	Resize(cols, rows int, cell image.Point)
}

// Terminal is a running program with its screen and images.
type Terminal struct {
	opts  Options
	sess  *session.Session
	store *kitty.Store
	audio *audio.Store // used with the session locked
	mu    sync.Mutex   // guards placed
	// placed counts placements made, so waits can notice new images.
	placed int
}

// graphics adapts the image and audio stores to the session, counting new
// placements and honoring the profile. A silent terminal ignores graphics
// commands; audio is separate from the profile.
type graphics struct {
	t      *Terminal
	silent bool
}

func (g graphics) APC(vt *vt.Terminal, data []byte) {
	g.t.audio.APC(vt.Reply, data)
	if g.silent {
		return
	}
	before := len(g.t.store.Events())
	g.t.store.APC(vt, data)
	for _, ev := range g.t.store.Events()[before:] {
		if (ev.Action == "T" || ev.Action == "p") && ev.Result == "OK" {
			g.t.mu.Lock()
			g.t.placed++
			g.t.mu.Unlock()
		}
	}
}

func (g graphics) Scroll(alt bool, top, bottom, n int) { g.t.store.Scroll(alt, top, bottom, n) }
func (g graphics) Clear(alt, both bool) {
	g.t.store.Clear(alt, both)
	if both { // a terminal reset
		g.t.audio.Reset()
	}
}

// Start runs a program (or attaches opts.Transport) in a new terminal.
func Start(opts Options) (*Terminal, error) {
	if opts.Cols <= 0 {
		opts.Cols = 80
	}
	if opts.Rows <= 0 {
		opts.Rows = 24
	}
	if opts.CellSize.X <= 0 || opts.CellSize.Y <= 0 {
		opts.CellSize = image.Pt(10, 20)
	}
	if opts.Profile == "" {
		opts.Profile = Kitty
	}
	if len(opts.Argv) == 0 && opts.Transport == nil {
		return nil, ErrNoProgram
	}
	if err := opts.Audio.Valid(); err != nil {
		return nil, err
	}
	names, err := audio.LoadNames(opts.AudioNames...)
	if err != nil {
		return nil, err
	}
	t := &Terminal{opts: opts, store: kitty.NewStore(kitty.Limits{}), audio: audio.NewStore(opts.Audio, names)}
	cfg := session.Config{
		Argv: opts.Argv, Dir: opts.Dir, Cols: opts.Cols, Rows: opts.Rows,
		CellSize: opts.CellSize, Output: opts.Output, ReplyDelay: opts.ReplyDelay,
	}
	if err := opts.Profile.Valid(); err != nil {
		return nil, err
	}
	cfg.Term = opts.Profile.Term()
	cfg.Graphics = graphics{t: t, silent: opts.Profile != Kitty}
	cfg.Env = append(opts.Profile.Env(), opts.Env...)
	if opts.Transport != nil {
		t.sess, err = session.Attach(opts.Transport, cfg)
	} else {
		t.sess, err = session.Start(cfg)
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

// Options returns the options the terminal started with.
func (t *Terminal) Options() Options { return t.opts }

// Session returns the underlying session.
func (t *Terminal) Session() *session.Session { return t.sess }

// Close hangs up the program.
func (t *Terminal) Close() error { return t.sess.Close() }

// Done is closed when the program has exited.
func (t *Terminal) Done() <-chan struct{} { return t.sess.Done() }

// Exit reports how the program ended, once it has.
func (t *Terminal) Exit() (session.Exit, bool) { return t.sess.Exit() }

func (t *Terminal) modes() (m vt.Modes, cell image.Point) {
	t.sess.Do(func(v *vt.Terminal) { m, cell = v.Modes(), v.CellSize() })
	return
}

// Keys sends named keys, such as "enter", "ctrl+c" or "f1".
func (t *Terminal) Keys(names ...string) error {
	m, _ := t.modes()
	b, err := input.Keys(names, m)
	if err != nil {
		return err
	}
	_, err = t.write(b)
	return err
}

// Type sends text as typed, or as a paste.
func (t *Terminal) Type(text string, paste bool) error {
	m, _ := t.modes()
	_, err := t.write(input.Text(text, paste, m))
	return err
}

// Mouse sends a mouse event at a zero-based cell.
func (t *Terminal) Mouse(ev input.Mouse) error {
	m, cell := t.modes()
	b, err := input.EncodeMouse(ev, m, cell)
	if err != nil {
		return err
	}
	_, err = t.write(b)
	return err
}

// Click presses and releases a button at a zero-based cell.
func (t *Terminal) Click(b input.Button, x, y int) error {
	return t.MouseClick(input.Mouse{Button: b, X: x, Y: y})
}

// MouseClick sends a full click, preserving modifiers and pixel position.
func (t *Terminal) MouseClick(ev input.Mouse) error {
	m, cell := t.modes()
	data, err := ev.Click(m, cell)
	if err != nil {
		return err
	}
	_, err = t.write(data)
	return err
}

// Resize changes the window size; a zero cell size keeps the current one.
func (t *Terminal) Resize(cols, rows int, cell image.Point) error {
	if err := t.sess.Resize(cols, rows, cell); err != nil {
		return err
	}
	if t.opts.Recorder != nil {
		var c image.Point
		t.sess.Do(func(v *vt.Terminal) { c = v.CellSize() })
		t.opts.Recorder.Resize(cols, rows, c)
	}
	return nil
}

// Write sends raw bytes to the program.
func (t *Terminal) Write(p []byte) (int, error) { return t.write(p) }

func (t *Terminal) write(p []byte) (int, error) {
	n, err := t.sess.Write(p)
	if t.opts.Recorder != nil && n > 0 {
		t.opts.Recorder.Input(p[:n])
	}
	return n, err
}

// Cond is what to wait for. Images waits for that many new image
// placements after the call starts. Sound waits for a sound that fits the
// pattern (see audio.Event.Matches) and started after audio event SoundAfter,
// which may be before the call; AudioSeq gives the current event.
type Cond struct {
	session.Cond
	Images     int
	Sound      string
	SoundAfter int
}

// Wait blocks until a condition is met or ctx ends. Screen text has no
// trailing spaces, so they are trimmed from Text and Gone: a prompt such as
// "> " matches.
func (t *Terminal) Wait(ctx context.Context, c Cond) (session.Result, error) {
	if trimmed := strings.TrimRight(c.Text, " "); trimmed != "" {
		c.Text = trimmed
	}
	if trimmed := strings.TrimRight(c.Gone, " "); trimmed != "" {
		c.Gone = trimmed
	}
	matched := "predicate"
	if c.Images > 0 {
		t.mu.Lock()
		target := t.placed + c.Images
		t.mu.Unlock()
		pred := c.Predicate
		c.Predicate = func(v *vt.Terminal) bool {
			t.mu.Lock()
			done := t.placed >= target
			t.mu.Unlock()
			if done {
				matched = "images"
			}
			return done || pred != nil && pred(v)
		}
	}
	var sound string
	if c.Sound != "" {
		if err := t.Audio().CheckPattern(c.Sound); err != nil {
			return session.Result{}, err
		}
		pred := c.Predicate
		c.Predicate = func(v *vt.Terminal) bool {
			if plays := t.audio.Plays(c.SoundAfter, c.Sound); len(plays) > 0 {
				matched, sound = "sound", plays[0].String()
				return true
			}
			return pred != nil && pred(v)
		}
	}
	res, err := t.sess.WaitFor(ctx, c.Cond)
	if err == nil && res.Matched == "predicate" {
		res.Matched = matched
		if matched == "sound" {
			res.Match = sound
		}
	}
	return res, err
}

// Settle waits until the program has been quiet for quiet, up to max. It
// does not fail when the program keeps drawing or exits.
func (t *Terminal) Settle(quiet, max time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), max)
	defer cancel()
	_, _ = t.sess.WaitFor(ctx, session.Cond{Quiet: quiet, Exit: true})
}

// SnapshotOptions choose what a snapshot includes.
type SnapshotOptions struct {
	Image  bool            // render a PNG
	Crop   image.Rectangle // zero-based cell rectangle; empty means all
	Scale  float64         // 0 or 1 means unscaled
	Cursor bool            // draw the cursor
	// At draws Kitty animations as they are at this time instead of now,
	// for captures on a virtual clock.
	At time.Time
	// NoPNG renders Img without encoding PNG, for callers that compare or
	// combine frames.
	NoPNG bool
}

// Snapshot is the state of the terminal at one moment.
type Snapshot struct {
	PNG           []byte      `json:"-"`
	Text          string      `json:"text"`
	Cols          int         `json:"cols"`
	Rows          int         `json:"rows"`
	CellWidth     int         `json:"cell_width"`
	CellHeight    int         `json:"cell_height"`
	Cursor        Point       `json:"cursor"`
	CursorVisible bool        `json:"cursor_visible"`
	AltScreen     bool        `json:"alt_screen"`
	Title         string      `json:"title,omitempty"`
	Mouse         string      `json:"mouse"`
	Modes         []string    `json:"modes,omitempty"`
	Images        []ImageInfo `json:"images,omitempty"`
	Exited        *ExitInfo   `json:"exited,omitempty"`
	Generation    uint64      `json:"generation"`
	ImageWidth    int         `json:"image_width,omitempty"`
	ImageHeight   int         `json:"image_height,omitempty"`
	// Animating is set when a placed Kitty image is playing frames, so the
	// screen changes without output; capture it over time to check it.
	Animating bool `json:"animating,omitempty"`
	// Img is the rendered screen when SnapshotOptions.Image is set.
	Img *image.RGBA `json:"-"`
}

// Point is a zero-based cell.
type Point struct {
	Col int `json:"col"`
	Row int `json:"row"`
}

// ImageInfo describes a placed image.
type ImageInfo struct {
	ID        uint32 `json:"id"`
	Number    uint32 `json:"number,omitempty"`
	Placement uint32 `json:"placement,omitempty"`
	Col       int    `json:"col"`
	Row       int    `json:"row"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
	Width     int    `json:"width"`  // drawn size in pixels
	Height    int    `json:"height"` //
	Z         int32  `json:"z"`
}

// ExitInfo describes how the program ended.
type ExitInfo struct {
	Code   int    `json:"code"`
	Signal string `json:"signal,omitempty"`
}

// Snapshot captures the screen.
func (t *Terminal) Snapshot(o SnapshotOptions) (Snapshot, error) {
	var vs vt.Snapshot
	var layers []kitty.Layer
	var placements []kitty.Placement
	var footprints []image.Rectangle
	var animating bool
	t.sess.Do(func(v *vt.Terminal) {
		vs = v.Snapshot()
		at := o.At
		if at.IsZero() {
			at = t.store.Clock()
		}
		layers = t.store.LayersAt(vs.Alt, vs.CellSize, at)
		animating = t.store.Animating(vs.Alt)
		placements = t.store.Placements(vs.Alt)
		for _, p := range placements {
			footprints = append(footprints, t.store.Footprint(p, vs.CellSize))
		}
	})
	s := Snapshot{
		Text: textOf(vs), Cols: vs.Cols, Rows: vs.Rows,
		CellWidth: vs.CellSize.X, CellHeight: vs.CellSize.Y,
		Cursor: Point{vs.Cursor.X, vs.Cursor.Y}, CursorVisible: vs.CursorVisible,
		AltScreen: vs.Alt, Title: vs.Title, Mouse: mouseMode(vs.Modes),
		Modes: modeNames(vs.Modes), Generation: vs.Generation, Animating: animating,
	}
	for i, p := range placements {
		s.Images = append(s.Images, ImageInfo{
			ID: p.ImageID, Placement: p.ID, Col: p.Cell.X, Row: p.Cell.Y,
			Cols: footprints[i].Dx(), Rows: footprints[i].Dy(),
			Width: layers[i].Size.X, Height: layers[i].Size.Y, Z: p.Z,
		})
	}
	for i := range s.Images {
		for _, img := range t.store.Images() {
			if img.ID == s.Images[i].ID {
				s.Images[i].Number = img.Number
			}
		}
	}
	if e, ok := t.sess.Exit(); ok {
		s.Exited = &ExitInfo{Code: e.Code, Signal: e.Signal}
	}
	if o.Image {
		imgs := make([]render.Image, len(layers))
		for i, l := range layers {
			imgs[i] = render.Image(l)
		}
		out := render.Render(vs, imgs, render.Options{Cursor: o.Cursor, Crop: o.Crop, Scale: o.Scale, Fonts: t.opts.Fonts})
		s.Img = out
		s.ImageWidth, s.ImageHeight = out.Bounds().Dx(), out.Bounds().Dy()
		if o.NoPNG {
			return s, nil
		}
		png, err := render.EncodePNG(out)
		if err != nil {
			return s, err
		}
		s.PNG = png
	}
	return s, nil
}

func textOf(s vt.Snapshot) string {
	lines := make([]string, s.Rows)
	for y, row := range s.Cells {
		var b strings.Builder
		for _, c := range row {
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
	n := len(lines)
	for n > 0 && lines[n-1] == "" {
		n--
	}
	return strings.Join(lines[:n], "\n")
}

func mouseMode(m vt.Modes) string {
	mode := "off"
	switch {
	case m.MouseAny:
		mode = "any-motion"
	case m.MouseButton:
		mode = "button-motion"
	case m.MouseNormal:
		mode = "press-release"
	case m.MouseX10:
		mode = "press"
	}
	if mode != "off" {
		switch {
		case m.MouseSGRPixels:
			mode += ",sgr-pixels"
		case m.MouseSGR:
			mode += ",sgr"
		case m.MouseURXVT:
			mode += ",urxvt"
		case m.MouseUTF8:
			mode += ",utf8"
		}
	}
	return mode
}

func modeNames(m vt.Modes) []string {
	var out []string
	add := func(on bool, name string) {
		if on {
			out = append(out, name)
		}
	}
	add(m.AppCursor, "app-cursor")
	add(m.AppKeypad, "app-keypad")
	add(m.BracketedPaste, "bracketed-paste")
	add(m.FocusEvents, "focus-events")
	add(m.SyncOutput, "synchronized-output")
	add(m.Insert, "insert")
	add(!m.AutoWrap, "no-autowrap")
	add(m.Origin, "origin")
	return out
}

// Graphics returns the Kitty store's command log and error count.
func (t *Terminal) Graphics() (events []kitty.Event, errs int) {
	t.sess.Do(func(*vt.Terminal) { events, errs = t.store.Events(), t.store.Errors() })
	return
}

// Audio returns what the program has done with sound: every audio command,
// the clips it uploaded, and what plays now.
func (t *Terminal) Audio() (r audio.Report) {
	t.sess.Do(func(*vt.Terminal) { r = t.audio.Report() })
	return
}

// AudioSeq returns the number of the last audio event, to find the sounds
// that play after this moment.
func (t *Terminal) AudioSeq() (n int) {
	t.sess.Do(func(*vt.Terminal) { n = t.audio.Seq() })
	return
}

// ErrNoProgram is returned when Options has neither Argv nor Transport.
var ErrNoProgram = errors.New("term: no program to run")

// SetClock sets the clock Kitty animations play on and audio events are
// stamped with; nil restores the wall clock. A replay sets it to the recording's time.
func (t *Terminal) SetClock(now func() time.Time) {
	t.sess.Do(func(*vt.Terminal) { t.store.SetClock(now); t.audio.SetClock(now) })
}

// CaptureSource renders the screen for capture.Record, with Kitty
// animations shown at the time the capture asks for.
func (t *Terminal) CaptureSource(o SnapshotOptions) capture.Source {
	return func(at time.Time) (image.Image, error) {
		o.Image, o.NoPNG, o.At = true, true, at
		s, err := t.Snapshot(o)
		if err != nil {
			return nil, err
		}
		return s.Img, nil
	}
}
