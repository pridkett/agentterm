package kitty

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pridkett/agentterm/vt"
	bbskitty "github.com/pridkett/bbs-common/kitty"
)

// rig is a terminal wired to a store, as the session wires them.
type rig struct {
	t     *vt.Terminal
	s     *Store
	reply bytes.Buffer
}

func newRig(cols, rows int) *rig {
	r := &rig{s: NewStore(Limits{})}
	r.t = vt.New(cols, rows, vt.Options{Reply: &r.reply, CellSize: image.Pt(10, 20), Hooks: vt.Hooks{
		APC:    func(data []byte) { r.s.APC(r.t, data) },
		Scroll: r.s.Scroll,
		Clear:  r.s.Clear,
	}})
	return r
}

func (r *rig) write(s string) *rig { r.t.WriteString(s); return r }

func (r *rig) replies() string { s := r.reply.String(); r.reply.Reset(); return s }

func testImage(w, h int, c color.Color) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, c)
		}
	}
	return img
}

func pngData(t *testing.T, img image.Image) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestProbeFromBBSCommon(t *testing.T) {
	r := newRig(80, 24).write(bbskitty.Query(31))
	if got := r.replies(); got != "\x1b_Gi=31;OK\x1b\\" {
		t.Fatalf("probe reply = %q", got)
	}
	if len(r.s.Images()) != 0 {
		t.Fatal("a query must not store the image")
	}
}

func TestChunkedPNGPlacementLikeTheGames(t *testing.T) {
	img := testImage(64, 64, color.NRGBA{200, 0, 0, 255})
	k, err := bbskitty.NewImage(img, 4242010, 8, 4)
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(80, 24).write(k.AtSize(3, 5, 6, 3))
	if got := r.replies(); got != "" {
		t.Fatalf("q=2 must stay quiet, got %q", got)
	}
	ps := r.s.Placements(false)
	if len(ps) != 1 {
		t.Fatalf("placements = %+v", ps)
	}
	p := ps[0]
	if p.ImageID != 4242010 || p.Cell != image.Pt(4, 2) || p.Cols != 6 || p.Rows != 3 {
		t.Fatalf("placement = %+v", p)
	}
	if c := r.t.Cursor(); c != (vt.Pos{X: 4, Y: 2}) {
		t.Fatalf("C=1 must not move the cursor: %v", c)
	}
	layers := r.s.Layers(false, r.t.CellSize())
	if len(layers) != 1 || layers[0].Size != image.Pt(60, 60) {
		t.Fatalf("layers = %+v", layers)
	}
	r.write(k.Delete())
	if len(r.s.Placements(false)) != 0 || len(r.s.Images()) != 0 || r.s.Bytes() != 0 {
		t.Fatalf("d=I left %d placements, %d images", len(r.s.Placements(false)), len(r.s.Images()))
	}
}

func TestRawFormatsAndCompression(t *testing.T) {
	rgb := base64.StdEncoding.EncodeToString([]byte{1, 2, 3, 4, 5, 6})
	r := newRig(20, 5).write("\x1b_Ga=t,f=24,s=2,v=1,i=1;" + rgb + "\x1b\\")
	if got := r.replies(); got != "\x1b_Gi=1;OK\x1b\\" {
		t.Fatalf("rgb reply = %q", got)
	}
	if c := color.NRGBAModel.Convert(r.s.images[imageKey{id: 1}].Img.At(1, 0)).(color.NRGBA); c != (color.NRGBA{4, 5, 6, 255}) {
		t.Fatalf("rgb pixel = %v", c)
	}
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	zw.Write([]byte{9, 8, 7, 128})
	zw.Close()
	r.write("\x1b_Ga=t,f=32,o=z,s=1,v=1,i=2;" + base64.StdEncoding.EncodeToString(z.Bytes()) + "\x1b\\")
	if got := r.replies(); got != "\x1b_Gi=2;OK\x1b\\" {
		t.Fatalf("rgba zlib reply = %q", got)
	}
	if c := r.s.images[imageKey{id: 2}].Img.At(0, 0).(color.NRGBA); c != (color.NRGBA{9, 8, 7, 128}) {
		t.Fatalf("rgba pixel = %v", c)
	}
	r.write("\x1b_Ga=t,f=32,s=4,v=4,i=3;AAAA\x1b\\")
	if got := r.replies(); !strings.HasPrefix(got, "\x1b_Gi=3;ENODATA:") {
		t.Fatalf("short data reply = %q", got)
	}
	r.write("\x1b_Ga=t,f=100,i=4;" + base64.StdEncoding.EncodeToString([]byte("not a png")) + "\x1b\\")
	if got := r.replies(); !strings.HasPrefix(got, "\x1b_Gi=4;EBADPNG:") {
		t.Fatalf("bad png reply = %q", got)
	}
	if r.s.Errors() != 2 {
		t.Fatalf("errors = %d", r.s.Errors())
	}
}

