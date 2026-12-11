package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pridkett/agentterm/capture"
	"github.com/pridkett/agentterm/term"
)

type cropIn struct {
	Col  int `json:"col,omitempty" jsonschema:"crop: first column, from 1"`
	Row  int `json:"row,omitempty" jsonschema:"crop: first row, from 1"`
	Cols int `json:"cols,omitempty" jsonschema:"crop: columns (default: to the right edge)"`
	Rows int `json:"rows,omitempty" jsonschema:"crop: rows (default: to the bottom)"`
}

// rect converts the crop to a zero-based cell rectangle, or empty for all.
func (c cropIn) rect(t *term.Terminal) image.Rectangle {
	if c.Col <= 0 && c.Row <= 0 && c.Cols <= 0 && c.Rows <= 0 {
		return image.Rectangle{}
	}
	snap, _ := t.Snapshot(term.SnapshotOptions{})
	x, y := max(c.Col, 1)-1, max(c.Row, 1)-1
	w, h := c.Cols, c.Rows
	if w <= 0 {
		w = snap.Cols - x
	}
	if h <= 0 {
		h = snap.Rows - y
	}
	return image.Rect(x, y, x+w, y+h)
}

type captureIn struct {
	FPS        float64  `json:"fps,omitempty" jsonschema:"frames per second (default 10, at most 60)"`
	DurationMS int      `json:"duration_ms,omitempty" jsonschema:"how long to record (default 2000, at most 30000)"`
	MaxFrames  int      `json:"max_frames,omitempty" jsonschema:"stop after this many frames (default 300)"`
	Virtual    bool     `json:"virtual,omitempty" jsonschema:"render back to back on a virtual clock instead of waiting: exact and instant for Kitty terminal-side animation (a=a), but the program's own output does not advance"`
	Keys       []string `json:"keys,omitempty" jsonschema:"keys to press right after the first frame, to record the animation they start"`
	Out        string   `json:"out_dir,omitempty" jsonschema:"directory for frame-NNNN.png, change-NNNN.png, contact.png, capture.gif and manifest.json (default: a new temporary directory)"`
	Baseline   string   `json:"baseline,omitempty" jsonschema:"diff frame by frame against an earlier capture: its directory, or previous for the last capture this server made"`
	Return     string   `json:"return,omitempty" jsonschema:"pictures to return: contact (default, one labelled contact sheet), changes (the sheet plus up to 6 highlighted changed frames), gif, or none"`
	Tolerance  int      `json:"tolerance,omitempty" jsonschema:"ignore channel differences up to this much (0-255)"`
	Scale      float64  `json:"scale,omitempty" jsonschema:"scale each frame, e.g. 0.5 (default 1)"`
	Cursor     bool     `json:"cursor,omitempty" jsonschema:"draw the cursor"`
	cropIn
}

type diffIn struct {
	Before    string `json:"before" jsonschema:"a PNG file or a capture directory"`
	After     string `json:"after,omitempty" jsonschema:"a PNG file or a capture directory; omit to compare before with the screen now"`
	Out       string `json:"out,omitempty" jsonschema:"where to write the highlight PNG (files) or highlight frames (captures)"`
	Tolerance int    `json:"tolerance,omitempty" jsonschema:"ignore channel differences up to this much (0-255)"`
}

func (s *Server) registerCapture() {
	addTool(s, "capture", "Record the screen as frames at a set rate to check animation: returns a contact sheet (each frame labelled with its time and how much changed, changed areas outlined), per-frame diffs, and paths to every frame, a GIF and a manifest. Optionally press keys to start the animation, and diff against an earlier capture.", false, s.capture)
	addTool(s, "diff_images", "Compare two PNGs, two capture directories, or a PNG with the screen now: returns how many pixels changed, where, and a highlight image with changes in red.", true, s.diffImages)
}

