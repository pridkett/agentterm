// Package script plays a small line-based script against a terminal, for
// tests and CI where an MCP client is not at hand:
//
//	# comments and blank lines are ignored
//	wait Main Menu            # wait for text (default timeout 10s)
//	wait-regex ^> $           # wait for a regular expression
//	wait-gone Loading         # wait for text to disappear
//	wait-images 1             # wait for N new Kitty image placements
//	wait-quiet 300ms          # wait for output to stop
//	wait-exit                 # wait for the program to exit
//	timeout 30s               # change the timeout for later waits
//	keys p enter ctrl+c       # press keys
//	type Zoë                  # type the rest of the line
//	line Zoë                  # type the rest of the line, then Enter
//	paste some text           # bracketed paste
//	click 10 3                # left click at column 10, row 3 (from 1)
//	click 10 3 ctrl           # Ctrl-click at the same cell
//	mouse right press 10 3    # any button and action at a cell
//	mouse left move 10 3 shift alt  # drag with modifiers
//	resize 100 30             # cells
//	cell 8 16                 # cell size in pixels
//	settle                    # wait until output is quiet for a moment
//	sleep 250ms
//	expect You win            # fail unless the screen contains the text
//	reject Error              # fail if the screen contains the text
//	screen                    # print the screen text
//	shot out.png [c r w h]    # save a PNG, optionally cropped to cells
//	log                       # print the Kitty graphics log
//	audio-mark                # later sound checks ignore sounds before this
//	wait-sound move           # wait for a sound played since the mark, then
//	                          # move the mark past it
//	expect-sound move         # fail unless the sound played since the mark
//	reject-sound error        # fail if the sound played since the mark
//	expect-music grid         # fail unless this plays on the music bus now
//	                          # (none: the music bus is silent)
//	reject-audio-errors       # fail if the terminal refused an audio command
//	audio-log [json]          # print every audio command, or the full report
//	audio-save dir            # save the clips (.ogg, .wav) and audio.json
//	inspect [c r w h]         # print colors and attributes as styled runs
//	capture dir [fps=10] [for=2s] [virtual] [keys=a,enter] [baseline=dir] [max-diff=0.5]
//	                          # record frames, a contact sheet, a GIF and a
//	                          # manifest; with baseline, fail if any frame
//	                          # differs by more than max-diff percent
//
// A sound is a file name from the terminal's AudioNames (without extension),
// any, bus:effects, bus:music, or sha:HASH (at least 8 digits). The mark
// starts at the beginning of the run. Programs that ask whether the terminal
// plays sound stay silent unless its Audio option is clips or mix.
package script

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pridkett/agentterm/capture"
	"github.com/pridkett/agentterm/input"
	"github.com/pridkett/agentterm/session"
	"github.com/pridkett/agentterm/term"
)

// Runner plays scripts.
type Runner struct {
	T       *term.Terminal
	Out     io.Writer // screen, log and progress output
	Dir     string    // where relative screenshot paths go
	Timeout time.Duration
	Settle  time.Duration

	audioMark int // sound checks look at audio events after this one
}

// Error is a script failure at a line.
type Error struct {
	Line   int
	Text   string
	Err    error
	Screen string
}

func (e *Error) Error() string {
	return fmt.Sprintf("line %d (%s): %v\nscreen:\n%s", e.Line, e.Text, e.Err, e.Screen)
}

func (e *Error) Unwrap() error { return e.Err }

// Run plays every line of r.
func (r *Runner) Run(ctx context.Context, src io.Reader) error {
	if r.Timeout <= 0 {
		r.Timeout = 10 * time.Second
	}
	if r.Settle <= 0 {
		r.Settle = 150 * time.Millisecond
	}
	if r.Out == nil {
		r.Out = io.Discard
	}
	sc := bufio.NewScanner(src)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if err := r.step(ctx, line); err != nil {
			s, _ := r.T.Snapshot(term.SnapshotOptions{})
			return &Error{Line: n, Text: line, Err: err, Screen: s.Text}
		}
	}
	return sc.Err()
}

func (r *Runner) wait(ctx context.Context, c term.Cond) error {
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	_, err := r.T.Wait(ctx, c)
	var we *session.WaitError
	if errors.As(err, &we) {
		return fmt.Errorf("%w after %v", we.Err, we.Waited.Round(time.Millisecond))
	}
	return err
}

