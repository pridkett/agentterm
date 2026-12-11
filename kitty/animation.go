package kitty

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"time"
)

// Animation follows the Kitty protocol's frame commands: a=f loads or edits
// a frame, a=a controls playback and a=c composes one frame from another.
// Frame 1 is the image itself. Playback is computed from the store's clock
// when a screen is drawn, so a capture taken at a given time shows the frame
// a person would see then, and a replay with a virtual clock is exact.

// defaultGap is the delay of a frame loaded without z=, as in kitty.
const defaultGap = 40

// frame is one stored frame. A negative gap is a gapless frame that
// playback skips, such as a sprite sheet kept beside the image.
type frame struct {
	img *image.NRGBA
	gap int
}

// animation is an image's frames and playback state.
type animation struct {
	frames  []frame // frames[0] is the root frame, the image itself
	current int     // zero-based frame shown when stopped, or where play started
	state   int     // 1 stopped, 2 loading, 3 looping
	loops   int     // v= as given: 0 or 1 loops forever, n plays n-1 times
	started time.Time
}

// Clock returns the time used for playback. A replay sets it to the
// recording's time; by default it is the wall clock.
func (s *Store) Clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// SetClock replaces the playback clock; nil restores the wall clock.
func (s *Store) SetClock(now func() time.Time) { s.now = now }

// Animating reports whether any image on a screen is playing frames, so a
// capture knows the screen can change without output.
func (s *Store) Animating(alt bool) bool {
	for _, p := range s.placements {
		if img := s.images[imageKey{p.Alt, p.ImageID}]; p.Alt == alt && img != nil && img.anim != nil && img.anim.playing() {
			return true
		}
	}
	return false
}

func (a *animation) playing() bool { return (a.state == 2 || a.state == 3) && a.playable() > 1 }

func (a *animation) playable() int {
	n := 0
	for _, f := range a.frames {
		if f.gap >= 0 {
			n++
		}
	}
	return n
}

// frameAt returns the zero-based frame shown at now.
func (a *animation) frameAt(now time.Time) int {
	if !a.playing() {
		return a.current
	}
	elapsed := now.Sub(a.started).Milliseconds()
	if elapsed < 0 {
		return a.current
	}
	limit := a.loops - 1 // plays allowed; 0 or less plays forever
	i, plays := a.current, 1
	for {
		gap := int64(max(a.frames[i].gap, 1))
		if elapsed < gap {
			return i
		}
		elapsed -= gap
		next := a.next(i)
		if next <= i { // a play ended on the last frame
			if a.state == 2 || (limit > 0 && plays >= limit) {
				return i // hold the last frame
			}
			plays++
			// Skip whole plays at once; the next one starts at next.
			cycle := a.cycle()
			if limit <= 0 {
				elapsed %= cycle
			} else if skip := min(elapsed/cycle, int64(limit-plays)); skip > 0 {
				elapsed -= skip * cycle
				plays += int(skip)
			}
		}
		i = next
	}
}

func (a *animation) next(i int) int {
	for j := 1; j <= len(a.frames); j++ {
		k := (i + j) % len(a.frames)
		if a.frames[k].gap >= 0 {
			return k
		}
	}
	return i
}

func (a *animation) last() int {
	for i := len(a.frames) - 1; i >= 0; i-- {
		if a.frames[i].gap >= 0 {
			return i
		}
	}
	return 0
}

// cycle is the length of one full play, in milliseconds.
func (a *animation) cycle() int64 {
	var total int64
	for _, f := range a.frames {
		if f.gap >= 0 {
			total += int64(max(f.gap, 1))
		}
	}
	return total
}

// shown returns the image a placement of img draws at time at.
func shown(img *Image, at time.Time) image.Image {
	if img.anim == nil {
		return img.Img
	}
	return img.anim.frames[img.anim.frameAt(at)].img
}

// animate gives img a frame list, starting from its own pixels.
func (img *Image) animate() *animation {
	if img.anim == nil {
		img.anim = &animation{frames: []frame{{img: toNRGBA(img.Img), gap: defaultGap}}, state: 1}
		img.Img = img.anim.frames[0].img
	}
	return img.anim
}

func toNRGBA(src image.Image) *image.NRGBA {
	b := src.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), src, b.Min, draw.Src)
	return out
}

// frameIndex converts a one-based frame key to an index; 0 means absent.
func frameIndex(a *animation, n uint32, what string) (int, error) {
	if int(n) > len(a.frames) {
		return 0, fail("ENOENT", "%s frame %d does not exist (the image has %d)", what, n, len(a.frames))
	}
	return int(n) - 1, nil
}

