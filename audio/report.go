package audio

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pridkett/bbs-common/tap"
)

// Schema names the JSON form of a Report.
const Schema = "agentterm.audio.v1"

// ManifestFile is the report Save writes next to the clips.
const ManifestFile = "audio.json"

// Report is everything the program did with sound so far.
type Report struct {
	Schema string `json:"schema"`
	Mode   Mode   `json:"mode"`
	// Seq is the last event's number; Dropped counts old events that no
	// longer fit the log.
	Seq     int `json:"seq"`
	Dropped int `json:"dropped_events,omitempty"`
	Errors  int `json:"errors"`
	// Playing is what plays now, at most one sound on each bus.
	Playing []Playing `json:"playing"`
	// Receiving lists the IDs of uploads whose last chunk has not arrived.
	Receiving []uint32   `json:"receiving,omitempty"`
	Clips     []ClipInfo `json:"clips"`
	Events    []Event    `json:"events"`

	names Names
}

// Playing is a sound that is playing.
type Playing struct {
	Bus        string `json:"bus"`
	Sound      string `json:"sound"`
	SHA256     string `json:"sha256"`
	ID         uint32 `json:"id"`
	Volume     int    `json:"volume"`
	Loops      int    `json:"loops"` // -1 loops until stopped
	PositionMS int64  `json:"position_ms"`
}

// ClipInfo describes one distinct clip the program uploaded.
type ClipInfo struct {
	Sound      string `json:"sound"`
	SHA256     string `json:"sha256"`
	Bus        string `json:"bus"`
	Format     string `json:"format"`
	SampleRate int    `json:"sample_rate"`
	Channels   int    `json:"channels"`
	DurationMS int64  `json:"duration_ms"`
	Bytes      int    `json:"bytes"`
	Plays      int    `json:"plays"`
	Held       bool   `json:"held"`           // still held by the terminal
	File       string `json:"file,omitempty"` // set by Save

	clip    tap.Clip
	dropped bool
}

// Report copies the store's state.
func (s *Store) Report() Report {
	r := Report{Schema: Schema, Mode: s.mode, Seq: s.seq, Dropped: s.dropped, Errors: s.errors,
		Playing: []Playing{}, Clips: []ClipInfo{}, Events: append([]Event{}, s.events...), names: s.names}
	for _, bus := range []string{Music, Effects} {
		if st := s.current(bus); st != nil {
			r.Playing = append(r.Playing, Playing{Bus: bus, Sound: st.h.clip.sound, SHA256: st.h.clip.sha, ID: st.h.id,
				Volume: st.volume, Loops: st.loops, PositionMS: st.position(s.now()).Milliseconds()})
		}
	}
	for id, t := range s.receiving {
		if !t.failed {
			r.Receiving = append(r.Receiving, id)
		}
	}
	slices.Sort(r.Receiving)
	for _, c := range s.clips {
		info := ClipInfo{Sound: c.sound, SHA256: c.sha, Bus: c.bus, Format: c.Format, SampleRate: c.SampleRate,
			Channels: c.Channels, DurationMS: c.length.Milliseconds(), Bytes: len(c.Data), Plays: c.plays,
			clip: c.Clip, dropped: c.dropped}
		for _, h := range s.held {
			info.Held = info.Held || h.clip == c
		}
		r.Clips = append(r.Clips, info)
	}
	return r
}

// Plays returns the sounds that started after event seq and fit pattern
// (see Event.Matches).
func (r Report) Plays(after int, pattern string) []Event { return plays(r.Events, after, pattern) }

// On returns what plays on a bus.
func (r Report) On(bus string) (Playing, bool) {
	for _, p := range r.Playing {
		if p.Bus == bus {
			return p, true
		}
	}
	return Playing{}, false
}

// Matches reports whether the playing sound fits a pattern.
func (p Playing) Matches(pattern string) bool {
	return Event{Sound: p.Sound, SHA256: p.SHA256, Bus: p.Bus}.Matches(pattern)
}

// CheckPattern explains a pattern that could never match: an unknown bus, or
// a name that no loaded sound file has.
func (r Report) CheckPattern(pattern string) error { return r.names.CheckPattern(pattern) }

// Heard describes the sounds started after event seq, for error messages.
func (r Report) Heard(after int) string {
	list := r.Plays(after, "any")
	if len(list) == 0 {
		why := "no sounds played"
		if r.Mode == Off {
			why += " (audio is off, so a program that asks whether the terminal has sound is not answered; start with audio mix)"
		}
		return why
	}
	extra := ""
	if len(list) > 20 {
		extra = fmt.Sprintf("%d earlier, then ", len(list)-20)
		list = list[len(list)-20:]
	}
	parts := make([]string, len(list))
	for i, e := range list {
		parts[i] = fmt.Sprintf("%s (%s, %d%%)", e.Sound, e.Bus, e.Volume)
	}
	return "sounds played: " + extra + strings.Join(parts, ", ")
}