func (r *Runner) step(ctx context.Context, line string) error {
	cmd, arg, _ := strings.Cut(line, " ")
	arg = strings.TrimLeft(arg, " ")
	fields := strings.Fields(arg)
	need := func(n int) error {
		if len(fields) < n {
			return fmt.Errorf("%s needs %d argument(s)", cmd, n)
		}
		return nil
	}
	switch cmd {
	case "wait":
		return r.wait(ctx, term.Cond{Cond: session.Cond{Text: arg}})
	case "wait-regex":
		return r.wait(ctx, term.Cond{Cond: session.Cond{Regex: arg}})
	case "wait-gone":
		return r.wait(ctx, term.Cond{Cond: session.Cond{Gone: arg}})
	case "wait-images":
		n, err := strconv.Atoi(arg)
		if err != nil || n < 1 {
			return fmt.Errorf("wait-images needs a count")
		}
		return r.wait(ctx, term.Cond{Images: n})
	case "wait-quiet":
		d, err := time.ParseDuration(arg)
		if err != nil {
			return err
		}
		return r.wait(ctx, term.Cond{Cond: session.Cond{Quiet: d}})
	case "wait-exit":
		return r.wait(ctx, term.Cond{Cond: session.Cond{Exit: true}})
	case "timeout":
		d, err := time.ParseDuration(arg)
		if err != nil {
			return err
		}
		r.Timeout = d
	case "keys":
		if err := need(1); err != nil {
			return err
		}
		return r.T.Keys(fields...)
	case "type":
		return r.T.Type(arg, false)
	case "line":
		if err := r.T.Type(arg, false); err != nil {
			return err
		}
		return r.T.Keys("enter")
	case "paste":
		return r.T.Type(arg, true)
	case "click", "mouse":
		if cmd == "click" {
			fields = append([]string{"left", "click"}, fields...)
		}
		if len(fields) < 4 {
			return fmt.Errorf("%s needs a column and row", cmd)
		}
		ev := input.Mouse{}
		switch fields[0] {
		case "left":
			ev.Button = input.Left
		case "middle":
			ev.Button = input.Middle
		case "right":
			ev.Button = input.Right
		case "wheel-up":
			ev.Button = input.WheelUp
		case "wheel-down":
			ev.Button = input.WheelDown
		case "none":
		default:
			return fmt.Errorf("unknown button %q", fields[0])
		}
		switch fields[1] {
		case "click", "press":
		case "release":
			ev.Action = input.Release
		case "move":
			ev.Action = input.Move
		default:
			return fmt.Errorf("unknown action %q", fields[1])
		}
		var err error
		if ev.X, ev.Y, err = cell(fields[2:4]); err != nil {
			return err
		}
		for _, mod := range fields[4:] {
			switch strings.ToLower(mod) {
			case "ctrl":
				ev.Ctrl = true
			case "shift":
				ev.Shift = true
			case "alt":
				ev.Alt = true
			default:
				return fmt.Errorf("unknown mouse modifier %q", mod)
			}
		}
		if fields[1] == "click" {
			return r.T.MouseClick(ev)
		}
		return r.T.Mouse(ev)
	case "resize":
		x, y, err := pair(fields)
		if err != nil {
			return err
		}
		return r.T.Resize(x, y, image.Point{})
	case "cell":
		x, y, err := pair(fields)
		if err != nil {
			return err
		}
		s, _ := r.T.Snapshot(term.SnapshotOptions{})
		return r.T.Resize(s.Cols, s.Rows, image.Pt(x, y))
	case "settle":
		r.T.Settle(r.Settle, r.Timeout)
	case "sleep":
		d, err := time.ParseDuration(arg)
		if err != nil {
			return err
		}
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return ctx.Err()
		}
	case "expect", "reject":
		s, _ := r.T.Snapshot(term.SnapshotOptions{})
		if has := strings.Contains(s.Text, arg); has != (cmd == "expect") {
			if has {
				return fmt.Errorf("screen contains %q", arg)
			}
			return fmt.Errorf("screen lacks %q", arg)
		}
	case "screen":
		s, _ := r.T.Snapshot(term.SnapshotOptions{})
		fmt.Fprintf(r.Out, "%s\n", s.Text)
	case "shot":
		if err := need(1); err != nil {
			return err
		}
		o := term.SnapshotOptions{Image: true}
		if len(fields) == 5 {
			var v [4]int
			for i := range v {
				n, err := strconv.Atoi(fields[i+1])
				if err != nil {
					return fmt.Errorf("shot crop: %v", err)
				}
				v[i] = n
			}
			o.Crop = image.Rect(v[0]-1, v[1]-1, v[0]-1+v[2], v[1]-1+v[3])
		} else if len(fields) != 1 {
			return fmt.Errorf("shot takes a file and optionally col row cols rows")
		}
		s, err := r.T.Snapshot(o)
		if err != nil {
			return err
		}
		path := fields[0]
		if !filepath.IsAbs(path) && r.Dir != "" {
			path = filepath.Join(r.Dir, path)
		}
		if err := os.WriteFile(path, s.PNG, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(r.Out, "saved %s (%dx%d)\n", path, s.ImageWidth, s.ImageHeight)
	case "inspect":
		var rect image.Rectangle
		if len(fields) == 4 {
			var v [4]int
			for i := range v {
				n, err := strconv.Atoi(fields[i])
				if err != nil {
					return fmt.Errorf("inspect: %v", err)
				}
				v[i] = n
			}
			rect = image.Rect(v[0]-1, v[1]-1, v[0]-1+v[2], v[1]-1+v[3])
		} else if len(fields) != 0 {
			return fmt.Errorf("inspect takes nothing or col row cols rows")
		}
		in, err := r.T.Inspect(rect)
		if err != nil {
			return err
		}
		for _, run := range in.Runs {
			fmt.Fprintf(r.Out, "row %d col %d-%d fg=%s(%s) bg=%s(%s) %s %q\n", run.Row+1, run.Col+1, run.Col+run.Cols,
				run.Fg, run.FgRGB, run.Bg, run.BgRGB, run.Attrs, run.Text)
		}
	case "log":
		events, errs := r.T.Graphics()
		fmt.Fprintf(r.Out, "%d graphics commands, %d errors\n", len(events), errs)
		for _, e := range events {
			fmt.Fprintf(r.Out, "a=%s i=%d p=%d %s → %s\n", e.Action, e.ImageID, e.PlaceID, e.Detail, e.Result)
		}
	case "capture":
		return r.capture(ctx, fields)
	case "audio-mark", "wait-sound", "expect-sound", "reject-sound", "expect-music", "reject-audio-errors", "audio-log", "audio-save":
		return r.audio(ctx, cmd, fields)
	default:
		return fmt.Errorf("unknown command %q", cmd)
	}
	return nil
}

