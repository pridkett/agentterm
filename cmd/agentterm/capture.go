package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"io"
	"os"
	"time"

	"github.com/pridkett/agentterm/capture"
	"github.com/pridkett/agentterm/record"
	"github.com/pridkett/agentterm/term"
)

// replayCapture plays a cast on a virtual clock and samples it at fps, so
// both the program's output and Kitty animations show as they were.
func replayCapture(p *record.Player, dir string, fps, from, to float64, stderr io.Writer) error {
	if fps <= 0 {
		fps = 10
	}
	if to < from {
		return fmt.Errorf("--at %.3f is before --from %.3f", to, from)
	}
	start := time.Unix(p.Header.Timestamp, 0)
	src := func(at time.Time) (image.Image, error) {
		if err := p.Until(at.Sub(start).Seconds()); err != nil {
			return nil, err
		}
		return p.T.CaptureSource(term.SnapshotOptions{})(at)
	}
	c, err := capture.Record(context.Background(), src, capture.Options{
		FPS: fps, Duration: time.Duration((to - from) * float64(time.Second)), Virtual: true,
		Start: start.Add(time.Duration(from * float64(time.Second))), MaxFrames: 2000,
	})
	if err != nil {
		return err
	}
	if err := c.Write(dir, capture.AllOutputs); err != nil {
		return err
	}
	fmt.Fprintln(stderr, c.Summary())
	return nil
}

func diffCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("out", "", "highlight PNG (for two PNGs) or directory for highlight frames (for two captures)")
	tol := fs.Int("tolerance", 0, "ignore channel differences up to this much (0-255)")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	// Accept flags before or after the two paths.
	var paths []string
	for {
		if err := fs.Parse(args); err != nil {
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		paths = append(paths, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(paths) != 2 || *tol < 0 || *tol > 255 {
		fmt.Fprintln(stderr, "agentterm diff: name BEFORE and AFTER (two PNGs or two capture directories); --tolerance is 0-255")
		return 2
	}
	o := capture.DiffOptions{Tolerance: uint8(*tol)}
	a, b := paths[0], paths[1]
	var result any
	var summary string
	changed := false
	if st, err := os.Stat(a); err == nil && st.IsDir() {
		before, err := capture.Load(a)
		if err != nil {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 1
		}
		after, err := capture.Load(b)
		if err != nil {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 1
		}
		if *out != "" {
			if err := os.MkdirAll(*out, 0o755); err != nil {
				fmt.Fprintln(stderr, "agentterm:", err)
				return 1
			}
		}
		r, err := capture.CompareRuns(before, after, o, *out)
		if err != nil {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 1
		}
		result, summary, changed = r, r.Summary(), r.Differing > 0 || r.CountChanged
	} else {
		d, err := capture.CompareFiles(a, b, *out, o)
		if err != nil {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 1
		}
		summary = "no pixels changed"
		if d.Changed() {
			summary = fmt.Sprintf("%.2f%% of pixels changed (%d) in %d region(s)", d.Percent, d.Pixels, len(d.Regions))
		}
		result, changed = d, d.Changed()
	}
	if *asJSON {
		j, _ := json.MarshalIndent(result, "", "  ")
		fmt.Fprintln(stdout, string(j))
	} else {
		fmt.Fprintln(stdout, summary)
	}
	if changed {
		return 1 // like diff(1): differences found
	}
	return 0
}
