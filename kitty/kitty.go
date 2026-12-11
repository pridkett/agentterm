// Package kitty implements the Kitty terminal graphics protocol for the vt
// emulator: it stores transmitted images, places them at the cursor, keeps
// placements attached to their lines as the screen scrolls, answers the
// program, and logs every command so tools can inspect what a program did.
//
// Supported: transmit (a=t), transmit and display (a=T), put (a=p), delete
// (a=d), query (a=q); formats 24, 32 and 100 (PNG) with optional zlib
// compression (o=z); chunked transfers (m=1); direct (t=d), file (t=f) and
// temporary file (t=t) transmission; placement ids, image numbers, pixel
// offsets, cell sizing (c, r), source rectangles, z-index and animation
// (a=f frames and edits, a=a playback, a=c composition; see animation.go).
// Shared memory, relative placements and Unicode placeholders are answered
// with an error so a program's use of them is visible.
//
// A Store is not safe for concurrent use; the session serializes access.
package kitty

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pridkett/agentterm/vt"
)

// Image is a stored image.
type Image struct {
	ID     uint32
	Alt    bool   // stored for the alternate screen; each screen has its own images
	Number uint32 // I= number given by the program, if any
	Img    image.Image
	Bytes  int // decoded size, counted against the memory limit
	added  uint64
	anim   *animation
}

// Frames returns how many frames the image has; 1 for a still image.
func (img Image) Frames() int {
	if img.anim == nil {
		return 1
	}
	return len(img.anim.frames)
}

// Placement is an image shown on a screen.
type Placement struct {
	ImageID uint32
	ID      uint32      // p= placement id; 0 when the program gave none
	Cell    image.Point // top-left cell; the row can go negative as it scrolls off
	Offset  image.Point // X, Y pixel offset inside the cell
	Cols    int         // c=; 0 means from the image size
	Rows    int         // r=
	Src     image.Rectangle
	Z       int32
	Alt     bool        // placed on the alternate screen
	Span    image.Point // columns and rows covered when placed
	seq     uint64
}

// Layer is a placement resolved for drawing. It has the same fields as
// render.Image, so it converts directly.
type Layer struct {
	Img    image.Image
	Src    image.Rectangle
	Cell   image.Point
	Offset image.Point
	Size   image.Point
	Z      int32
}

// Event records one graphics command and its outcome.
type Event struct {
	Time    time.Time
	Action  string // t, T, p, d, q, ...
	ImageID uint32
	Number  uint32
	PlaceID uint32
	Detail  string // e.g. "png 64x32", "delete i"
	Result  string // "OK" or the error, e.g. "ENOENT:..."
}

// Limits bound what a program may store.
type Limits struct {
	Bytes  int // decoded image bytes kept; oldest unplaced images go first (default 256 MiB)
	Events int // events kept in the log (default 1000)
	Pixels int // largest image in pixels (default 10000x10000)
}

// Store holds images and placements.
type Store struct {
	limits     Limits
	images     map[imageKey]*Image
	placements []*Placement
	nextID     uint32
	seq        uint64
	bytes      int
	pending    *transfer
	events     []Event
	errors     int
	now        func() time.Time
}

// imageKey names an image on one screen. Like kitty and Ghostty, agentterm
// keeps separate images for the main and alternate screens.
type imageKey struct {
	alt bool
	id  uint32
}

func keyOf(img *Image) imageKey { return imageKey{img.Alt, img.ID} }

// transfer is a chunked upload in progress.
type transfer struct {
	keys map[byte]string
	data strings.Builder
}

// NewStore returns an empty store.
func NewStore(l Limits) *Store {
	if l.Bytes <= 0 {
		l.Bytes = 256 << 20
	}
	if l.Events <= 0 {
		l.Events = 1000
	}
	if l.Pixels <= 0 {
		l.Pixels = 10000 * 10000
	}
	return &Store{limits: l, images: map[imageKey]*Image{}, nextID: 1 << 31}
}

