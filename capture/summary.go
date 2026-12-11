package capture

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Summary describes a capture in a few lines: its timing, how much moved,
// the frames that changed (at most 30) and where its files are.
func (c *Capture) Summary() string {
	var b strings.Builder
	mode := "real time"
	if c.Virtual {
		mode = "virtual clock"
	}
	fmt.Fprintf(&b, "%d frames over %dms at %g fps (%s), %d distinct, %dx%d px", len(c.Frames), c.DurationMS, c.FPS, mode, c.Distinct, c.Width, c.Height)
	if c.Changed != nil {
		fmt.Fprintf(&b, "; changes within x=%d y=%d %dx%d", c.Changed.X, c.Changed.Y, c.Changed.W, c.Changed.H)
	}
	if c.Note != "" {
		fmt.Fprintf(&b, "\nnote: %s", c.Note)
	}
	shown := 0
	for _, f := range c.Frames {
		if f.Change == nil {
			continue
		}
		if shown == 30 {
			fmt.Fprintf(&b, "\n… %d more changed frames in manifest.json", c.Distinct-1-shown)
			break
		}
		shown++
		d := f.Change
		fmt.Fprintf(&b, "\n#%d at %dms: %.2f%% (%d px)", f.Index, f.AtMS, d.Percent, d.Pixels)
		for i, r := range d.Regions {
			if i == 4 {
				fmt.Fprintf(&b, " +%d more", len(d.Regions)-4)
				break
			}
			fmt.Fprintf(&b, " [%d,%d %dx%d]", r.X, r.Y, r.W, r.H)
		}
	}
	if c.Dir != "" {
		fmt.Fprintf(&b, "\nfiles: %s (manifest.json", c.Dir)
		if c.Contact != "" {
			b.WriteString(", " + c.Contact)
		}
		if c.GIF != "" {
			b.WriteString(", " + c.GIF)
		}
		b.WriteString(", frame-NNNN.png, change-NNNN.png)")
	}
	return b.String()
}

// Summary describes a run comparison.
func (r RunDiff) Summary() string {
	var b strings.Builder
	if r.Differing == 0 {
		fmt.Fprintf(&b, "all %d compared frames match", r.Frames)
	} else {
		fmt.Fprintf(&b, "%d of %d frames differ, first at #%d, at most %.2f%%", r.Differing, r.Frames, r.FirstDiff, r.MaxPercent)
	}
	if r.CountChanged {
		b.WriteString("; the captures have different frame counts")
	}
	for i, d := range r.Details {
		if i == 10 {
			fmt.Fprintf(&b, "\n… %d more", len(r.Details)-10)
			break
		}
		fmt.Fprintf(&b, "\n#%d at %dms: %.2f%%", d.Index, d.AtMS, d.Diff.Percent)
		if d.Diff.Bounds != nil {
			fmt.Fprintf(&b, " within x=%d y=%d %dx%d", d.Diff.Bounds.X, d.Diff.Bounds.Y, d.Diff.Bounds.W, d.Diff.Bounds.H)
		}
		if d.Highlight != "" {
			fmt.Fprintf(&b, " → %s", filepath.Base(d.Highlight))
		}
	}
	return b.String()
}