func TestPlacementMovesCursorAndScrolls(t *testing.T) {
	// A 25x45 image covers 3 columns and 3 rows of 10x20 cells.
	data := base64.StdEncoding.EncodeToString(pngData(t, testImage(25, 45, color.White)))
	r := newRig(20, 4).write("ab\x1b_Ga=T,f=100,i=7;" + data + "\x1b\\c")
	if got := r.t.Lines(); got[2] != "     c" {
		t.Fatalf("cursor after placement: %q", got)
	}
	// Three more line feeds from the bottom row scroll the image up.
	r.write("\r\n\r\n")
	p := r.s.Placements(false)[0]
	if p.Cell != image.Pt(2, -1) {
		t.Fatalf("placement after scroll = %v", p.Cell)
	}
	r.write("\r\n\r\n\r\n")
	if n := len(r.s.Placements(false)); n != 0 {
		t.Fatalf("scrolled-off placement kept: %d", n)
	}
	if len(r.s.Images()) != 1 {
		t.Fatal("scrolling a placement off must keep the image data")
	}
}

func TestPutByNumberAndPlacementIDs(t *testing.T) {
	data := base64.StdEncoding.EncodeToString(pngData(t, testImage(10, 20, color.Black)))
	r := newRig(20, 5).write("\x1b_Ga=t,f=100,I=13;" + data + "\x1b\\")
	reply := r.replies()
	var id uint32
	if _, err := fmt.Sscanf(reply, "\x1b_Gi=%d,I=13;OK", &id); err != nil || id == 0 {
		t.Fatalf("number reply = %q", reply)
	}
	r.write("\x1b[2;3H\x1b_Ga=p,I=13,p=5,C=1;\x1b\\\x1b[4;1H\x1b_Ga=p,I=13,p=5,C=1,z=-1;\x1b\\")
	ps := r.s.Placements(false)
	if len(ps) != 1 || ps[0].Cell != image.Pt(0, 3) || ps[0].Z != -1 || ps[0].ID != 5 {
		t.Fatalf("same p= must replace the placement: %+v", ps)
	}
	r.replies()
	r.write("\x1b_Ga=p,i=999,q=0;\x1b\\")
	if got := r.replies(); !strings.HasPrefix(got, "\x1b_Gi=999;ENOENT:") {
		t.Fatalf("missing image reply = %q", got)
	}
}

