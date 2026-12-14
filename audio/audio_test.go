package audio

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pridkett/bbs-common/tap"
)

// opusFile builds an Ogg Opus file with the given length and no real audio.
func opusFile(channels int, length time.Duration, fill byte) []byte {
	page := func(flags byte, granule uint64, seq uint32, body []byte) []byte {
		p := append([]byte("OggS\x00"), flags)
		p = binary.LittleEndian.AppendUint64(p, granule)
		p = binary.LittleEndian.AppendUint32(p, 7)
		p = binary.LittleEndian.AppendUint32(p, seq)
		p = append(p, 0, 0, 0, 0, 1, byte(len(body)))
		return append(p, body...)
	}
	head := append([]byte("OpusHead\x01"), byte(channels), 0, 0, 0x80, 0xbb, 0, 0, 0, 0, 0)
	out := page(2, 0, 0, head)
	out = append(out, page(0, 0, 1, []byte("OpusTags"))...)
	return append(out, page(4, uint64(length*48000/time.Second), 2, bytes.Repeat([]byte{fill}, 200))...)
}

type harness struct {
	*Store
	t       *testing.T
	now     time.Time
	replies string
}

func newHarness(t *testing.T, mode Mode, names Names) *harness {
	h := &harness{Store: NewStore(mode, names), t: t, now: time.Unix(100, 0)}
	h.SetClock(func() time.Time { return h.now })
	return h
}

// send feeds "ESC _ ... ESC \" sequences to the store.
func (h *harness) send(seq string) {
	h.t.Helper()
	for _, s := range strings.SplitAfter(seq, "\x1b\\") {
		if s != "" {
			h.APC(func(r string) { h.replies += r }, []byte(strings.TrimSuffix(strings.TrimPrefix(s, "\x1b_"), "\x1b\\")))
		}
	}
}

func (h *harness) last() Event { return h.events[len(h.events)-1] }