// APC handles one APC string from the emulator. Strings that are not
// graphics commands are ignored.
func (s *Store) APC(t *vt.Terminal, data []byte) {
	if len(data) == 0 || data[0] != 'G' {
		return
	}
	control, payload, _ := strings.Cut(string(data[1:]), ";")
	keys := parseKeys(control)
	if s.pending != nil {
		// A continuation chunk carries only m= (and maybe q=); the first
		// chunk's keys apply to the whole transfer.
		s.pending.data.WriteString(payload)
		if q, ok := keys['q']; ok {
			s.pending.keys['q'] = q
		}
		if keys['m'] == "1" {
			return
		}
		keys, payload = s.pending.keys, s.pending.data.String()
		s.pending = nil
	} else if keys['m'] == "1" {
		s.pending = &transfer{keys: keys}
		s.pending.data.WriteString(payload)
		return
	}
	s.command(t, keys, payload)
}

// Scroll moves placements on rows [top, bottom) of a screen up by n rows.
func (s *Store) Scroll(alt bool, top, bottom, n int) {
	kept := s.placements[:0]
	for _, p := range s.placements {
		// A full-screen scroll also moves images already partly off the top.
		if p.Alt == alt && p.Cell.Y < bottom && (p.Cell.Y >= top || top == 0) {
			p.Cell.Y -= n
			if p.Cell.Y+max(p.Span.Y, 1) <= top || p.Cell.Y >= bottom {
				continue // scrolled out of its region
			}
		}
		kept = append(kept, p)
	}
	s.placements = kept
}

// Clear handles a full clear (ED 2 or ED 3, or entering a screen with
// clearing): it removes that screen's placements and frees its images that
// are left without one. A reset (both) frees everything.
func (s *Store) Clear(alt, both bool) {
	if both {
		s.placements = nil
		s.images = map[imageKey]*Image{}
		s.bytes = 0
		s.pending = nil
		return
	}
	s.dropPlacements(func(p *Placement) bool { return p.Alt == alt })
	// kitty and Ghostty then free every image of that screen left without a
	// placement, including one uploaded but not yet placed. xterm.js keeps
	// them, so a program that uploads, clears and then places works there
	// and fails in kitty and Ghostty; agentterm follows kitty and Ghostty.
	for k, img := range s.images {
		if k.alt == alt && !s.placed(k) {
			delete(s.images, k)
			s.bytes -= img.Bytes
		}
	}
}

// Layers returns the placements on a screen, resolved for drawing, in
// placement order.
func (s *Store) Layers(alt bool, cell image.Point) []Layer { return s.LayersAt(alt, cell, s.Clock()) }

// LayersAt is Layers with animated images shown as they are at time at.
func (s *Store) LayersAt(alt bool, cell image.Point, at time.Time) []Layer {
	var out []Layer
	for _, p := range s.placements {
		img := s.images[imageKey{p.Alt, p.ImageID}]
		if p.Alt != alt || img == nil {
			continue
		}
		src := p.source(img)
		out = append(out, Layer{Img: shown(img, at), Src: src, Cell: p.Cell, Offset: p.Offset, Size: p.size(src, cell), Z: p.Z})
	}
	return out
}

// Placements returns copies of the placements on a screen.
func (s *Store) Placements(alt bool) []Placement {
	var out []Placement
	for _, p := range s.placements {
		if p.Alt == alt {
			out = append(out, *p)
		}
	}
	return out
}

