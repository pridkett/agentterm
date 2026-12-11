package mcpserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCaptureAnimationAndDiffs(t *testing.T) {
	cs := connect(t, Options{})
	if text, _, isErr := call(t, cs, "start", map[string]any{"wait_for": "MAIN MENU"}); isErr {
		t.Fatal(text)
	}
	dir := t.TempDir()
	still := filepath.Join(dir, "still")
	text, sheet, isErr := call(t, cs, "capture", map[string]any{"fps": 20, "duration_ms": 300, "out_dir": still})
	if isErr || sheet == nil || !strings.Contains(text, "nothing changed") {
		t.Fatalf("still capture: %s", text)
	}

	moving := filepath.Join(dir, "moving")
	text, sheet, isErr = call(t, cs, "capture", map[string]any{"fps": 20, "duration_ms": 800, "keys": []string{"a"}, "out_dir": moving, "baseline": "previous"})
	if isErr || sheet == nil {
		t.Fatalf("animated capture: %s", text)
	}
	if strings.Contains(text, "nothing changed") || !strings.Contains(text, "frames differ") {
		t.Fatalf("the animation was not seen or compared: %s", text)
	}
	for _, name := range []string{"manifest.json", "contact.png", "capture.gif", "frame-0000.png"} {
		if _, err := os.Stat(filepath.Join(moving, name)); err != nil {
			t.Fatal(err)
		}
	}
	if text, _, _ := call(t, cs, "screen", nil); !strings.Contains(text, "Kitty animation playing") {
		t.Fatalf("screen does not mention the animation: %s", text)
	}

	text, _, isErr = call(t, cs, "diff_images", map[string]any{"before": still, "after": moving})
	if isErr || !strings.Contains(text, "differ") {
		t.Fatalf("run diff: %s", text)
	}
	if text, _, isErr = call(t, cs, "diff_images", map[string]any{"before": filepath.Join(still, "frame-0000.png")}); isErr {
		t.Fatalf("diff with the screen: %s", text)
	}

	call(t, cs, "screenshot", nil)
	call(t, cs, "keys", map[string]any{"keys": []string{"p"}})
	text, img, isErr := call(t, cs, "screenshot", map[string]any{"diff_previous": true})
	if isErr || img == nil || !strings.Contains(text, "% of pixels changed") {
		t.Fatalf("diff_previous: %s", text)
	}
}