// loadFrame handles a=f: new frames are appended, r= edits a frame in place.
// Frames are copied on write, because a screenshot may still be drawing the
// previous pixels.
func (s *Store) loadFrame(img *Image, keys map[byte]string, payload string, ev *Event) error {
	data, err := s.decode(keys, payload)
	if err != nil {
		return err
	}
	a := img.animate()
	size := a.frames[0].img.Bounds()
	at := image.Pt(int(num(keys, 'x')), int(num(keys, 'y')))
	op := draw.Over
	if keys['X'] == "1" {
		op = draw.Src
	}
	if r := num(keys, 'r'); r != 0 {
		i, err := frameIndex(a, r, "edited")
		if err != nil {
			return err
		}
		next := toNRGBA(a.frames[i].img)
		draw.Draw(next, data.Bounds().Sub(data.Bounds().Min).Add(at), data, data.Bounds().Min, op)
		a.frames[i].img = next
		if gap, ok := keys['z']; ok && gap != "" {
			a.frames[i].gap = int(signed(keys, 'z'))
		}
		if i == 0 {
			img.Img = next
		}
		ev.Detail = fmt.Sprintf("edit frame %d at %d,%d %dx%d", r, at.X, at.Y, data.Bounds().Dx(), data.Bounds().Dy())
		return nil
	}
	next := image.NewNRGBA(size)
	if c := num(keys, 'c'); c != 0 {
		i, err := frameIndex(a, c, "base")
		if err != nil {
			return err
		}
		copy(next.Pix, a.frames[i].img.Pix)
	} else if bg := num(keys, 'Y'); bg != 0 {
		draw.Draw(next, size, image.NewUniform(color.NRGBA{uint8(bg >> 24), uint8(bg >> 16), uint8(bg >> 8), uint8(bg)}), image.Point{}, draw.Src)
	}
	draw.Draw(next, data.Bounds().Sub(data.Bounds().Min).Add(at), data, data.Bounds().Min, op)
	gap := defaultGap
	if keys['z'] != "" {
		gap = int(signed(keys, 'z'))
	}
	a.frames = append(a.frames, frame{img: next, gap: gap})
	s.bytes += len(next.Pix)
	img.Bytes += len(next.Pix)
	s.evict()
	ev.Detail = fmt.Sprintf("frame %d gap %dms", len(a.frames), gap)
	return nil
}

// control handles a=a: s= playback state, c= current frame, r= with z= a
// frame's gap, v= the loop count.
func (s *Store) control(img *Image, keys map[byte]string, ev *Event) error {
	a := img.animate()
	now := s.Clock()
	if r := num(keys, 'r'); r != 0 && keys['z'] != "" {
		i, err := frameIndex(a, r, "timed")
		if err != nil {
			return err
		}
		a.current, a.started = a.frameAt(now), now
		a.frames[i].gap = int(signed(keys, 'z'))
	}
	if c := num(keys, 'c'); c != 0 {
		i, err := frameIndex(a, c, "current")
		if err != nil {
			return err
		}
		a.current, a.started = i, now
	}
	if v := keys['v']; v != "" {
		a.loops = int(num(keys, 'v'))
	}
	if st := num(keys, 's'); st != 0 {
		if st > 3 {
			return fail("EINVAL", "unknown animation state s=%d", st)
		}
		a.current = a.frameAt(now)
		if int(st) != a.state {
			a.state, a.started = int(st), now
		}
	}
	ev.Detail = fmt.Sprintf("animation state %d frame %d of %d", a.state, a.frameAt(now)+1, len(a.frames))
	return nil
}

// compose handles a=c: copy a w×h rectangle at X,Y of frame r onto x,y of
// frame c, blending unless C=1.
func (s *Store) compose(img *Image, keys map[byte]string, ev *Event) error {
	a := img.animate()
	src, err := frameIndex(a, max(num(keys, 'r'), 1), "source")
	if err != nil {
		return err
	}
	dst, err := frameIndex(a, max(num(keys, 'c'), 1), "destination")
	if err != nil {
		return err
	}
	from := a.frames[src].img.Bounds()
	origin := image.Pt(int(num(keys, 'X')), int(num(keys, 'Y')))
	if w, h := int(num(keys, 'w')), int(num(keys, 'h')); w > 0 && h > 0 {
		from = image.Rectangle{Min: origin, Max: origin.Add(image.Pt(w, h))}
	} else {
		from.Min = origin
	}
	if !from.In(a.frames[src].img.Bounds()) {
		return fail("EINVAL", "source rectangle %v is outside the frame", from)
	}
	op := draw.Over
	if keys['C'] == "1" {
		op = draw.Src
	}
	to := image.Pt(int(num(keys, 'x')), int(num(keys, 'y')))
	next := toNRGBA(a.frames[dst].img)
	draw.Draw(next, from.Sub(from.Min).Add(to), a.frames[src].img, from.Min, op)
	a.frames[dst].img = next
	if dst == 0 {
		img.Img = next
	}
	ev.Detail = fmt.Sprintf("compose frame %d %v onto frame %d at %d,%d", src+1, from, dst+1, to.X, to.Y)
	return nil
}