// Images returns the stored images, by id.
func (s *Store) Images() []Image {
	out := make([]Image, 0, len(s.images))
	for _, img := range s.images {
		out = append(out, *img)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Alt != out[j].Alt {
			return !out[i].Alt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Bytes returns the decoded image bytes stored.
func (s *Store) Bytes() int { return s.bytes }

// Events returns the command log, oldest first.
func (s *Store) Events() []Event { return append([]Event(nil), s.events...) }

// Errors returns how many commands failed.
func (s *Store) Errors() int { return s.errors }

// Footprint returns the cells a placement covers.
func (s *Store) Footprint(p Placement, cell image.Point) image.Rectangle {
	img := s.images[imageKey{p.Alt, p.ImageID}]
	if img == nil {
		return image.Rectangle{}
	}
	size := p.size(p.source(img), cell)
	cols := ceilDiv(p.Offset.X+size.X, cell.X)
	rows := ceilDiv(p.Offset.Y+size.Y, cell.Y)
	return image.Rect(p.Cell.X, p.Cell.Y, p.Cell.X+cols, p.Cell.Y+rows)
}

func (p *Placement) source(img *Image) image.Rectangle {
	b := img.Img.Bounds()
	if p.Src.Empty() {
		return b
	}
	r := p.Src.Add(b.Min).Intersect(b)
	if r.Empty() {
		return b
	}
	return r
}

// size is the drawn size in pixels: c and r scale to whole cells; with only
// one of them, the other keeps the aspect ratio.
func (p *Placement) size(src image.Rectangle, cell image.Point) image.Point {
	w, h := src.Dx(), src.Dy()
	switch {
	case p.Cols > 0 && p.Rows > 0:
		return image.Pt(p.Cols*cell.X, p.Rows*cell.Y)
	case p.Cols > 0:
		dw := p.Cols * cell.X
		return image.Pt(dw, max(dw*h/max(w, 1), 1))
	case p.Rows > 0:
		dh := p.Rows * cell.Y
		return image.Pt(max(dh*w/max(h, 1), 1), dh)
	}
	return image.Pt(w, h)
}

func parseKeys(control string) map[byte]string {
	keys := map[byte]string{}
	for _, kv := range strings.Split(control, ",") {
		k, v, ok := strings.Cut(kv, "=")
		if ok && len(k) == 1 {
			keys[k[0]] = v
		}
	}
	return keys
}

func num(keys map[byte]string, k byte) uint32 {
	v, err := strconv.ParseUint(keys[k], 10, 32)
	if err != nil {
		return 0
	}
	return uint32(v)
}

func signed(keys map[byte]string, k byte) int32 {
	v, err := strconv.ParseInt(keys[k], 10, 32)
	if err != nil {
		return 0
	}
	return int32(v)
}

// protocolError carries a Kitty error code such as ENOENT or EINVAL.
type protocolError struct{ code, msg string }

func (e protocolError) Error() string { return e.code + ":" + e.msg }

func fail(code, format string, args ...any) error {
	return protocolError{code, fmt.Sprintf(format, args...)}
}

func (s *Store) command(t *vt.Terminal, keys map[byte]string, payload string) {
	action := keys['a']
	if action == "" {
		action = "t"
	}
	ev := Event{Time: time.Now(), Action: action, ImageID: num(keys, 'i'), Number: num(keys, 'I'), PlaceID: num(keys, 'p')}
	var err error
	var img *Image
	switch action {
	case "t", "T":
		img, err = s.transmit(t.AltScreen(), keys, payload, &ev)
		if err == nil && action == "T" {
			err = s.place(t, img, keys)
		}
	case "q":
		var decoded image.Image
		decoded, err = s.decode(keys, payload)
		if err == nil {
			ev.Detail = fmt.Sprintf("query %dx%d", decoded.Bounds().Dx(), decoded.Bounds().Dy())
		}
	case "p":
		img, err = s.lookup(t.AltScreen(), keys)
		if err == nil {
			ev.ImageID = img.ID
			err = s.place(t, img, keys)
		}
	case "d":
		ev.Detail = "delete " + keys['d']
		err = s.delete(t, keys)
	case "f", "a", "c":
		img, err = s.lookup(t.AltScreen(), keys)
		if err == nil {
			switch action {
			case "f":
				err = s.loadFrame(img, keys, payload, &ev)
			case "a":
				err = s.control(img, keys, &ev)
			default:
				err = s.compose(img, keys, &ev)
			}
		}
	default:
		err = fail("EINVAL", "unknown action a=%s", action)
	}
	if img != nil {
		ev.ImageID, ev.Number = img.ID, img.Number
	}
	ev.Result = "OK"
	if err != nil {
		s.errors++
		ev.Result = err.Error()
		var pe protocolError
		if !errors.As(err, &pe) {
			ev.Result = "EINVAL:" + err.Error()
		}
	}
	s.log(ev)
	if action != "d" {
		s.respond(t, keys, ev, err)
	}
}

// respond answers unless the program asked for quiet (q=1 hides OK, q=2 hides
// everything) or gave no id to match the answer against.
func (s *Store) respond(t *vt.Terminal, keys map[byte]string, ev Event, err error) {
	quiet := keys['q']
	if quiet == "2" || err == nil && quiet == "1" {
		return
	}
	if keys['i'] == "" && keys['I'] == "" {
		return
	}
	var b strings.Builder
	b.WriteString("\x1b_G")
	if keys['i'] != "" || ev.ImageID != 0 && keys['I'] != "" {
		fmt.Fprintf(&b, "i=%d", ev.ImageID)
	}
	if keys['I'] != "" {
		if b.Len() > 3 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "I=%d", ev.Number)
	}
	if ev.PlaceID != 0 {
		fmt.Fprintf(&b, ",p=%d", ev.PlaceID)
	}
	b.WriteByte(';')
	b.WriteString(ev.Result)
	b.WriteString("\x1b\\")
	t.Reply(b.String())
}

func (s *Store) log(ev Event) {
	s.events = append(s.events, ev)
	if over := len(s.events) - s.limits.Events; over > 0 {
		s.events = append(s.events[:0], s.events[over:]...)
	}
}

func (s *Store) transmit(alt bool, keys map[byte]string, payload string, ev *Event) (*Image, error) {
	decoded, err := s.decode(keys, payload)
	if err != nil {
		return nil, err
	}
	id, number := num(keys, 'i'), num(keys, 'I')
	if id != 0 && number != 0 {
		return nil, fail("EINVAL", "i and I cannot both be given")
	}
	if id == 0 {
		s.nextID++
		id = s.nextID
	}
	if old := s.images[imageKey{alt, id}]; old != nil {
		s.bytes -= old.Bytes
		s.dropPlacements(func(p *Placement) bool { return p.Alt == alt && p.ImageID == id })
	}
	b := decoded.Bounds()
	s.seq++
	img := &Image{ID: id, Alt: alt, Number: number, Img: decoded, Bytes: b.Dx() * b.Dy() * 4, added: s.seq}
	s.images[keyOf(img)] = img
	s.bytes += img.Bytes
	s.evict()
	ev.Detail = fmt.Sprintf("%s %dx%d", formatName(keys['f']), b.Dx(), b.Dy())
	return img, nil
}

// evict frees the oldest images without placements until under the limit.
func (s *Store) evict() {
	for s.bytes > s.limits.Bytes {
		var oldest *Image
		for _, img := range s.images {
			if !s.placed(keyOf(img)) && (oldest == nil || img.added < oldest.added) {
				oldest = img
			}
		}
		if oldest == nil {
			return
		}
		delete(s.images, keyOf(oldest))
		s.bytes -= oldest.Bytes
	}
}

func (s *Store) placed(k imageKey) bool {
	for _, p := range s.placements {
		if p.Alt == k.alt && p.ImageID == k.id {
			return true
		}
	}
	return false
}

func formatName(f string) string {
	switch f {
	case "24":
		return "rgb"
	case "100":
		return "png"
	}
	return "rgba"
}

// decode turns a payload into an image according to t=, f=, o=, s=, v=.
func (s *Store) decode(keys map[byte]string, payload string) (image.Image, error) {
	raw, err := decodeBase64(payload)
	if err != nil {
		return nil, fail("EINVAL", "payload is not base64: %v", err)
	}
	switch medium := keys['t']; medium {
	case "", "d":
	case "f", "t":
		raw, err = readFile(string(raw), keys, medium == "t")
		if err != nil {
			return nil, err
		}
	case "s":
		return nil, fail("EINVAL", "shared memory transmission (t=s) is not supported by agentterm")
	default:
		return nil, fail("EINVAL", "unknown transmission medium t=%s", medium)
	}
	if keys['o'] == "z" {
		zr, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fail("EINVAL", "zlib: %v", err)
		}
		raw, err = io.ReadAll(io.LimitReader(zr, int64(s.limits.Pixels)*4+1))
		if err != nil {
			return nil, fail("EINVAL", "zlib: %v", err)
		}
	}
	format := keys['f']
	if format == "" {
		format = "32"
	}
	switch format {
	case "100":
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			return nil, fail("EBADPNG", "%v", err)
		}
		if cfg.Width*cfg.Height > s.limits.Pixels {
			return nil, fail("EFBIG", "image is %dx%d", cfg.Width, cfg.Height)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, fail("EBADPNG", "%v", err)
		}
		return img, nil
	case "24", "32":
		w, h := int(num(keys, 's')), int(num(keys, 'v'))
		if w <= 0 || h <= 0 {
			return nil, fail("EINVAL", "s and v (width and height) are required for f=%s", format)
		}
		if w*h > s.limits.Pixels {
			return nil, fail("EFBIG", "image is %dx%d", w, h)
		}
		depth := 4
		if format == "24" {
			depth = 3
		}
		if len(raw) < w*h*depth {
			return nil, fail("ENODATA", "need %d bytes for %dx%d, got %d", w*h*depth, w, h, len(raw))
		}
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for i := range w * h {
			px := raw[i*depth:]
			a := uint8(255)
			if depth == 4 {
				a = px[3]
			}
			img.SetNRGBA(i%w, i/w, color.NRGBA{px[0], px[1], px[2], a})
		}
		return img, nil
	}
	return nil, fail("EINVAL", "unknown format f=%s", format)
}

