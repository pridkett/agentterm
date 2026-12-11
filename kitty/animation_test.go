package kitty

import (
	"encoding/base64"
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	bbskitty "github.com/pridkett/bbs-common/kitty"
)

var (
	red   = color.NRGBA{255, 0, 0, 255}
	green = color.NRGBA{0, 255, 0, 255}
	blue  = color.NRGBA{0, 0, 255, 255}
)

// shownAt is the colour of pixel (x, y) of the first placement at time at.
func shownAt(r *rig, at time.Time, x, y int) color.NRGBA {
	r.s.SetClock(func() time.Time { return at })
	layers := r.s.Layers(false, image.Pt(10, 20))
	return color.NRGBAModel.Convert(layers[0].Img.At(x, y)).(color.NRGBA)
}

func TestFramesPlayOnTheStoreClock(t *testing.T) {
	r := newRig(20, 5)
	start := time.Unix(1000, 0)
	r.s.SetClock(func() time.Time { return start })
	r.write("\x1b_Ga=T,f=100,i=5,q=2;" + base64.StdEncoding.EncodeToString(pngData(t, testImage(4, 4, red))) + "\x1b\\")
	r.write(bbskitty.SetFrameGap(5, 1, 100))
	r.write(bbskitty.AddFrame(5, 100, pngData(t, testImage(4, 4, green))))
	r.write(bbskitty.AddFrame(5, 200, pngData(t, testImage(4, 4, blue))))
	r.write(bbskitty.AddFrame(5, -1, pngData(t, testImage(4, 4, color.White)))) // gapless sheet
	if got := shownAt(r, start, 0, 0); got != red {
		t.Fatalf("stopped image shows %v", got)
	}
	if r.s.Animating(false) {
		t.Fatal("a stopped image is not animating")
	}
	r.s.SetClock(func() time.Time { return start })
	r.write(bbskitty.Animate(5, bbskitty.AnimationLoop, 0))
	if !r.s.Animating(false) {
		t.Fatal("looping image not reported")
	}
	for _, c := range []struct {
		ms   int
		want color.NRGBA
	}{{0, red}, {99, red}, {100, green}, {250, blue}, {399, blue}, {400, red}, {400*1000 + 150, green}} {
		if got := shownAt(r, start.Add(time.Duration(c.ms)*time.Millisecond), 0, 0); got != c.want {
			t.Errorf("at %dms shows %v, want %v", c.ms, got, c.want)
		}
	}

	// Two plays, then hold the last frame.
	r.s.SetClock(func() time.Time { return start })
	r.write(bbskitty.Animate(5, bbskitty.AnimationStop, 0) + bbskitty.ShowFrame(5, 1) + bbskitty.Animate(5, bbskitty.AnimationLoop, 2))
	if got := shownAt(r, start.Add(799*time.Millisecond), 0, 0); got != blue {
		t.Fatalf("end of the second play shows %v", got)
	}
	if got := shownAt(r, start.Add(time.Hour), 0, 0); got != blue {
		t.Fatalf("finished animation shows %v, want the last frame", got)
	}
	if ev := r.s.Events(); ev[len(ev)-1].Result != "OK" || r.s.Errors() != 0 {
		t.Fatalf("events = %+v", ev)
	}
}

func TestFrameEditsAndCompositionRepaintTheImage(t *testing.T) {
	r := newRig(20, 5)
	r.write("\x1b_Ga=T,f=100,i=7,q=2;" + base64.StdEncoding.EncodeToString(pngData(t, testImage(8, 8, red))) + "\x1b\\")
	before := r.s.Layers(false, image.Pt(10, 20))[0].Img
	r.write(bbskitty.EditFrame(7, 1, image.Pt(2, 2), image.Pt(2, 2), pngData(t, testImage(2, 2, green))))
	now := time.Now()
	if got := shownAt(r, now, 2, 2); got != green {
		t.Fatalf("edited pixel = %v", got)
	}
	if got := shownAt(r, now, 0, 0); got != red {
		t.Fatalf("unedited pixel = %v", got)
	}
	if color.NRGBAModel.Convert(before.At(2, 2)).(color.NRGBA) != red {
		t.Fatal("an edit changed pixels a screenshot already held")
	}
	// A gapless sheet frame, then copy a sprite from it into the root frame.
	r.write(bbskitty.AddFrame(7, -1, pngData(t, testImage(8, 8, blue))))
	r.write(bbskitty.CopyFrame(7, 2, 1, image.Rect(0, 0, 3, 1), image.Pt(5, 7), false))
	if got := shownAt(r, now, 6, 7); got != blue {
		t.Fatalf("composed pixel = %v", got)
	}
	if got := shownAt(r, now, 4, 7); got != red {
		t.Fatalf("pixel left of the copy = %v", got)
	}
	r.write("\x1b_Ga=f,f=100,i=7,r=9,q=1;" + base64.StdEncoding.EncodeToString(pngData(t, testImage(1, 1, red))) + "\x1b\\")
	if got := r.replies(); !strings.Contains(got, "ENOENT:edited frame 9") {
		t.Fatalf("missing frame reply = %q", got)
	}
}

func TestProbeReportsFrameSupport(t *testing.T) {
	r := newRig(20, 5).write(bbskitty.Query(31))
	_ = r.replies()
	// The probe edits a 1x1 image's root frame and stops it; both must succeed.
	r.write("\x1b_Ga=T,f=24,s=1,v=1,i=40;AAAA\x1b\\")
	r.write("\x1b_Ga=f,i=40,r=1,x=0,y=0,s=1,v=1,f=24,X=1;AAAA\x1b\\\x1b_Ga=a,i=40,s=1\x1b\\")
	if got := r.replies(); strings.Contains(got, "EINVAL") || strings.Count(got, "OK") < 2 {
		t.Fatalf("probe replies = %q", got)
	}
}
