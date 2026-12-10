// Package conformance holds test patterns for comparing agentterm with a
// real terminal. Each case is a byte stream: print it in kitty (agentterm
// conformance show NAME) and screenshot the window, then render the same
// bytes with agentterm (agentterm conformance render NAME out.png) and
// compare. Cases cover the places emulators most often disagree.
package conformance

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"sort"
	"strings"
)

// Case is one test pattern.
type Case struct {
	Name, About string
	Cols, Rows  int
	Stream      func() string
}

// Cases lists every case by name.
func Cases() []Case {
	cs := []Case{
		{"boxes", "single, heavy, double and mixed box drawing; lines must join across cells", 40, 12, boxes},
		{"blocks", "half blocks, quadrants, eighths and shades", 40, 6, blocks},
		{"colors", "16 colors, bold brightening, 256-color cube, truecolor ramp, reverse, faint", 60, 10, colors},
		{"wide", "wide and combining characters, and a wide character at the right margin", 20, 6, wide},
		{"wrap", "pending wrap: text that exactly fills a line, then erase and tab at the margin", 20, 6, wrap},
		{"kitty-place", "a PNG placed with c/r cells, a source rectangle and a pixel offset", 40, 12, kittyPlace},
		{"kitty-z", "z-order: an image under text (z<0), text, and an image over text", 40, 10, kittyZ},
		{"kitty-scroll", "an image placed without C=1 moves the cursor and scrolls up with the text", 30, 8, kittyScroll},
		{"kitty-delete", "three placements; the middle one is deleted by placement id", 40, 6, kittyDelete},
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].Name < cs[j].Name })
	return cs
}

// Find returns the named case.
func Find(name string) (Case, bool) {
	for _, c := range Cases() {
		if c.Name == name {
			return c, true
		}
	}
	return Case{}, false
}

const reset = "\x1b[0m\x1b[H\x1b[2J"

func boxes() string {
	return reset + strings.Join([]string{
		"┌──┬──┐ ┏━━┳━━┓ ╔══╦══╗ ╒══╤══╕",
		"│  │  │ ┃  ┃  ┃ ║  ║  ║ │  │  │",
		"├──┼──┤ ┣━━╋━━┫ ╠══╬══╣ ╞══╪══╡",
		"└──┴──┘ ┗━━┻━━┛ ╚══╩══╝ ╘══╧══╛",
		"",
		"╭──╮ ┍━┑ ╓─╖ ┄┄┄ ┅┅┅ ╌╌",
		"╰──╯ ┕━┙ ╙─╜ ┆ ┇ ╎",
	}, "\r\n")
}

func blocks() string {
	return reset + strings.Join([]string{
		"█▀▄▌▐ ▖▗▘▙▚▛▜▝▞▟",
		"▁▂▃▄▅▆▇█ ▏▎▍▌▋▊▉",
		"░░▒▒▓▓██ ▔▕",
		"\x1b[31;44m▀▄█░▒▓\x1b[0m",
	}, "\r\n")
}

func colors() string {
	var b strings.Builder
	b.WriteString(reset)
	for i := range 8 {
		fmt.Fprintf(&b, "\x1b[%dm %d \x1b[0m", 40+i, i)
	}
	b.WriteString("\r\n")
	for i := range 8 {
		fmt.Fprintf(&b, "\x1b[%dm %d \x1b[0m", 100+i, i+8)
	}
	b.WriteString("\r\n")
	for i := range 8 {
		fmt.Fprintf(&b, "\x1b[%dmA\x1b[1mB\x1b[0m ", 30+i)
	}
	b.WriteString("\r\n")
	for i := 16; i < 52; i++ {
		fmt.Fprintf(&b, "\x1b[48;5;%dm \x1b[0m", i)
	}
	b.WriteString("\r\n")
	for i := 232; i < 256; i++ {
		fmt.Fprintf(&b, "\x1b[48;5;%dm \x1b[0m", i)
	}
	b.WriteString("\r\n")
	for i := range 48 {
		fmt.Fprintf(&b, "\x1b[48;2;%d;%d;%dm \x1b[0m", i*5, 255-i*5, 128)
	}
	b.WriteString("\r\n\x1b[7mreverse\x1b[0m \x1b[2mfaint\x1b[0m \x1b[3mitalic\x1b[0m \x1b[4munder\x1b[0m \x1b[9mstrike\x1b[0m \x1b[1mbold\x1b[0m")
	return b.String()
}