func decodeBase64(s string) ([]byte, error) {
	s = strings.TrimRight(s, "=")
	return base64.RawStdEncoding.DecodeString(s)
}

// readFile reads a file the program named (t=f), honoring S= size and O=
// offset. A temporary file (t=t) is removed afterwards when its name marks it
// as one, as kitty does.
func readFile(path string, keys map[byte]string, temporary bool) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fail("EBADF", "%v", err)
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, fail("EBADF", "%s is not a regular file", path)
	}
	if off := int64(num(keys, 'O')); off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return nil, fail("EBADF", "%v", err)
		}
	}
	var r io.Reader = f
	if size := int64(num(keys, 'S')); size > 0 {
		r = io.LimitReader(f, size)
	}
	data, err := io.ReadAll(io.LimitReader(r, 1<<30))
	if err != nil {
		return nil, fail("EBADF", "%v", err)
	}
	if temporary && strings.Contains(filepath.Base(path), "tty-graphics-protocol") {
		_ = os.Remove(path)
	}
	return data, nil
}

func (s *Store) lookup(alt bool, keys map[byte]string) (*Image, error) {
	if id := num(keys, 'i'); id != 0 {
		if img := s.images[imageKey{alt, id}]; img != nil {
			return img, nil
		}
		return nil, fail("ENOENT", "no image with id %d", id)
	}
	if n := num(keys, 'I'); n != 0 {
		var newest *Image
		for _, img := range s.images {
			if img.Alt == alt && img.Number == n && (newest == nil || img.added > newest.added) {
				newest = img
			}
		}
		if newest != nil {
			return newest, nil
		}
		return nil, fail("ENOENT", "no image with number %d", n)
	}
	return nil, fail("EINVAL", "a=p needs i or I")
}