func (s *Server) capture(ctx context.Context, in captureIn) (*mcp.CallToolResult, error) {
	t, err := s.current()
	if err != nil {
		return nil, err
	}
	if in.DurationMS > 30000 {
		return nil, errors.New("duration_ms is at most 30000")
	}
	if in.Tolerance < 0 || in.Tolerance > 255 {
		return nil, errors.New("tolerance is 0-255")
	}
	switch in.Return {
	case "", "contact", "changes", "gif", "none":
	default:
		return nil, fmt.Errorf("unknown return %q (contact, changes, gif or none)", in.Return)
	}
	var baseline *capture.Capture
	if in.Baseline != "" {
		dir := in.Baseline
		if dir == "previous" {
			s.mu.Lock()
			dir = s.lastCapture
			s.mu.Unlock()
			if dir == "" {
				return nil, errors.New("no previous capture to compare with")
			}
		}
		if baseline, err = capture.Load(dir); err != nil {
			return nil, fmt.Errorf("baseline: %w", err)
		}
	}
	dir := in.Out
	if dir == "" {
		if dir, err = os.MkdirTemp("", "agentterm-capture-"); err != nil {
			return nil, err
		}
	}
	src := t.CaptureSource(term.SnapshotOptions{Scale: in.Scale, Cursor: in.Cursor, Crop: in.cropIn.rect(t)})
	if len(in.Keys) > 0 {
		inner, pressed := src, false
		src = func(at time.Time) (image.Image, error) {
			img, err := inner(at)
			if err == nil && !pressed {
				pressed = true
				err = t.Keys(in.Keys...)
			}
			return img, err
		}
	}
	diff := capture.DiffOptions{Tolerance: uint8(in.Tolerance)}
	c, err := capture.Record(ctx, src, capture.Options{FPS: in.FPS, Duration: time.Duration(in.DurationMS) * time.Millisecond,
		MaxFrames: in.MaxFrames, Virtual: in.Virtual, Diff: diff})
	if err != nil {
		return nil, err
	}
	if err := c.Write(dir, capture.AllOutputs); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.lastCapture = dir
	s.mu.Unlock()
	text := c.Summary()
	if baseline != nil {
		r, err := capture.CompareRuns(baseline, c, diff, dir)
		if err != nil {
			return nil, err
		}
		text += "\nagainst " + baseline.Dir + ": " + r.Summary()
	}
	content := []mcp.Content{&mcp.TextContent{Text: text}}
	add := func(path, mime string) error {
		data, err := os.ReadFile(filepath.Join(dir, path))
		if err == nil {
			content = append(content, &mcp.ImageContent{Data: data, MIMEType: mime})
		}
		return err
	}
	switch in.Return {
	case "", "contact", "changes":
		if err := add(c.Contact, "image/png"); err != nil {
			return nil, err
		}
		if in.Return == "changes" {
			n := 0
			for _, f := range c.Frames {
				if f.Change != nil && n < 6 {
					n++
					if err := add(fmt.Sprintf("change-%04d.png", f.Index), "image/png"); err != nil {
						return nil, err
					}
				}
			}
		}
	case "gif":
		if err := add(c.GIF, "image/gif"); err != nil {
			return nil, err
		}
	}
	return &mcp.CallToolResult{Content: content}, nil
}

func (s *Server) diffImages(ctx context.Context, in diffIn) (*mcp.CallToolResult, error) {
	if in.Before == "" {
		return nil, errors.New("before is required")
	}
	if in.Tolerance < 0 || in.Tolerance > 255 {
		return nil, errors.New("tolerance is 0-255")
	}
	o := capture.DiffOptions{Tolerance: uint8(in.Tolerance)}
	if isDir(in.Before) {
		if in.After == "" || !isDir(in.After) {
			return nil, errors.New("a capture directory is compared with another capture directory")
		}
		before, err := capture.Load(in.Before)
		if err != nil {
			return nil, err
		}
		after, err := capture.Load(in.After)
		if err != nil {
			return nil, err
		}
		out := in.Out
		if out == "" {
			out = in.After
		}
		r, err := capture.CompareRuns(before, after, o, out)
		if err != nil {
			return nil, err
		}
		content := []mcp.Content{&mcp.TextContent{Text: r.Summary()}}
		if len(r.Details) > 0 {
			if data, err := os.ReadFile(r.Details[0].Highlight); err == nil {
				content = append(content, &mcp.ImageContent{Data: data, MIMEType: "image/png"})
			}
		}
		return &mcp.CallToolResult{Content: content}, nil
	}
	a, err := readImage(in.Before)
	if err != nil {
		return nil, err
	}
	var b image.Image
	if in.After != "" {
		if b, err = readImage(in.After); err != nil {
			return nil, err
		}
	} else {
		t, err := s.current()
		if err != nil {
			return nil, err
		}
		snap, err := t.Snapshot(term.SnapshotOptions{Image: true, NoPNG: true})
		if err != nil {
			return nil, err
		}
		b = snap.Img
	}
	d, mask := capture.Compare(a, b, o)
	return diffResult(d, capture.Highlight(b, mask, d), in.Out)
}

// diffResult reports a diff as JSON plus the highlight image, written to
// out when given.
func diffResult(d capture.Diff, highlight image.Image, out string) (*mcp.CallToolResult, error) {
	j, _ := json.Marshal(d)
	text := "no pixels changed"
	if d.Changed() {
		text = fmt.Sprintf("%.2f%% of pixels changed in %d region(s)", d.Percent, len(d.Regions))
	}
	content := []mcp.Content{&mcp.TextContent{Text: text + "\n" + string(j)}}
	if !d.Changed() {
		return &mcp.CallToolResult{Content: content}, nil
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, highlight); err != nil {
		return nil, err
	}
	if out != "" {
		if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
			return nil, err
		}
	}
	return &mcp.CallToolResult{Content: append(content, &mcp.ImageContent{Data: buf.Bytes(), MIMEType: "image/png"})}, nil
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func readImage(path string) (image.Image, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return img, nil
}
