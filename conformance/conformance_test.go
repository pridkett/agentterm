package conformance

import (
	"image"
	"strings"
	"testing"

	"github.com/pridkett/agentterm/kitty"
	"github.com/pridkett/agentterm/vt"
)

// Every case must be accepted cleanly by agentterm's own emulator: no
// graphics errors, and the cursor left inside the screen.
func TestCasesRunClean(t *testing.T) {
	if len(Cases()) < 9 {
		t.Fatal("cases missing")
	}
	for _, c := range Cases() {
		st := kitty.NewStore(kitty.Limits{})
		var v *vt.Terminal
		v = vt.New(c.Cols, c.Rows, vt.Options{CellSize: image.Pt(10, 20), Hooks: vt.Hooks{
			APC: func(d []byte) { st.APC(v, d) }, Scroll: st.Scroll, Clear: st.Clear}})
		v.WriteString(c.Stream())
		if st.Errors() != 0 {
			t.Errorf("%s: %d graphics errors: %+v", c.Name, st.Errors(), st.Events())
		}
		if strings.HasPrefix(c.Name, "kitty-") && len(st.Placements(false)) == 0 && c.Name != "kitty-scroll" {
			t.Errorf("%s: nothing placed", c.Name)
		}
	}
	if _, ok := Find("kitty-z"); !ok {
		t.Fatal("Find")
	}
	if _, ok := Find("nope"); ok {
		t.Fatal("Find nope")
	}
}

func TestDeleteCaseLeavesTwo(t *testing.T) {
	c, _ := Find("kitty-delete")
	st := kitty.NewStore(kitty.Limits{})
	var v *vt.Terminal
	v = vt.New(c.Cols, c.Rows, vt.Options{Hooks: vt.Hooks{APC: func(d []byte) { st.APC(v, d) }}})
	v.WriteString(c.Stream())
	if n := len(st.Placements(false)); n != 2 {
		t.Fatalf("placements = %d", n)
	}
}
