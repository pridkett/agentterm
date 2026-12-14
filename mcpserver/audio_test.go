package mcpserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pridkett/agentterm/audio"
)

func TestSoundThroughMCP(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "beep.s16le"), []byte(beep), 0o644); err != nil {
		t.Fatal(err)
	}
	cs := connect(t, Options{})

	// Without audio the program is not answered, so it stays silent, and the
	// failed wait says why.
	call(t, cs, "start", map[string]any{"wait_for": "MAIN MENU"})
	call(t, cs, "keys", map[string]any{"keys": []string{"s"}})
	text, _, isErr := call(t, cs, "wait_for", map[string]any{"sound": "any", "timeout_ms": 50})
	if !isErr || !strings.Contains(text, "no sounds played (audio is off") {
		t.Fatalf("wait with audio off: %s", text)
	}

	if text, _, isErr = call(t, cs, "start", map[string]any{"audio": "loud"}); !isErr || !strings.Contains(text, "choose off, clips or mix") {
		t.Fatalf("bad mode: %s", text)
	}
	if text, _, isErr = call(t, cs, "start", map[string]any{"wait_for": "MAIN MENU", "audio": "mix", "audio_names": []string{dir}}); isErr {
		t.Fatal(text)
	}
	text, _, _ = call(t, cs, "keys", map[string]any{"keys": []string{"s"}})
	if !strings.Contains(text, "sounds played: beep (effects, 100%) since your last input") {
		t.Fatalf("keys: %s", text)
	}
	if text, _, isErr = call(t, cs, "wait_for", map[string]any{"sound": "beep"}); isErr || !strings.Contains(text, "matched sound") {
		t.Fatalf("wait: %s", text)
	}
	if text, _, isErr = call(t, cs, "wait_for", map[string]any{"sound": "boop"}); !isErr || !strings.Contains(text, "known sounds: beep") {
		t.Fatalf("wait for an unknown sound: %s", text)
	}
	text, _, _ = call(t, cs, "keys", map[string]any{"keys": []string{"x"}})
	if strings.Contains(text, "beep") || !strings.Contains(text, "1 audio command(s) refused") {
		t.Fatalf("after a bad play: %s", text)
	}

	out := filepath.Join(t.TempDir(), "clips")
	text, _, isErr = call(t, cs, "audio_log", map[string]any{"out_dir": out})
	if isErr || !strings.Contains(text, "ENOENT:no clip 404") || !strings.Contains(text, "beep-") {
		t.Fatalf("log: %s", text)
	}
	text, _, _ = call(t, cs, "audio_log", map[string]any{"json": true})
	var r audio.Report
	if err := json.Unmarshal([]byte(text), &r); err != nil || len(r.Clips) != 1 || r.Clips[0].Plays != 1 || r.Errors != 1 {
		t.Fatalf("json: %v %s", err, text)
	}
}