func TestDeleteModes(t *testing.T) {
	data := base64.StdEncoding.EncodeToString(pngData(t, testImage(20, 20, color.Black))) // 2x1 cells
	place := func(r *rig, id int, row, col, z int) {
		r.write(fmt.Sprintf("\x1b[%d;%dH\x1b_Ga=T,f=100,i=%d,C=1,q=2,z=%d;%s\x1b\\", row, col, id, z, data))
	}
	cases := []struct {
		cmd   string
		left  int // placements left of 3
		image bool
	}{
		{"\x1b_Ga=d,q=2;\x1b\\", 0, true},
		{"\x1b_Ga=d,d=i,i=1;\x1b\\", 2, true},
		{"\x1b_Ga=d,d=I,i=1;\x1b\\", 2, false},
		{"\x1b[1;2H\x1b_Ga=d,d=c;\x1b\\", 2, true},
		{"\x1b_Ga=d,d=p,x=6,y=2;\x1b\\", 2, true},
		{"\x1b_Ga=d,d=x,x=1;\x1b\\", 2, true},
		{"\x1b_Ga=d,d=y,y=3;\x1b\\", 2, true},
		{"\x1b_Ga=d,d=z,z=-2;\x1b\\", 2, true},
		{"\x1b_Ga=d,d=q,x=1,y=1,z=0;\x1b\\", 2, true},
		{"\x1b_Ga=d,d=R,x=2,y=3;\x1b\\", 1, true},
	}
	for _, c := range cases {
		r := newRig(20, 5)
		place(r, 1, 1, 1, 0)
		place(r, 2, 2, 5, 3)
		place(r, 3, 3, 9, -2)
		r.write(c.cmd)
		if got := len(r.s.Placements(false)); got != c.left {
			t.Errorf("%q left %d placements, want %d", c.cmd, got, c.left)
		}
		if _, ok := r.s.images[imageKey{id: 1}]; ok != c.image && strings.Contains(c.cmd, "i=1") {
			t.Errorf("%q image 1 kept = %v, want %v", c.cmd, ok, c.image)
		}
	}
}

func TestClearResetAndAltScreen(t *testing.T) {
	data := base64.StdEncoding.EncodeToString(pngData(t, testImage(10, 20, color.Black)))
	r := newRig(20, 5).write("\x1b_Ga=T,f=100,i=1,C=1,q=2;" + data + "\x1b\\")
	// Each screen has its own images, as in kitty and Ghostty: the main
	// screen's image cannot be placed on the alternate screen.
	r.write("\x1b[?1049h\x1b_Ga=p,i=1,C=1,q=2;\x1b\\")
	if len(r.s.Placements(true)) != 0 || r.s.Errors() != 1 {
		t.Fatal("the alternate screen placed the main screen's image")
	}
	r.write("\x1b_Ga=T,f=100,i=1,C=1,q=2;" + data + "\x1b\\")
	if len(r.s.Placements(true)) != 1 || len(r.s.Placements(false)) != 1 || len(r.s.Images()) != 2 {
		t.Fatal("each screen keeps its own images and placements")
	}
	r.write("\x1b[2J")
	if len(r.s.Placements(true)) != 0 || len(r.s.Placements(false)) != 1 || len(r.s.Images()) != 1 {
		t.Fatal("clearing the alt screen must free only its own images")
	}
	r.write("\x1b[?1049l\x1bc")
	if len(r.s.Placements(false)) != 0 || len(r.s.Images()) != 0 {
		t.Fatal("reset must free everything")
	}
}

// kitty and Ghostty free every image without a placement on a full clear,
// including one uploaded and not yet placed; erasing with ED 0 keeps it.
func TestFullClearFreesUnplacedImages(t *testing.T) {
	data := base64.StdEncoding.EncodeToString(pngData(t, testImage(10, 20, color.Black)))
	upload := "\x1b_Ga=t,f=100,i=7,q=2;" + data + "\x1b\\"
	place := "\x1b[1;1H\x1b_Ga=p,i=7,p=1,C=1,q=2;\x1b\\"

	r := newRig(20, 5).write(upload + "\x1b[2J" + place)
	if len(r.s.Placements(false)) != 0 || r.s.Errors() != 1 || !strings.HasPrefix(r.s.Events()[1].Result, "ENOENT") {
		t.Fatalf("upload, ED 2, place must fail: %+v", r.s.Events())
	}

	r = newRig(20, 5).write(upload + "\x1b[H\x1b[J" + place)
	if len(r.s.Placements(false)) != 1 || r.s.Errors() != 0 {
		t.Fatal("ED 0 must keep stored images")
	}
	// A placed image survives only while placed: ED 2 removes the placement
	// and then frees the image, so a later a=p fails too.
	r.write("\x1b[2J" + place)
	if len(r.s.Placements(false)) != 0 || len(r.s.Images()) != 0 || r.s.Errors() != 1 {
		t.Fatal("an image cleared with its placement must be freed")
	}

	// Deleting placements with a=d,d=a keeps images until a clear.
	r = newRig(20, 5).write(upload + place + "\x1b_Ga=d,d=a,q=2\x1b\\")
	if len(r.s.Images()) != 1 {
		t.Fatal("a=d,d=a must keep the image")
	}
	r.write("\x1b[2J")
	if len(r.s.Images()) != 0 {
		t.Fatal("ED 2 must free the now unplaced image")
	}
}