// Text describes the report for a person, with at most last events
// (all when last <= 0).
func (r Report) Text(last int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "audio %s: %d sound(s) played, %d clip(s) uploaded, %d error(s)\n",
		r.Mode, len(r.Plays(0, "any")), len(r.Clips), r.Errors)
	for _, p := range r.Playing {
		fmt.Fprintf(&b, "now playing on %s: %s at %d%%%s, %.1fs in\n", p.Bus, p.Sound, p.Volume, loopText(p.Loops), float64(p.PositionMS)/1000)
	}
	if len(r.Receiving) > 0 {
		fmt.Fprintf(&b, "unfinished uploads: %v\n", r.Receiving)
	}
	events := r.Events
	if last > 0 && len(events) > last {
		events = events[len(events)-last:]
	}
	if hidden := r.Dropped + len(r.Events) - len(events); hidden > 0 {
		fmt.Fprintf(&b, "(%d earlier events not shown)\n", hidden)
	}
	for _, e := range events {
		b.WriteString(e.String() + "\n")
	}
	for _, c := range r.Clips {
		if c.File != "" {
			fmt.Fprintf(&b, "saved %s\n", c.File)
		}
	}
	return b.String()
}

// String is the event as one log line.
func (e Event) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "#%d %8.3fs %-6s", e.Seq, e.At, e.Action)
	if e.Sound != "" {
		b.WriteString(" " + e.Sound)
	}
	if e.ID != 0 {
		fmt.Fprintf(&b, " i=%d", e.ID)
	}
	if e.Bus != "" {
		b.WriteString(" " + e.Bus)
	}
	if e.Action == "play" && !e.Failed() || e.Action == "adjust" {
		fmt.Fprintf(&b, " %d%%%s", e.Volume, loopText(e.Loops))
	}
	if e.FadeMS > 0 {
		fmt.Fprintf(&b, " fade %dms", e.FadeMS)
	}
	if e.Detail != "" {
		b.WriteString(" (" + e.Detail + ")")
	}
	return b.String() + " → " + e.Result
}

func loopText(n int) string {
	switch {
	case n == tap.Forever:
		return " looping"
	case n > 0:
		return fmt.Sprintf(" +%d loop(s)", n)
	}
	return ""
}

// JSON is the report as indented JSON.
func (r Report) JSON() []byte {
	j, _ := json.MarshalIndent(r, "", "  ")
	return append(j, '\n')
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// Save writes every clip the program uploaded to dir, Opus as .ogg and PCM
// as .wav, and the report as audio.json. It records the files in r.Clips.
func (r *Report) Save(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("save audio: %w", err)
	}
	for i := range r.Clips {
		c := &r.Clips[i]
		if c.dropped {
			continue
		}
		name := "clip"
		if !strings.HasPrefix(c.Sound, "sha:") {
			name = unsafeName.ReplaceAllString(c.Sound, "-")
		}
		data, ext := c.clip.Data, ".ogg"
		if c.Format == tap.PCM {
			data, ext = wav(c.clip), ".wav"
		}
		path := filepath.Join(dir, name+"-"+c.SHA256[:8]+ext)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return fmt.Errorf("save audio: %w", err)
		}
		c.File = path
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), r.JSON(), 0o644); err != nil {
		return fmt.Errorf("save audio: %w", err)
	}
	return nil
}

// wav wraps 16-bit PCM in a RIFF header.
func wav(c tap.Clip) []byte {
	le := binary.LittleEndian
	out := append([]byte("RIFF"), le.AppendUint32(nil, uint32(36+len(c.Data)))...)
	out = append(out, "WAVEfmt "...)
	out = le.AppendUint32(out, 16)
	out = le.AppendUint16(out, 1) // PCM
	out = le.AppendUint16(out, uint16(c.Channels))
	out = le.AppendUint32(out, uint32(c.SampleRate))
	out = le.AppendUint32(out, uint32(c.SampleRate*c.Channels*2))
	out = le.AppendUint16(out, uint16(c.Channels*2))
	out = le.AppendUint16(out, 16)
	out = append(out, "data"...)
	out = le.AppendUint32(out, uint32(len(c.Data)))
	return append(out, c.Data...)
}
