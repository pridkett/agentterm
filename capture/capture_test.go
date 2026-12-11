package capture

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// moving is a 64×32 source with a 4×4 square that steps right every 100ms
// of the clock it is given, like terminal-side animation.
func moving(start time.Time) Source {
	return func(at time.Time) (image.Image, error) {
		img := image.NewRGBA(image.Rect(0, 0, 64, 32))
		draw.Draw(img, img.Bounds(), image.NewUniform(color.Black), image.Point{}, draw.Src)
		x := int(at.Sub(start)/(100*time.Millisecond)) * 8 % 60
		draw.Draw(img, image.Rect(x, 10, x+4, 14), image.NewUniform(color.White), image.Point{}, draw.Src)
		return img, nil
	}
}

func TestVirtualCaptureFindsEachStep(t *testing.T) {
	start := time.Unix(500, 0)
	c, err := Record(context.Background(), moving(start), Options{FPS: 20, Duration: time.Second, Virtual: true, Start: start, Diff: DiffOptions{Tile: 4}})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Frames) != 21 || c.Distinct != 11 || c.DurationMS != 1000 {
		t.Fatalf("frames %d distinct %d duration %d", len(c.Frames), c.Distinct, c.DurationMS)
	}
	if !c.Frames[1].Same || c.Frames[2].Change == nil {
		t.Fatal("20 fps over a 10 fps animation should alternate same and changed")
	}
	d := c.Frames[2].Change
	if len(d.Regions) != 2 || d.Pixels != 32 {
		t.Fatalf("a step moves two separate 4×4 squares: %+v", d)
	}
	if c.Changed == nil || c.Changed.Y != 10 || c.Changed.H != 4 {
		t.Fatalf("changed = %+v", c.Changed)
	}
}

func TestRealTimeCaptureHonoursTheRate(t *testing.T) {
	start := time.Now()
	c, err := Record(context.Background(), moving(start), Options{FPS: 25, Duration: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Frames) != 6 || c.Frames[5].AtMS < 190 {
		t.Fatalf("got %d frames ending at %dms", len(c.Frames), c.Frames[len(c.Frames)-1].AtMS)
	}
}

func TestWriteLoadAndCompareRuns(t *testing.T) {
	dir := t.TempDir()
	start := time.Unix(500, 0)
	o := Options{FPS: 10, Duration: 500 * time.Millisecond, Virtual: true, Start: start}
	before, err := Record(context.Background(), moving(start), o)
	if err != nil {
		t.Fatal(err)
	}
	if err := before.Write(filepath.Join(dir, "before"), AllOutputs); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"manifest.json", "contact.png", "capture.gif", "frame-0000.png", "change-0001.png"} {
		if _, err := os.Stat(filepath.Join(dir, "before", name)); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := Load(filepath.Join(dir, "before"))
	if err != nil {
		t.Fatal(err)
	}
	same, err := CompareRuns(before, loaded, DiffOptions{}, "")
	if err != nil || same.Differing != 0 || same.FirstDiff != -1 {
		t.Fatalf("a capture differs from its own files: %+v %v", same, err)
	}

	// The after run lags by 100ms from frame 0, so every frame differs.
	after, err := Record(context.Background(), moving(start.Add(100*time.Millisecond)), o)
	if err != nil {
		t.Fatal(err)
	}
	diff, err := CompareRuns(before, after, DiffOptions{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if diff.Differing != 6 || diff.FirstDiff != 0 || diff.Details[0].Highlight == "" {
		t.Fatalf("run diff = %+v", diff)
	}
}

func TestCompareToleranceAndSizes(t *testing.T) {
	a := image.NewRGBA(image.Rect(0, 0, 10, 10))
	b := image.NewRGBA(image.Rect(0, 0, 10, 10))
	b.SetRGBA(3, 3, color.RGBA{2, 0, 0, 0})
	if d, _ := Compare(a, b, DiffOptions{Tolerance: 2}); d.Changed() {
		t.Fatal("a difference within tolerance counted")
	}
	if d, _ := Compare(a, b, DiffOptions{}); d.Pixels != 1 || d.Bounds.X != 3 {
		t.Fatalf("one-pixel diff = %+v", d)
	}
	if d, _ := Compare(a, image.NewRGBA(image.Rect(0, 0, 10, 12)), DiffOptions{}); !d.SizeChanged || d.Pixels != 20 {
		t.Fatalf("size change = %+v", d)
	}
}