// place shows an image at the cursor and, unless C=1, moves the cursor past
// it the way kitty does: right by its columns, down to its last row.
func (s *Store) place(t *vt.Terminal, img *Image, keys map[byte]string) error {
	if keys['U'] == "1" {
		return fail("EINVAL", "Unicode placeholders (U=1) are not supported by agentterm")
	}
	if keys['P'] != "" || keys['Q'] != "" {
		return fail("EINVAL", "relative placements (P, Q) are not supported by agentterm")
	}
	cur := t.Cursor()
	cell := t.CellSize()
	p := &Placement{
		ImageID: img.ID, ID: num(keys, 'p'),
		Cell:   image.Pt(cur.X, cur.Y),
		Offset: image.Pt(int(num(keys, 'X'))%cell.X, int(num(keys, 'Y'))%cell.Y),
		Cols:   int(num(keys, 'c')), Rows: int(num(keys, 'r')),
		Src: image.Rect(int(num(keys, 'x')), int(num(keys, 'y')), int(num(keys, 'x'))+int(num(keys, 'w')), int(num(keys, 'y'))+int(num(keys, 'h'))),
		Z:   signed(keys, 'z'), Alt: t.AltScreen(),
	}
	if num(keys, 'w') == 0 || num(keys, 'h') == 0 {
		b := img.Img.Bounds()
		x, y := int(num(keys, 'x')), int(num(keys, 'y'))
		w, h := int(num(keys, 'w')), int(num(keys, 'h'))
		if w == 0 {
			w = b.Dx() - x
		}
		if h == 0 {
			h = b.Dy() - y
		}
		p.Src = image.Rect(x, y, x+w, y+h)
		if x == 0 && y == 0 && w == b.Dx() && h == b.Dy() {
			p.Src = image.Rectangle{}
		}
	}
	if p.ID != 0 {
		s.dropPlacements(func(q *Placement) bool { return q.ImageID == img.ID && q.ID == p.ID })
	}
	s.seq++
	p.seq = s.seq
	fp := s.Footprint(*p, cell)
	p.Span = fp.Size()
	s.placements = append(s.placements, p)
	if keys['C'] != "1" {
		for range fp.Dy() - 1 {
			t.LineFeed()
		}
		t.MoveCursor(cur.X+fp.Dx(), t.Cursor().Y)
	}
	return nil
}

