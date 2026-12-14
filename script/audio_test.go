package script

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pridkett/agentterm/audio"
	"github.com/pridkett/agentterm/term"
)

// noisy plays the uploaded clip for each line it reads; "bad" plays a clip
// that does not exist.
const noisy = `printf '\033_Aa=t,t=d,i=5,s=raw/s16le,r=48000,c=1,P=0,m=0,q=2;AAAAAA==\033\\\\READY '
while IFS= read -r l; do i=5; [ "$l" = bad ] && i=6; printf '\033_Aa=p,i=%d,p=1,k=0,v=40,q=2\033\\\\got:%s ' $i "$l"; done`

func TestSoundCommands(t *testing.T) {
	names := t.TempDir()
	for name, data := range map[string]string{"click.s16le": "\x00\x00\x00\x00", "error.s16le": "\x01\x00"} {
		if err := os.WriteFile(filepath.Join(names, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The plain profile has no graphics, but sound is still captured.
	tm, err := term.Start(term.Options{Argv: []string{"/bin/sh", "-c", noisy}, Cols: 60, Rows: 6,
		Profile: term.Plain, Audio: audio.Mix, AudioNames: []string{names}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tm.Close() })
	var out bytes.Buffer
	r := &Runner{T: tm, Out: &out, Dir: t.TempDir()}
	if err := r.Run(context.Background(), strings.NewReader(`
wait READY
reject-sound any
line one
wait-sound click
line two
wait-sound bus:effects
reject-sound any
line three
wait got:three
expect-sound click
reject-sound error
expect-music none
reject-audio-errors
audio-mark
reject-sound click
audio-log
audio-log json
audio-save clips
`)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"click i=5 effects 40%", `"schema": "agentterm.audio.v1"`, "saved 1 clip(s)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	for script, want := range map[string]string{
		"expect-sound error":                          `sound "error" did not play; no sounds played`,
		"expect-sound nope":                           "known sounds: click, error",
		"timeout 50ms\nwait-sound click":              `waiting for sound "click"`,
		"expect-music click":                          "no music is playing",
		"line bad\nwait got:bad\nreject-audio-errors": "ENOENT:no clip 6",
		"wait-sound":                                  "takes 1 argument",
	} {
		if err := r.Run(context.Background(), strings.NewReader(script)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", script, err, want)
		}
	}
}
