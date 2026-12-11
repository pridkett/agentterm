// Package capture records a terminal screen as a timed series of frames, for
// checking animation: it samples at a set frame rate, diffs each frame
// against the one before, and writes the frames, a contact sheet, an
// animated GIF and a JSON manifest. Compare and CompareRuns diff single
// images and whole captures, such as a run before and after a change.
package capture

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"time"
)

// Format names the manifest layout.
const Format = "agentterm.capture.v1"

// Source renders the screen as it looks at a moment. at sets the clock that
// terminal-side animation plays on; the screen text is always current.
type Source func(at time.Time) (image.Image, error)

// Options choose how a capture samples.
type Options struct {
	FPS      float64       // frames per second (default 10, at most 60)
	Duration time.Duration // how long to record (default 2s)
	// MaxFrames stops early (default 300).
	MaxFrames int
	// Virtual does not wait in real time: frames are rendered back to back
	// with the animation clock stepped by 1/FPS. It is exact and fast for
	// terminal-side (Kitty a=a) animation, but a program's own output does
	// not advance, so use real time for animation a program draws itself.
	Virtual bool
	// Diff tunes the frame-to-frame comparison.
	Diff DiffOptions
	// Start is the virtual clock's start (default now).
	Start time.Time
}

func (o *Options) defaults() error {
	if o.FPS == 0 {
		o.FPS = 10
	}
	if o.FPS < 0 || o.FPS > 60 {
		return fmt.Errorf("fps must be between 0 and 60, got %g", o.FPS)
	}
	if o.Duration == 0 {
		o.Duration = 2 * time.Second
	}
	if o.Duration < 0 {
		return errors.New("duration must be positive")
	}
	if o.MaxFrames <= 0 {
		o.MaxFrames = 300
	}
	return nil
}

// Frame is one sample.
type Frame struct {
	Index int    `json:"index"` // from 0
	AtMS  int64  `json:"at_ms"` // since the capture started
	File  string `json:"file,omitempty"`
	// Change is the difference from the previous frame; absent on the first.
	Change *Diff `json:"change,omitempty"`
	// Same is set when the frame equals the previous one.
	Same  bool        `json:"same,omitempty"`
	Image image.Image `json:"-"`
	mask  *image.Alpha
}

// Capture is a recorded series and, once written, where its files are.
type Capture struct {
	Format     string  `json:"format"`
	FPS        float64 `json:"fps"`
	DurationMS int64   `json:"duration_ms"`
	Virtual    bool    `json:"virtual,omitempty"`
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	Frames     []Frame `json:"frames"`
	// Distinct counts frames that differ from the one before, plus the first.
	Distinct int `json:"distinct"`
	// Changed is the union of everything that changed during the capture.
	Changed *Rect  `json:"changed,omitempty"`
	Dir     string `json:"dir,omitempty"`
	Contact string `json:"contact_sheet,omitempty"`
	GIF     string `json:"gif,omitempty"`
	// Note says why a capture stopped early or saw nothing move.
	Note string `json:"note,omitempty"`
}

// Record samples src at o.FPS for o.Duration.
func Record(ctx context.Context, src Source, o Options) (*Capture, error) {
	if err := o.defaults(); err != nil {
		return nil, err
	}
	interval := time.Duration(float64(time.Second) / o.FPS)
	c := &Capture{Format: Format, FPS: o.FPS, Virtual: o.Virtual}
	start := o.Start
	if start.IsZero() {
		start = time.Now()
	}
	wall := time.Now()
	var changed image.Rectangle
	for i := 0; ; i++ {
		due := time.Duration(i) * interval
		if due > o.Duration || i >= o.MaxFrames {
			if i >= o.MaxFrames && due <= o.Duration {
				c.Note = fmt.Sprintf("stopped at max_frames %d", o.MaxFrames)
			}
			break
		}
		at := start.Add(due)
		if !o.Virtual {
			if wait := time.Until(wall.Add(due)); wait > 0 {
				select {
				case <-ctx.Done():
					return c, ctx.Err()
				case <-time.After(wait):
				}
			}
			at = time.Now()
		}
		img, err := src(at)
		if err != nil {
			return c, err
		}
		f := Frame{Index: i, AtMS: at.Sub(start).Milliseconds(), Image: img}
		if i == 0 {
			c.Width, c.Height = img.Bounds().Dx(), img.Bounds().Dy()
			c.Distinct = 1
		} else {
			d, mask := Compare(c.Frames[i-1].Image, img, o.Diff)
			if d.Changed() {
				f.Change, f.mask = &d, mask
				c.Distinct++
				if d.Bounds != nil {
					changed = changed.Union(d.Bounds.Image())
				}
			} else {
				f.Same = true
			}
		}
		c.Frames = append(c.Frames, f)
		if ctx.Err() != nil {
			return c, ctx.Err()
		}
	}
	if n := len(c.Frames); n > 0 {
		c.DurationMS = c.Frames[n-1].AtMS
	}
	if !changed.Empty() {
		r := rectOf(changed)
		c.Changed = &r
	} else if c.Note == "" {
		c.Note = "nothing changed during the capture"
	}
	return c, nil
}

// WriteOptions choose what Write produces.
type WriteOptions struct {
	Frames     bool // every frame as frame-NNNN.png (default on via Write)
	Highlights bool // change-NNNN.png for each frame that changed
	Contact    bool // contact.png
	GIF        bool // capture.gif
	// SheetWidth bounds the contact sheet's width in pixels (default 1600).
	SheetWidth int
}

// AllOutputs writes everything.
var AllOutputs = WriteOptions{Frames: true, Highlights: true, Contact: true, GIF: true}

// Write saves the capture into dir, creating it, and records the paths in
// the capture and in dir/manifest.json.
func (c *Capture) Write(dir string, o WriteOptions) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	c.Dir = dir
	for i := range c.Frames {
		f := &c.Frames[i]
		if o.Frames {
			f.File = fmt.Sprintf("frame-%04d.png", f.Index)
			if err := writePNG(filepath.Join(dir, f.File), f.Image); err != nil {
				return err
			}
		}
		if o.Highlights && f.Change != nil && f.mask != nil {
			if err := writePNG(filepath.Join(dir, fmt.Sprintf("change-%04d.png", f.Index)), Highlight(f.Image, f.mask, *f.Change)); err != nil {
				return err
			}
		}
	}
	if o.Contact && len(c.Frames) > 0 {
		c.Contact = "contact.png"
		if err := writePNG(filepath.Join(dir, c.Contact), c.Sheet(o.SheetWidth)); err != nil {
			return err
		}
	}
	if o.GIF && len(c.Frames) > 0 {
		c.GIF = "capture.gif"
		if err := c.writeGIF(filepath.Join(dir, c.GIF)); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), append(data, '\n'), 0o644)
}

// Load reads a written capture's manifest and frames.
func Load(dir string) (*Capture, error) {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var c Capture
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	if c.Format != Format {
		return nil, fmt.Errorf("%s: manifest format %q, want %q", dir, c.Format, Format)
	}
	c.Dir = dir
	for i := range c.Frames {
		if c.Frames[i].File == "" {
			return nil, fmt.Errorf("%s: frame %d was not written", dir, i)
		}
		if c.Frames[i].Image, err = readPNG(filepath.Join(dir, c.Frames[i].File)); err != nil {
			return nil, err
		}
	}
	return &c, nil
}