func TestBankSessionIsCaptured(t *testing.T) {
	dir := t.TempDir()
	move, grid, drift := opusFile(1, 200*time.Millisecond, 1), opusFile(2, 10*time.Second, 2), opusFile(2, 20*time.Second, 3)
	for name, data := range map[string][]byte{"move.ogg": move, "music/grid.ogg": grid, "README.md": []byte("x")} {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	names, err := LoadNames(dir)
	if err != nil || len(names) != 2 {
		t.Fatalf("names %v, %v", names, err)
	}
	h := newHarness(t, Mix, names)
	h.send("\x1b_Aa=q\x1b\\")
	c, ok := tap.ParseQueryReply(strings.TrimSuffix(strings.TrimPrefix(h.replies, "\x1b_Aa=q;"), "\x1b\\"))
	if !ok || !c.Mix() || !c.Has(tap.Opus) || !c.Has(tap.PCM) {
		t.Fatalf("query answered %q: %+v", h.replies, c)
	}

	sound := func(name string, data []byte, ch int, bus tap.Bus, volume int) *tap.Sound {
		return &tap.Sound{Name: name, Bus: bus, Volume: volume, Loop: bus == tap.Music,
			Clip: tap.Clip{Format: tap.Opus, SampleRate: 48000, Channels: ch, Data: data}}
	}
	var bank tap.Bank
	h.send(bank.Play(c, sound("grid", grid, 2, tap.Music, 35), time.Second))
	mark := h.Seq()
	h.now = h.now.Add(12 * time.Second)
	cue := sound("move", move, 1, tap.Effects, 30)
	h.send(bank.Play(c, cue, 0))
	h.send(bank.Play(c, cue, 0))

	r := h.Report()
	if r.Errors != 0 || len(r.Clips) != 2 {
		t.Fatalf("report: %s", r.Text(0))
	}
	if got := r.Plays(mark, "any"); len(got) != 2 || got[0].Sound != "move" || got[0].Volume != 30 || got[0].At != 12 || got[0].Bus != Effects {
		t.Fatalf("plays: %+v", got)
	}
	music, ok := r.On(Music)
	if !ok || music.Sound != "music/grid" || !music.Matches("grid") || music.Loops != tap.Forever || music.PositionMS != 2000 {
		t.Fatalf("music: %+v", music)
	}
	if _, ok := r.On(Effects); !ok {
		t.Fatal("the cue is not playing")
	}
	h.now = h.now.Add(time.Second)
	if _, ok := h.Report().On(Effects); ok {
		t.Fatal("a 200ms cue still plays after a second")
	}

	h.send(bank.Play(c, sound("drift", drift, 2, tap.Music, 0), time.Second))
	if e := h.last(); !strings.Contains(e.Detail, "replaces music/grid") || e.Volume != 100 || e.FadeMS != 1000 || !strings.HasPrefix(e.Sound, "sha:") || !e.Matches(e.Sound) {
		t.Fatalf("crossfade: %+v", e)
	}
	h.send(bank.StopMusic(c, time.Second))
	if _, ok := h.Report().On(Music); ok || h.last().Action != "stop" {
		t.Fatalf("music did not stop: %+v", h.last())
	}
	h.send(tap.Delete(0))
	for _, c := range h.Report().Clips {
		if c.Held {
			t.Fatalf("%s is held after delete all", c.Sound)
		}
	}

	// Deleted clips can still be saved, byte for byte.
	out := filepath.Join(t.TempDir(), "clips")
	r = h.Report()
	if err := r.Save(out); err != nil {
		t.Fatal(err)
	}
	for _, c := range r.Clips {
		if data, err := os.ReadFile(c.File); err != nil || len(data) != c.Bytes {
			t.Fatalf("%s: %d bytes, %v", c.File, len(data), err)
		}
	}
	var loaded Report
	data, _ := os.ReadFile(filepath.Join(out, ManifestFile))
	if err := json.Unmarshal(data, &loaded); err != nil || loaded.Schema != Schema || len(loaded.Events) != len(r.Events) || loaded.Clips[0].File == "" {
		t.Fatalf("manifest: %v %+v", err, loaded)
	}
}

func TestPCMIsSavedAsWAV(t *testing.T) {
	h := newHarness(t, Clips, nil)
	pcm := bytes.Repeat([]byte{1, 2}, 5000) // several chunks
	h.send(tap.Upload(5, tap.Clip{Format: tap.PCM, SampleRate: 44100, Channels: 1, Data: pcm}) + tap.Play(5))
	r := h.Report()
	if r.Errors != 0 || len(r.Events) != 2 || r.Clips[0].DurationMS != 113 || r.Clips[0].Plays != 1 {
		t.Fatalf("report: %s", r.Text(0))
	}
	if err := r.Save(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	w, _ := os.ReadFile(r.Clips[0].File)
	if filepath.Ext(r.Clips[0].File) != ".wav" || string(w[:4]) != "RIFF" || string(w[8:16]) != "WAVEfmt " ||
		binary.LittleEndian.Uint32(w[24:]) != 44100 || !bytes.Equal(w[44:], pcm) {
		t.Fatalf("wav: %q", w[:44])
	}
}

func TestRefusals(t *testing.T) {
	up := func(keys string) string { return "\x1b_Aa=t,t=d,i=1," + keys + ",P=0,q=2;AAAAAA==\x1b\\" }
	clip := func(data []byte, ch int) tap.Clip {
		return tap.Clip{Format: tap.Opus, SampleRate: 48000, Channels: ch, Data: data}
	}
	for name, c := range map[string]struct {
		mode Mode
		seq  string
		want string
	}{
		"unknown clip":     {Mix, tap.Play(9), "ENOENT:no clip 9"},
		"format":           {Mix, up("s=raw/u8,r=48000,c=1,m=0"), "EUNSUPPORTED:format"},
		"rate":             {Mix, up("s=raw/s16le,r=8000,c=1,m=0"), "EUNSUPPORTED:sample rate r=8000"},
		"channels":         {Mix, up("s=raw/s16le,r=48000,c=3,m=0"), "EUNSUPPORTED:channels c=3"},
		"padding":          {Mix, up("s=raw/s16le,r=48000,c=1,m=1"), "EINVAL:only the last chunk"},
		"not opus":         {Mix, up("s=ogg/opus,r=48000,c=1,m=0"), "EINVAL:not a single Ogg stream"},
		"unknown key":      {Mix, up("s=raw/s16le,r=48000,c=1,m=0,B=200"), "EUNSUPPORTED:B=200"},
		"malformed":        {Mix, "\x1b_Aa=p,i=x,p=1\x1b\\", "EINVAL:i=x"},
		"stray chunk":      {Mix, "\x1b_Aa=t,i=4,m=0,q=2;AAAA\x1b\\", "EINVAL:a chunk arrived"},
		"wrong channels":   {Mix, tap.Upload(1, clip(opusFile(2, time.Second, 1), 1)), "EINVAL:the file has 2 channel(s)"},
		"long cue":         {Mix, tap.Upload(1, clip(opusFile(1, 3*time.Second, 1), 1)), "EINVAL:the clip lasts 3s"},
		"music, no mix":    {Clips, tap.UploadTo(1, clip(opusFile(1, time.Second, 1), 1), tap.Music), "EUNSUPPORTED:b=1 needs"},
		"play mid-upload":  {Mix, "\x1b_Aa=t,i=1,s=raw/s16le,r=48000,c=1,P=0,m=1,q=2;AAAA\x1b\\" + tap.Play(1), "EINVAL:clip 1 is still uploading"},
		"restarted upload": {Mix, "\x1b_Aa=t,i=1,s=raw/s16le,r=48000,c=1,P=0,m=1,q=2;AAAA\x1b\\" + up("s=raw/s16le,r=48000,c=1,m=0"), "EINVAL:a new upload began"},
		"too big": {Mix, tap.Upload(1, tap.Clip{Format: tap.PCM, SampleRate: 48000, Channels: 2,
			Data: make([]byte, tap.MaxClipBytes+3*tap.ChunkBytes)}), "ENOSPC:the clip is larger"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, c.mode, nil)
			h.send(c.seq)
			r := h.Report()
			var failed []string
			for _, e := range r.Events {
				if e.Failed() {
					failed = append(failed, e.Result)
				}
			}
			if r.Errors != 1 || len(failed) != 1 || !strings.HasPrefix(failed[0], c.want) {
				t.Fatalf("failures %q, want one starting %q", failed, c.want)
			}
			if h.replies != "" && strings.Contains(c.seq, "q=2") {
				t.Fatalf("q=2 was answered: %q", h.replies)
			}
		})
	}
}

