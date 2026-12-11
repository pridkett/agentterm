package capture

import (
	"fmt"
	"path/filepath"
)

// FrameDiff compares one frame of two captures.
type FrameDiff struct {
	Index     int    `json:"index"`
	AtMS      int64  `json:"at_ms"`
	Diff      Diff   `json:"diff"`
	Highlight string `json:"highlight,omitempty"`
}

// RunDiff compares two captures frame by frame, such as the same scripted
// run before and after a change.
type RunDiff struct {
	Before, After string      `json:"-"`
	Frames        int         `json:"frames_compared"`
	Differing     int         `json:"frames_differing"`
	FirstDiff     int         `json:"first_differing_frame"` // -1 when none
	MaxPercent    float64     `json:"max_percent"`
	CountChanged  bool        `json:"frame_count_changed,omitempty"`
	Details       []FrameDiff `json:"details,omitempty"` // differing frames only
}

// CompareRuns pairs the frames of two captures by index. When outDir is not
// empty, a highlight image of each differing frame is written there.
func CompareRuns(before, after *Capture, o DiffOptions, outDir string) (RunDiff, error) {
	r := RunDiff{FirstDiff: -1, CountChanged: len(before.Frames) != len(after.Frames)}
	r.Frames = min(len(before.Frames), len(after.Frames))
	for i := range r.Frames {
		d, mask := Compare(before.Frames[i].Image, after.Frames[i].Image, o)
		if !d.Changed() {
			continue
		}
		fd := FrameDiff{Index: i, AtMS: after.Frames[i].AtMS, Diff: d}
		if outDir != "" {
			fd.Highlight = filepath.Join(outDir, fmt.Sprintf("run-diff-%04d.png", i))
			if err := writePNG(fd.Highlight, Highlight(after.Frames[i].Image, mask, d)); err != nil {
				return r, err
			}
		}
		r.Details = append(r.Details, fd)
		r.Differing++
		r.MaxPercent = max(r.MaxPercent, d.Percent)
		if r.FirstDiff < 0 {
			r.FirstDiff = i
		}
	}
	return r, nil
}

// CompareFiles diffs two PNG files and, when out is not empty, writes the
// highlight image there.
func CompareFiles(before, after, out string, o DiffOptions) (Diff, error) {
	a, err := readPNG(before)
	if err != nil {
		return Diff{}, err
	}
	b, err := readPNG(after)
	if err != nil {
		return Diff{}, err
	}
	d, mask := Compare(a, b, o)
	if out != "" {
		if err := writePNG(out, Highlight(b, mask, d)); err != nil {
			return d, err
		}
	}
	return d, nil
}
