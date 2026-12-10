package record

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/pridkett/agentterm/term"
)

func TestRecorderKeepsRunesWhole(t *testing.T) {
	var b bytes.Buffer
	r, err := New(&b, Header{Width: 10, Height: 2, AgentTerm: &Extra{CellWidth: 8, CellHeight: 16}})
	if err != nil {
		t.Fatal(err)
	}
	zoe := []byte("Zoë 日")
	r.Write(zoe[:3]) // "Zo" and half of ë
	r.Write(zoe[3:6])
	r.Write(zoe[6:])
	r.Write([]byte{0xff, 'x'})
	r.Input([]byte("q\r"))
	r.Resize(20, 4, image.Pt(9, 18))
	r.Mark("bug here")
	r.Close()
	h, ev, err := Read(&b)
	if err != nil {
		t.Fatal(err)
	}
	if h.Version != 2 || h.Width != 10 || h.AgentTerm.CellHeight != 16 {
		t.Fatalf("header %+v", h)
	}
	var out strings.Builder
	var codes []string
	for _, e := range ev {
		codes = append(codes, e.Code)
		if e.Code == "o" {
			out.WriteString(e.Data)
		}
	}
	if out.String() != "Zoë 日�x" {
		t.Fatalf("output %q", out.String())
	}
	if got := strings.Join(codes, ""); got != "ooooirmm" {
		t.Fatalf("codes %s", got)
	}
	if c, r, ok := Size(ev[5]); !ok || c != 20 || r != 4 {
		t.Fatal("size event")
	}
	if p, ok := CellSize(ev[6]); !ok || p != image.Pt(9, 18) {
		t.Fatal("cell marker")
	}
	if m := Markers(ev); len(m) != 1 || m[0].Data != "bug here" {
		t.Fatalf("markers %+v", m)
	}
}

func TestReadErrors(t *testing.T) {
	for _, s := range []string{"", "{\"version\":1}", "{\"version\":2}\n[1,2]\n", "nope"} {
		if _, _, err := Read(strings.NewReader(s)); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

func redPNG(t *testing.T) string {
	img := image.NewNRGBA(image.Rect(0, 0, 20, 20))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+3] = 255, 255
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestPlayerReplaysTextImagesAndResizes(t *testing.T) {
	h := Header{Version: 2, Width: 20, Height: 5, AgentTerm: &Extra{CellWidth: 10, CellHeight: 20}}
	ev := []Event{
		{0.1, "o", "hello"},
		{0.2, "o", "\x1b[2;1H\x1b_Ga=T,f=100,i=5,c=2,r=1,C=1,q=2;" + redPNG(t) + "\x1b\\"},
		{0.3, "i", "x"},
		{0.5, "r", "30x6"},
		{0.5, "m", "cell 8x16"},
		{0.9, "o", "\x1b[2J\x1b[Hbye"},
	}
	p, err := NewPlayer(h, ev, term.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := p.Until(0.25); err != nil {
		t.Fatal(err)
	}
	s, _ := p.T.Snapshot(term.SnapshotOptions{Image: true})
	if s.Text != "hello" || len(s.Images) != 1 || s.Images[0].Row != 1 {
		t.Fatalf("at 0.25: %q %+v", s.Text, s.Images)
	}
	img, _ := png.Decode(bytes.NewReader(s.PNG))
	if c := color.RGBAModel.Convert(img.At(5, 25)).(color.RGBA); c.R != 255 || c.G != 0 {
		t.Fatalf("image pixel %v", c)
	}
	p.Until(0.5)
	s, _ = p.T.Snapshot(term.SnapshotOptions{})
	if s.Cols != 30 || s.Rows != 6 || s.CellWidth != 8 || p.Time() != 0.5 {
		t.Fatalf("after resize %dx%d cell %d at %v", s.Cols, s.Rows, s.CellWidth, p.Time())
	}
	p.Until(10)
	s, _ = p.T.Snapshot(term.SnapshotOptions{})
	if s.Text != "bye" || len(s.Images) != 0 || !p.Done() {
		t.Fatalf("end %q %d", s.Text, len(s.Images))
	}
}