func TestRepliesFollowModeAndQ(t *testing.T) {
	for _, c := range []struct {
		mode Mode
		seq  string
		want string
	}{
		{Off, "\x1b_Aa=q\x1b\\", ""},
		{Clips, "\x1b_Aa=q\x1b\\", "\x1b_Aa=q;OK;V=1,r=44100|48000,c=1|2,s=ogg/opus|raw/s16le\x1b\\"},
		{Mix, "\x1b_Aa=d,i=0\x1b\\", "\x1b_Aa=d,i=0;OK\x1b\\"},
		{Mix, "\x1b_Aa=d,i=0,q=1\x1b\\", ""},
		{Mix, "\x1b_Aa=q,i=3,q=1\x1b\\", "\x1b_Aa=q,i=3;ENOENT:no clip 3\x1b\\"},
		{Mix, "\x1b_Gi=1;AAAA\x1b\\", ""},
	} {
		h := newHarness(t, c.mode, nil)
		h.send(c.seq)
		if h.replies != c.want {
			t.Errorf("%s %q answered %q, want %q", c.mode, c.seq, h.replies, c.want)
		}
	}
}

func TestPauseResumeAndLimits(t *testing.T) {
	h := newHarness(t, Mix, nil)
	music := tap.Clip{Format: tap.Opus, SampleRate: 48000, Channels: 2, Data: opusFile(2, 10*time.Second, 1)}
	h.send(tap.UploadTo(1, music, tap.Music) + tap.PlayWith(1, tap.PlayOptions{Loops: tap.Forever}))
	h.now = h.now.Add(13 * time.Second)
	h.send(tap.Pause(1, 0) + "\x1b_Aa=q,i=1\x1b\\")
	if !strings.Contains(h.replies, "p=2,v=100,k=3000,K=10000,m=0,s=ogg/opus") {
		t.Fatalf("state: %q", h.replies)
	}
	h.send("\x1b_Aa=p,i=1,p=1,v=50,q=2\x1b\\")
	if e := h.last(); !e.Played() || e.Detail != "resumed at 3s" || e.Volume != 50 {
		t.Fatalf("resume: %+v", e)
	}
	h.send("\x1b_Aa=p,i=1,v=20,q=2\x1b\\")
	if p, _ := h.Report().On(Music); p.Volume != 20 || h.last().Action != "adjust" {
		t.Fatalf("adjust: %+v", p)
	}
	h.Reset()
	if r := h.Report(); len(r.Playing) != 0 || h.last().Action != "reset" {
		t.Fatalf("reset: %s", r.Text(0))
	}
	for i := range uint32(MaxClips + 1) {
		h.send(tap.Upload(i+1, tap.Clip{Format: tap.PCM, SampleRate: 48000, Channels: 1, Data: fmt.Appendf(nil, "%04d", i)}))
	}
	if e := h.last(); !strings.HasPrefix(e.Result, "ENOSPC:the terminal already holds 128 clips") {
		t.Fatalf("clip limit: %+v", e)
	}
	for range maxEvents {
		h.send(tap.Play(1))
	}
	if r := h.Report(); len(r.Events) > maxEvents || r.Dropped == 0 || r.Events[len(r.Events)-1].Seq != r.Seq {
		t.Fatalf("%d events kept, %d dropped", len(r.Events), r.Dropped)
	}
}

func TestPatternsThatCannotMatch(t *testing.T) {
	names := Names{"aa": "move", "bb": "sfx/hit"}
	for pattern, want := range map[string]string{
		"move": "", "hit": "", "any": "", "bus:music": "", "sha:0123456789ab": "",
		"mvoe": "known sounds: move, sfx/hit", "bus:drums": "unknown bus",
	} {
		err := names.CheckPattern(pattern)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v", pattern, err)
		}
	}
	if err := Names(nil).CheckPattern("move"); err == nil || !strings.Contains(err.Error(), "no sound files are loaded") {
		t.Errorf("without names: %v", err)
	}
	if _, err := LoadNames(t.TempDir()); err == nil {
		t.Error("a directory without sounds was accepted")
	}
}
