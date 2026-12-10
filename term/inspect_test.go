package term

import (
	"image"
	"strings"
	"testing"

	"github.com/pridkett/agentterm/session"
)

func TestInspect(t *testing.T) {
	tm, err := Start(Options{Argv: []string{"/bin/sh", "-c",
		`printf '\033[1;31mRed\033[0m \033[38;2;1;2;3;48;5;21mrgb\033[0m \033[7mrev\033[0m\n\033[4;3H\033[44m  \033[0m日x'; sleep 5`},
		Cols: 20, Rows: 5, Profile: ANSI})
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	wait(t, tm, Cond{Cond: session.Cond{Text: "日x"}})
	in, err := tm.Inspect(image.Rectangle{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range in.Runs {
		got = append(got, strings.Join([]string{r.Text, r.Fg, r.Bg, r.FgRGB, r.BgRGB, r.Attrs}, "/"))
	}
	want := []string{
		"Red/1/default/#ff0000/#000000/bold", // bold brightens palette red to 9
		"rgb/#010203/21/#010203/#0000ff/",
		"rev/default/default/#000000/#d0d0d0/reverse",
		"  /default/4/#d0d0d0/#0000ee/",
		"日x/default/default/#d0d0d0/#000000/",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("runs:\n%s", strings.Join(got, "\n"))
	}
	if in.Runs[4].Cols != 3 || in.Runs[3].Row != 3 || in.Runs[3].Col != 2 {
		t.Fatalf("geometry %+v %+v", in.Runs[3], in.Runs[4])
	}
	part, _ := tm.Inspect(image.Rect(4, 0, 7, 1))
	if len(part.Runs) != 1 || part.Runs[0].Text != "rgb" {
		t.Fatalf("region: %+v", part.Runs)
	}
}