func pair(f []string) (int, int, error) {
	if len(f) != 2 {
		return 0, 0, fmt.Errorf("want two numbers")
	}
	a, err1 := strconv.Atoi(f[0])
	b, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil || a < 1 || b < 1 {
		return 0, 0, fmt.Errorf("want two positive numbers, got %q", strings.Join(f, " "))
	}
	return a, b, nil
}

// cell parses a one-based column and row into zero-based coordinates.
func cell(f []string) (int, int, error) {
	x, y, err := pair(f)
	return x - 1, y - 1, err
}

// capture records the screen over time; see the package comment.
func (r *Runner) capture(ctx context.Context, fields []string) error {
	if len(fields) == 0 {
		return errors.New("capture needs a directory")
	}
	dir := fields[0]
	if !filepath.IsAbs(dir) && r.Dir != "" {
		dir = filepath.Join(r.Dir, dir)
	}
	var o capture.Options
	var keys []string
	baseline, maxDiff := "", -1.0
	for _, f := range fields[1:] {
		k, v, _ := strings.Cut(f, "=")
		var err error
		switch k {
		case "fps":
			o.FPS, err = strconv.ParseFloat(v, 64)
		case "for":
			o.Duration, err = time.ParseDuration(v)
		case "virtual":
			o.Virtual = true
		case "keys":
			keys = strings.Split(v, ",")
		case "baseline":
			baseline = v
			if !filepath.IsAbs(baseline) && r.Dir != "" {
				baseline = filepath.Join(r.Dir, baseline)
			}
		case "max-diff":
			maxDiff, err = strconv.ParseFloat(v, 64)
		default:
			return fmt.Errorf("capture: unknown option %q", f)
		}
		if err != nil {
			return fmt.Errorf("capture %s: %v", k, err)
		}
	}
	src := r.T.CaptureSource(term.SnapshotOptions{})
	if len(keys) > 0 {
		inner, pressed := src, false
		src = func(at time.Time) (image.Image, error) {
			img, err := inner(at)
			if err == nil && !pressed {
				pressed = true
				err = r.T.Keys(keys...)
			}
			return img, err
		}
	}
	c, err := capture.Record(ctx, src, o)
	if err != nil {
		return err
	}
	if err := c.Write(dir, capture.AllOutputs); err != nil {
		return err
	}
	fmt.Fprintln(r.Out, c.Summary())
	if baseline == "" {
		return nil
	}
	before, err := capture.Load(baseline)
	if err != nil {
		return err
	}
	d, err := capture.CompareRuns(before, c, o.Diff, dir)
	if err != nil {
		return err
	}
	fmt.Fprintln(r.Out, "against "+baseline+": "+d.Summary())
	if maxDiff >= 0 && (d.MaxPercent > maxDiff || d.CountChanged) {
		return fmt.Errorf("capture differs from %s by up to %.2f%%, more than max-diff %g", baseline, d.MaxPercent, maxDiff)
	}
	return nil
}
