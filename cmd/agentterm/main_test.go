package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestRunCommand(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"run", "--cols", "20", "--rows", "4", "--profile", "plain", "--", "/bin/sh", "-c", "printf 'hello'; read x; printf ' %s' \"$x\""},
		strings.NewReader("wait hello\nline there\nwait-exit\nscreen\n"), &out, &errb)
	if code != 0 || !strings.Contains(out.String(), "hellothere\n there") {
		t.Fatalf("code %d out %q err %q", code, out.String(), errb.String())
	}
}

func TestUsageErrors(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "usage:"},
		{[]string{"bogus"}, "unknown command"},
		{[]string{"run"}, "name the program after --"},
		{[]string{"mcp", "--cell", "big", "--", "true"}, "--cell wants WxH"},
		{[]string{"run", "--audio", "loud", "--", "true"}, "choose off, clips or mix"},
		{[]string{"audio"}, "name one cast file"},
		{[]string{"audio", "--help"}, "--expect login"},
		{[]string{"run", "--profile", "sixel", "--", "true"}, "unknown profile"},
	} {
		var out, errb bytes.Buffer
		code := run(c.args, strings.NewReader(""), &out, &errb)
		if code == 0 || !strings.Contains(errb.String(), c.want) {
			t.Errorf("%v: code %d stderr %q", c.args, code, errb.String())
		}
	}
	var out bytes.Buffer
	if run([]string{"keys"}, nil, &out, &out) != 0 || !strings.Contains(out.String(), "pgdn") {
		t.Fatalf("keys: %s", out.String())
	}
}

func TestRecordAndReplay(t *testing.T) {
	dir := t.TempDir()
	cast := dir + "/s.cast"
	var out, errb bytes.Buffer
	code := run([]string{"run", "--record", cast, "--cols", "20", "--rows", "4", "--profile", "plain", "--",
		"/bin/sh", "-c", "printf 'one'; read x; printf '\\033[2J\\033[Htwo %s' \"$x\"; read y"},
		strings.NewReader("wait one\nline zz\nwait two\nresize 30 5\nsettle\n"), &out, &errb)
	if code != 0 {
		t.Fatalf("record: %d %s", code, errb.String())
	}
	out.Reset()
	errb.Reset()
	shot := dir + "/end.png"
	if code := run([]string{"replay", "--shot", shot, cast}, nil, &out, &errb); code != 0 {
		t.Fatalf("replay: %d %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "30x5\ntwo zz") {
		t.Fatalf("replay end: %q", out.String())
	}
	out.Reset()
	if code := run([]string{"replay", "--at", "0", "--quiet", "--every", "0.05", "--out", dir, cast}, nil, &out, &errb); code != 0 {
		t.Fatalf("frames: %s", errb.String())
	}
	if !strings.Contains(errb.String(), "frame-0000.png") {
		t.Fatalf("frames: %s", errb.String())
	}
}

func TestConformanceCommand(t *testing.T) {
	var out, errb bytes.Buffer
	if run([]string{"conformance", "list"}, nil, &out, &errb) != 0 || !strings.Contains(out.String(), "kitty-z") {
		t.Fatalf("list: %s", out.String())
	}
	dir := t.TempDir()
	if code := run([]string{"conformance", "--cell", "8x16", "render", "boxes", dir + "/b.png"}, nil, &out, &errb); code != 0 {
		t.Fatalf("render: %s", errb.String())
	}
	out.Reset()
	if run([]string{"conformance", "show", "wide"}, strings.NewReader("\n"), &out, &errb) != 0 || !strings.Contains(out.String(), "日本語") {
		t.Fatalf("show: %q", out.String())
	}
	if run([]string{"conformance", "render", "nope", dir + "/x.png"}, nil, &out, &errb) == 0 {
		t.Fatal("unknown case accepted")
	}
}

func TestSoundInARecording(t *testing.T) {
	dir := t.TempDir()
	cast := dir + "/s.cast"
	if err := os.WriteFile(dir+"/click.s16le", []byte{0, 0, 0, 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run([]string{"run", "--audio", "mix", "--audio-names", dir, "--audio-out", dir + "/live", "--record", cast, "--",
		"/bin/sh", "-c", `printf '\033_Aa=t,t=d,i=5,s=raw/s16le,r=48000,c=1,P=0,m=0,q=2;AAAAAA==\033\\\033_Aa=p,i=5,p=1,k=0,q=2\033\\done'; read x`},
		strings.NewReader("wait done\nexpect-sound click\nexpect nothing\n"), &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "saved 1 sound clip(s)") {
		t.Fatalf("run: %d %s", code, errb.String())
	}
	out.Reset()
	errb.Reset()
	code = run([]string{"audio", "--json", "--names", dir, "--out", dir + "/clips", "--expect", "click", cast}, nil, &out, &errb)
	if code != 0 || !strings.Contains(out.String(), `"sound": "click"`) || !strings.Contains(out.String(), `"mode": "mix"`) {
		t.Fatalf("audio: %d %s %s", code, out.String(), errb.String())
	}
	if _, err := os.Stat(dir + "/clips/audio.json"); err != nil {
		t.Fatal(err)
	}
	errb.Reset()
	if code = run([]string{"audio", "--expect", "bus:music", cast}, nil, &out, &errb); code != 1 || !strings.Contains(errb.String(), `"bus:music" did not play; sounds played: sha:`) {
		t.Fatalf("missing sound: %d %s", code, errb.String())
	}
}