func wide() string {
	return reset + "日本語 text\r\nZoë é ñ\r\n|ab|日|\r\n\x1b[4;19H日<-margin"
}

func wrap() string {
	return reset + "12345678901234567890X\r\n" + // fills the line, X wraps
		"\x1b[3;1H12345678901234567890\x1b[KY\r\n" + // erase keeps the pending wrap
		"\x1b[5;1H12345678901234567890\tZ"
}

func pngB64(w, h int, fill func(x, y int) color.NRGBA) string {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, fill(x, y))
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func quadrants(x, y int) color.NRGBA {
	switch {
	case x < 32 && y < 32:
		return color.NRGBA{220, 40, 40, 255}
	case y < 32:
		return color.NRGBA{40, 200, 40, 255}
	case x < 32:
		return color.NRGBA{40, 80, 220, 255}
	}
	return color.NRGBA{230, 230, 40, 255}
}

func apc(keys, payload string) string { return "\x1b_G" + keys + ";" + payload + "\x1b\\" }

func kittyPlace() string {
	data := pngB64(64, 64, quadrants)
	return reset + "c=8,r=4:\x1b[2;1H" + apc("a=T,f=100,i=1,c=8,r=4,C=1,q=2", data) +
		"\x1b[1;12Hsource rect x=32 (right half):\x1b[2;12H" + apc("a=p,i=1,p=2,x=32,w=32,c=4,r=4,C=1,q=2", "") +
		"\x1b[1;30Hoffset X=5,Y=7:\x1b[2;30H" + apc("a=p,i=1,p=3,X=5,Y=7,c=4,r=2,C=1,q=2", "") +
		"\x1b[8;1Hnatural size (64x64 px):\x1b[9;1H" + apc("a=p,i=1,p=4,C=1,q=2", "")
}

func kittyZ() string {
	under := pngB64(40, 40, func(int, int) color.NRGBA { return color.NRGBA{30, 60, 160, 255} })
	over := pngB64(20, 20, func(int, int) color.NRGBA { return color.NRGBA{240, 200, 0, 200} })
	var b strings.Builder
	b.WriteString(reset)
	b.WriteString("\x1b[2;2H" + apc("a=T,f=100,i=10,c=20,r=6,z=-1,C=1,q=2", under))
	for row := 2; row <= 7; row++ {
		fmt.Fprintf(&b, "\x1b[%d;1Htext over the blue image, under yellow", row)
	}
	b.WriteString("\x1b[4;12H" + apc("a=T,f=100,i=11,c=10,r=2,z=5,C=1,q=2", over))
	return b.String()
}

func kittyScroll() string {
	img := pngB64(30, 60, quadrants)
	var b strings.Builder
	b.WriteString(reset + "top line\r\n" + apc("a=T,f=100,i=20,c=3,r=3,q=2", img) + "<- after image\r\n")
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&b, "scroll %d\r\n", i)
	}
	b.WriteString("end")
	return b.String()
}

func kittyDelete() string {
	img := pngB64(20, 20, quadrants)
	return reset + apc("a=t,f=100,i=30,q=2", img) +
		"\x1b[2;2H" + apc("a=p,i=30,p=1,c=4,r=2,C=1,q=2", "") +
		"\x1b[2;12H" + apc("a=p,i=30,p=2,c=4,r=2,C=1,q=2", "") +
		"\x1b[2;22H" + apc("a=p,i=30,p=3,c=4,r=2,C=1,q=2", "") +
		apc("a=d,d=i,i=30,p=2,q=2", "") +
		"\x1b[5;1Hthe middle image (p=2) should be gone"
}