func (s *Store) dropPlacements(match func(*Placement) bool) {
	kept := s.placements[:0]
	for _, p := range s.placements {
		if !match(p) {
			kept = append(kept, p)
		}
	}
	s.placements = kept
}

// delete handles a=d. Lowercase modes remove placements; uppercase modes also
// free the images left without placements.
func (s *Store) delete(t *vt.Terminal, keys map[byte]string) error {
	mode := keys['d']
	if mode == "" {
		mode = "a"
	}
	free := strings.ToUpper(mode) == mode
	alt := t.AltScreen()
	cell := t.CellSize()
	x, y := int(num(keys, 'x'))-1, int(num(keys, 'y'))-1
	z := signed(keys, 'z')
	covers := func(p *Placement, cx, cy int) bool {
		return image.Pt(cx, cy).In(s.Footprint(*p, cell))
	}
	var match func(*Placement) bool
	var images []uint32
	switch strings.ToLower(mode) {
	case "a":
		match = func(p *Placement) bool { return p.Alt == alt }
	case "i":
		id, pid := num(keys, 'i'), num(keys, 'p')
		match = func(p *Placement) bool { return p.Alt == alt && p.ImageID == id && (pid == 0 || p.ID == pid) }
		if pid == 0 {
			images = append(images, id)
		}
	case "n":
		img, err := s.lookup(alt, map[byte]string{'I': keys['I']})
		if err != nil {
			return nil // nothing to delete is not an error
		}
		pid := num(keys, 'p')
		match = func(p *Placement) bool { return p.Alt == alt && p.ImageID == img.ID && (pid == 0 || p.ID == pid) }
		if pid == 0 {
			images = append(images, img.ID)
		}
	case "c":
		cur := t.Cursor()
		match = func(p *Placement) bool { return p.Alt == alt && covers(p, cur.X, cur.Y) }
	case "p":
		match = func(p *Placement) bool { return p.Alt == alt && covers(p, x, y) }
	case "q":
		match = func(p *Placement) bool { return p.Alt == alt && covers(p, x, y) && p.Z == z }
	case "x":
		match = func(p *Placement) bool {
			fp := s.Footprint(*p, cell)
			return p.Alt == alt && x >= fp.Min.X && x < fp.Max.X
		}
	case "y":
		match = func(p *Placement) bool {
			fp := s.Footprint(*p, cell)
			return p.Alt == alt && y >= fp.Min.Y && y < fp.Max.Y
		}
	case "z":
		match = func(p *Placement) bool { return p.Alt == alt && p.Z == z }
	case "r":
		lo, hi := num(keys, 'x'), num(keys, 'y')
		match = func(p *Placement) bool { return p.Alt == alt && p.ImageID >= lo && p.ImageID <= hi }
		for k := range s.images {
			if k.alt == alt && k.id >= lo && k.id <= hi {
				images = append(images, k.id)
			}
		}
	case "f":
		return nil // animation frames: nothing stored
	default:
		return fail("EINVAL", "unknown delete mode d=%s", mode)
	}
	for _, p := range s.placements {
		if match(p) {
			images = append(images, p.ImageID)
		}
	}
	s.dropPlacements(match)
	if free {
		for _, id := range images {
			k := imageKey{alt, id}
			if img := s.images[k]; img != nil && !s.placed(k) {
				delete(s.images, k)
				s.bytes -= img.Bytes
			}
		}
	}
	return nil
}

func ceilDiv(a, b int) int {
	if b <= 0 {
		return 0
	}
	return (a + b - 1) / b
}