func TestSizingAndSourceRect(t *testing.T) {
	data := base64.StdEncoding.EncodeToString(pngData(t, testImage(40, 20, color.Black)))
	r := newRig(40, 10).write("\x1b_Ga=T,f=100,i=1,c=4,C=1,q=2;" + data + "\x1b\\")
	r.write("\x1b_Ga=p,i=1,r=2,C=1,q=2,X=3,Y=4;\x1b\\")
	r.write("\x1b_Ga=p,i=1,x=10,y=5,w=20,h=10,C=1,q=2;\x1b\\")
	l := r.s.Layers(false, r.t.CellSize())
	if l[0].Size != image.Pt(40, 20) || l[1].Size != image.Pt(80, 40) || l[1].Offset != image.Pt(3, 4) {
		t.Fatalf("sizes = %v %v offset %v", l[0].Size, l[1].Size, l[1].Offset)
	}
	if l[2].Src != image.Rect(10, 5, 30, 15) || l[2].Size != image.Pt(20, 10) {
		t.Fatalf("source rect = %v size %v", l[2].Src, l[2].Size)
	}
	if fp := r.s.Footprint(r.s.Placements(false)[1], r.t.CellSize()); fp != image.Rect(0, 0, 9, 3) {
		t.Fatalf("footprint with offset = %v", fp)
	}
}

func TestFileTransmission(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tty-graphics-protocol-1.png")
	if err := os.WriteFile(path, pngData(t, testImage(2, 2, color.White)), 0o600); err != nil {
		t.Fatal(err)
	}
	enc := base64.StdEncoding.EncodeToString([]byte(path))
	r := newRig(10, 3).write("\x1b_Ga=t,t=t,f=100,i=9;" + enc + "\x1b\\")
	if got := r.replies(); got != "\x1b_Gi=9;OK\x1b\\" {
		t.Fatalf("temp file reply = %q", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a tty-graphics-protocol temp file must be removed after reading")
	}
	r.write("\x1b_Ga=t,t=s,f=100,i=10;" + enc + "\x1b\\")
	if got := r.replies(); !strings.Contains(got, "EINVAL:shared memory") {
		t.Fatalf("shared memory reply = %q", got)
	}
}

func TestUnsupportedFeaturesAreErrorsAndLogged(t *testing.T) {
	data := base64.StdEncoding.EncodeToString(pngData(t, testImage(2, 2, color.White)))
	r := newRig(10, 3).write("\x1b_Ga=f,i=1;" + data + "\x1b\\\x1b_Ga=T,U=1,f=100,i=2;" + data + "\x1b\\")
	got := r.replies()
	if !strings.Contains(got, "i=1;EINVAL:animation") || !strings.Contains(got, "i=2;EINVAL:Unicode placeholders") {
		t.Fatalf("replies = %q", got)
	}
	ev := r.s.Events()
	if len(ev) != 2 || ev[0].Action != "f" || ev[1].Result == "OK" {
		t.Fatalf("events = %+v", ev)
	}
}

func TestMemoryLimitEvictsUnplacedImages(t *testing.T) {
	r := newRig(10, 3)
	r.s.limits.Bytes = 3 * 16 * 4 // three 4x4 images
	data := base64.StdEncoding.EncodeToString(pngData(t, testImage(4, 4, color.White)))
	r.write("\x1b_Ga=T,f=100,i=1,C=1,q=2;" + data + "\x1b\\")
	for id := 2; id <= 5; id++ {
		r.write(fmt.Sprintf("\x1b_Ga=t,f=100,i=%d,q=2;%s\x1b\\", id, data))
	}
	ids := []uint32{}
	for _, img := range r.s.Images() {
		ids = append(ids, img.ID)
	}
	if fmt.Sprint(ids) != "[1 4 5]" {
		t.Fatalf("kept %v, want the placed image and the newest", ids)
	}
}
