// Package audio captures the sound a terminal program plays with the
// Terminal Audio Protocol (TAP, "ESC _ A" sequences), so a test can check
// which sounds played, when, on which bus and how loud, and can save the
// clips to files. Nothing is sent to a speaker and nothing is decoded.
//
// It implements the complete-clip profile in bbs-common/tap, with the
// rg-mix-1 extension's music bus, and holds programs to the limits
// Renegade's browser terminal enforces. A clip that terminal would drop
// silently is reported here as an error.
//
// Programs choose clip IDs at random, so sounds are identified by their
// content: by the name of a matching file (see LoadNames), or by SHA-256.
//
// A Store is not safe for concurrent use; the session serializes access.
package audio

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pridkett/bbs-common/tap"
)

// Mode says how the terminal answers a program that asks about audio.
// Commands are logged in every mode.
type Mode string

const (
	// Off never answers, like a terminal without audio. A program that
	// probes first stays silent.
	Off Mode = "off"
	// Clips answers with the complete-clip profile: effects only.
	Clips Mode = "clips"
	// Mix also offers the rg-mix-1 extension: a music bus and fades.
	Mix Mode = "mix"
)

// Valid reports whether m is a known mode; "" means Off.
func (m Mode) Valid() error {
	switch m {
	case "", Off, Clips, Mix:
		return nil
	}
	return fmt.Errorf("unknown audio mode %q (choose off, clips or mix)", string(m))
}

// Limits of Renegade's browser terminal.
const (
	MaxClips       = 128
	MaxEffectBytes = 32 << 20  // decoded, 32-bit float samples
	MaxMusicBytes  = 160 << 20 // decoded
	maxChunk       = 4096      // base64 characters
	maxEvents      = 10000
	maxArchive     = 256 << 20 // encoded clip bytes kept for saving
)

// Bus names.
const (
	Effects = "effects"
	Music   = "music"
)

// Event is one audio command and its outcome. The chunks of an upload are
// one event, logged when the upload completes or fails.
type Event struct {
	Seq    int       `json:"seq"` // from 1
	Time   time.Time `json:"time"`
	At     float64   `json:"at"`              // seconds since the terminal started
	Action string    `json:"action"`          // upload, play, adjust, pause, stop, delete, query or reset
	ID     uint32    `json:"id,omitempty"`    // the program's clip ID
	Sound  string    `json:"sound,omitempty"` // file name, or sha:XXXXXXXXXXXX
	SHA256 string    `json:"sha256,omitempty"`
	Bus    string    `json:"bus,omitempty"`
	Volume int       `json:"volume"` // 0-100, for play and adjust
	Loops  int       `json:"loops"`  // extra plays; -1 loops until stopped
	FadeMS int       `json:"fade_ms,omitempty"`
	Detail string    `json:"detail,omitempty"`
	Result string    `json:"result"` // "OK", "unanswered", or an error such as "ENOENT:..."
}

// Failed reports whether the command was refused.
func (e Event) Failed() bool { return strings.HasPrefix(e.Result, "E") }

// Played reports whether the event started a sound.
func (e Event) Played() bool { return e.Action == "play" && !e.Failed() }

// Matches reports whether the event's sound fits a pattern: "any",
// "bus:effects", "bus:music", a sound name (or its last path element), or at
// least 8 hex digits of its SHA-256, optionally after "sha:".
func (e Event) Matches(pattern string) bool {
	if bus, ok := strings.CutPrefix(pattern, "bus:"); ok {
		return e.Bus == bus
	}
	return pattern == "any" || matches(e.Sound, e.SHA256, pattern)
}

func matches(sound, sha, pattern string) bool {
	if pattern == "" {
		return false
	}
	if sound == pattern || strings.HasSuffix(sound, "/"+pattern) {
		return true
	}
	hash := strings.TrimPrefix(pattern, "sha:")
	return hashPattern.MatchString(hash) && strings.HasPrefix(sha, hash)
}

var hashPattern = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// clip is the content of an upload, kept after the program deletes it.
type clip struct {
	tap.Clip
	sha, sound string
	length     time.Duration
	bus        string
	plays      int
	dropped    bool // the data was not kept: the archive is full
}

// held is a clip the terminal holds under a program's ID.
type held struct {
	id      uint32
	bus     string
	clip    *clip
	decoded int
	resume  time.Duration // where a paused clip continues
}

type stream struct {
	h       *held
	started time.Time // when sample zero of the first pass played
	volume  int
	loops   int
}

// transfer is an upload in progress. A failed one swallows its remaining
// chunks, so one bad upload is one event.
type transfer struct {
	format         string
	rate, channels int
	bus            string
	autoplay       bool
	data           []byte
	failed         bool
}

// Store follows the program's audio commands.
type Store struct {
	mode      Mode
	names     Names
	held      map[uint32]*held
	receiving map[uint32]*transfer
	clips     []*clip
	archived  int
	playing   map[string]*stream
	events    []Event
	dropped   int
	seq       int
	errors    int
	now       func() time.Time
	start     time.Time
}

// NewStore returns an empty store. names may be nil.
func NewStore(mode Mode, names Names) *Store {
	if mode == "" {
		mode = Off
	}
	s := &Store{mode: mode, names: names}
	s.clear()
	s.SetClock(nil)
	return s
}

func (s *Store) clear() {
	s.held = map[uint32]*held{}
	s.receiving = map[uint32]*transfer{}
	s.playing = map[string]*stream{}
}

// SetClock sets the clock events are stamped with, and restarts Event.At
// from its current time; nil restores the wall clock.
func (s *Store) SetClock(now func() time.Time) {
	if now == nil {
		now = time.Now
	}
	s.now, s.start = now, now()
}

// Seq is the number of the last event.
func (s *Store) Seq() int { return s.seq }

// Plays returns the sounds that started after event seq and fit pattern.
func (s *Store) Plays(after int, pattern string) []Event {
	return plays(s.events, after, pattern)
}

func plays(events []Event, after int, pattern string) []Event {
	var out []Event
	for _, e := range events {
		if e.Seq > after && e.Played() && e.Matches(pattern) {
			out = append(out, e)
		}
	}
	return out
}

func (s *Store) log(e Event) {
	s.seq++
	e.Seq, e.Time = s.seq, s.now()
	e.At = e.Time.Sub(s.start).Seconds()
	if e.Failed() {
		s.errors++
	}
	if len(s.events) >= maxEvents {
		drop := maxEvents / 10
		s.events = slices.Delete(s.events, 0, drop)
		s.dropped += drop
	}
	s.events = append(s.events, e)
}

// APC handles one APC string from the emulator, answering through reply.
// Strings that are not audio commands are ignored.
func (s *Store) APC(reply func(string), data []byte) {
	if len(data) == 0 || data[0] != 'A' {
		return
	}
	control, payload, _ := strings.Cut(string(data[1:]), ";")
	keys, err := parseKeys(control)
	id, idErr := number(keys, 'i', 0, 1<<32-1)
	if err == nil {
		err = idErr
	}
	var extra string
	if err != nil {
		s.log(Event{Action: actionName(keys['a']), ID: uint32(id), Result: err.Error()})
	} else {
		switch keys['a'] {
		case "t":
			err = s.upload(uint32(id), keys, payload)
		case "p":
			err = s.playback(uint32(id), keys)
		case "d":
			err = s.delete(uint32(id), keys)
		case "q":
			extra, err = s.query(uint32(id), keys)
		default:
			err = fmt.Errorf("EINVAL:unknown action a=%s", keys['a'])
			s.log(Event{Action: actionName(keys['a']), ID: uint32(id), Result: err.Error()})
		}
	}
	if s.mode == Off || keys['q'] == "2" || keys['q'] == "1" && err == nil {
		return
	}
	head := "a=" + keys['a']
	if keys['i'] != "" {
		head += ",i=" + keys['i']
	}
	result := "OK" + extra
	if err != nil {
		result = err.Error()
	}
	reply("\x1b_A" + head + ";" + result + "\x1b\\")
}

func actionName(a string) string {
	switch a {
	case "t":
		return "upload"
	case "p":
		return "play"
	case "d":
		return "delete"
	case "q":
		return "query"
	}
	return "unknown"
}

// The keys each command may carry. Others are refused, as the browser
// terminal does, so a program that relies on them is noticed.
const (
	firstKeys    = "aimqtsrcPb"
	chunkKeys    = "aimq"
	playbackKeys = "aipkvLFq"
)

func only(keys map[byte]string, allowed string) error {
	var extra []string
	for k := range keys {
		if strings.IndexByte(allowed, k) < 0 {
			extra = append(extra, string(k)+"="+keys[k])
		}
	}
	if len(extra) == 0 {
		return nil
	}
	slices.Sort(extra)
	return fmt.Errorf("EUNSUPPORTED:%s is not in the %s profile for a=%s", strings.Join(extra, ","), tap.ClipProfile, keys['a'])
}

func (s *Store) upload(id uint32, keys map[byte]string, payload string) error {
	t := s.receiving[id]
	fail := func(err error) error {
		if t == nil || !t.failed {
			e := Event{Action: "upload", ID: id, Result: err.Error()}
			if t != nil {
				e.Bus, e.Detail = t.bus, fmt.Sprintf("%s, %d bytes received", t.format, len(t.data))
			}
			s.log(e)
		}
		delete(s.receiving, id)
		if keys['m'] == "1" {
			s.receiving[id] = &transfer{failed: true}
		}
		return err
	}
	if id == 0 {
		return fail(fmt.Errorf("EINVAL:a=t needs a clip ID from 1 (i=)"))
	}
	if only(keys, chunkKeys) != nil { // a first chunk describes the clip
		if t != nil && !t.failed {
			s.log(Event{Action: "upload", ID: id, Bus: t.bus, Detail: fmt.Sprintf("%s, %d bytes received", t.format, len(t.data)),
				Result: "EINVAL:a new upload began before this one's last chunk (m=0)"})
		}
		t = nil
		delete(s.receiving, id)
		var err error
		if t, err = s.begin(keys); err != nil {
			t = nil
			return fail(err)
		}
		s.remove(id)
		s.receiving[id] = t
	} else if t == nil {
		return fail(fmt.Errorf("EINVAL:a chunk arrived for i=%d, but no upload is in progress", id))
	} else if t.failed {
		return fail(fmt.Errorf("EINVAL:an earlier chunk of this upload was refused"))
	}
	if keys['m'] != "0" && keys['m'] != "1" {
		return fail(fmt.Errorf("EINVAL:a=t needs m=0 or m=1, got %q", keys['m']))
	}
	more := keys['m'] == "1"
	chunk, err := base64.StdEncoding.Strict().DecodeString(payload)
	switch {
	case len(payload) > maxChunk:
		return fail(fmt.Errorf("EINVAL:a chunk holds %d base64 characters, more than %d", len(payload), maxChunk))
	case err != nil:
		return fail(fmt.Errorf("EINVAL:a chunk is not valid base64: %v", err))
	case more && (payload == "" || strings.Contains(payload, "=")):
		return fail(fmt.Errorf("EINVAL:only the last chunk (m=0) may be empty or padded"))
	}
	t.data = append(t.data, chunk...)
	if limit := clipLimit(t.bus); len(t.data) > limit {
		return fail(fmt.Errorf("ENOSPC:the clip is larger than the %s bus's %d bytes", t.bus, limit))
	}
	if more {
		return nil
	}
	c, err := t.finish()
	if err != nil {
		return fail(err)
	}
	h := &held{id: id, bus: t.bus, clip: c, decoded: int(c.length.Seconds()*48000) * c.Channels * 4}
	if err := s.room(h); err != nil {
		return fail(err)
	}
	delete(s.receiving, id)
	h.clip = s.archive(c)
	s.held[id] = h
	s.log(s.event("upload", h, describe(h.clip)))
	if t.autoplay {
		s.play(h, 100, 0, 0, "autoplay (P=1)")
	}
	return nil
}

func clipLimit(bus string) int {
	if bus == Music {
		return tap.MaxMusicBytes
	}
	return tap.MaxClipBytes
}

// begin checks the first chunk's description of the clip.
func (s *Store) begin(keys map[byte]string) (*transfer, error) {
	if err := only(keys, firstKeys); err != nil {
		return nil, err
	}
	t := &transfer{format: keys['s'], bus: Effects}
	if medium := keys['t']; medium != "" && medium != "d" {
		return nil, fmt.Errorf("EUNSUPPORTED:t=%s; only inline data (t=d) is supported", medium)
	}
	if t.format != tap.Opus && t.format != tap.PCM {
		return nil, fmt.Errorf("EUNSUPPORTED:format s=%s; use %s or %s", t.format, tap.Opus, tap.PCM)
	}
	t.rate, _ = strconv.Atoi(keys['r'])
	if t.rate != 48000 && !(t.format == tap.PCM && t.rate == 44100) {
		return nil, fmt.Errorf("EUNSUPPORTED:sample rate r=%s for %s", keys['r'], t.format)
	}
	t.channels, _ = strconv.Atoi(keys['c'])
	if t.channels != 1 && t.channels != 2 {
		return nil, fmt.Errorf("EUNSUPPORTED:channels c=%s; use 1 or 2", keys['c'])
	}
	switch keys['b'] {
	case "", "0":
	case "1":
		if s.mode == Clips {
			return nil, fmt.Errorf("EUNSUPPORTED:b=1 needs the %s extension, which this terminal did not offer", tap.MixExtension)
		}
		if t.format != tap.Opus {
			return nil, fmt.Errorf("EUNSUPPORTED:the music bus takes only %s", tap.Opus)
		}
		t.bus = Music
	default:
		return nil, fmt.Errorf("EINVAL:bus b=%s; use 0 (effects) or 1 (music)", keys['b'])
	}
	switch keys['P'] {
	case "", "1":
		t.autoplay = true // TAP's default
	case "0":
	default:
		return nil, fmt.Errorf("EINVAL:autoplay P=%s; use 0 or 1", keys['P'])
	}
	return t, nil
}

// finish checks a complete clip.
func (t *transfer) finish() (*clip, error) {
	c := &clip{bus: t.bus, Clip: tap.Clip{Format: t.format, SampleRate: t.rate, Channels: t.channels, Data: t.data}}
	if len(t.data) == 0 {
		return nil, fmt.Errorf("EINVAL:the clip is empty")
	}
	if t.format == tap.PCM {
		frame := 2 * t.channels
		if len(t.data)%frame != 0 {
			return nil, fmt.Errorf("EINVAL:%d bytes is not a whole number of %d-byte PCM frames", len(t.data), frame)
		}
		c.length = time.Duration(len(t.data)/frame) * time.Second / time.Duration(t.rate)
	} else {
		channels, length, err := tap.OpusInfo(t.data)
		if err != nil {
			return nil, fmt.Errorf("EINVAL:%v", err)
		}
		if channels != t.channels {
			return nil, fmt.Errorf("EINVAL:the file has %d channel(s) but the upload says c=%d", channels, t.channels)
		}
		c.length = length
	}
	limit := tap.MaxCueLength
	if t.bus == Music {
		limit = tap.MaxMusicSeconds * time.Second
	}
	if c.length > limit {
		return nil, fmt.Errorf("EINVAL:the clip lasts %v; the %s bus takes at most %v", c.length.Round(time.Millisecond), t.bus, limit)
	}
	sum := sha256.Sum256(t.data)
	c.sha = hex.EncodeToString(sum[:])
	return c, nil
}

// room checks the terminal's storage limits.
func (s *Store) room(h *held) error {
	if len(s.held) >= MaxClips {
		return fmt.Errorf("ENOSPC:the terminal already holds %d clips", MaxClips)
	}
	limit, used := MaxEffectBytes, h.decoded
	if h.bus == Music {
		limit = MaxMusicBytes
	}
	for _, other := range s.held {
		if other.bus == h.bus {
			used += other.decoded
		}
	}
	if used > limit {
		return fmt.Errorf("ENOSPC:the %s bus would hold %d decoded bytes, more than %d", h.bus, used, limit)
	}
	return nil
}

// archive keeps the clip's content for Report, once per distinct content.
func (s *Store) archive(c *clip) *clip {
	for _, old := range s.clips {
		if old.sha == c.sha {
			return old
		}
	}
	if c.sound = s.names[c.sha]; c.sound == "" {
		c.sound = "sha:" + c.sha[:12]
	}
	if s.archived+len(c.Data) > maxArchive {
		c.Data, c.dropped = nil, true
	}
	s.archived += len(c.Data)
	s.clips = append(s.clips, c)
	return c
}

func describe(c *clip) string {
	return fmt.Sprintf("%s %d Hz, %d ch, %v", c.Format, c.SampleRate, c.Channels, c.length.Round(time.Millisecond))
}

func (s *Store) event(action string, h *held, detail string) Event {
	return Event{Action: action, ID: h.id, Sound: h.clip.sound, SHA256: h.clip.sha, Bus: h.bus, Detail: detail, Result: "OK"}
}

func (s *Store) playback(id uint32, keys map[byte]string) error {
	action := "play"
	switch keys['p'] {
	case "2":
		action = "pause"
	case "3":
		action = "stop"
	case "":
		action = "adjust"
	}
	h := s.held[id]
	fail := func(err error) error {
		e := Event{Action: action, ID: id, Result: err.Error()}
		if h != nil {
			e = s.event(action, h, "")
			e.Result = err.Error()
		}
		s.log(e)
		return err
	}
	if err := only(keys, playbackKeys); err != nil {
		return fail(err)
	}
	if p := keys['p']; p != "" && p != "1" && p != "2" && p != "3" {
		return fail(fmt.Errorf("EINVAL:playback state p=%s; use 1 (play), 2 (pause) or 3 (stop)", p))
	}
	volume, err := number(keys, 'v', 100, 100)
	if err != nil {
		return fail(err)
	}
	loops64, err := number(keys, 'L', 0, 1<<32-1)
	if err != nil {
		return fail(err)
	}
	loops := int(loops64)
	if loops64 == 1<<32-1 {
		loops = tap.Forever
	}
	fade, err := number(keys, 'F', 0, uint64(tap.MaxFade.Milliseconds()))
	if err != nil {
		return fail(err)
	}
	if keys['F'] != "" && s.mode == Clips {
		return fail(fmt.Errorf("EUNSUPPORTED:fades (F) need the %s extension, which this terminal did not offer", tap.MixExtension))
	}
	if k := keys['k']; k != "" && (k != "0" || action != "play") {
		return fail(fmt.Errorf("EUNSUPPORTED:seek k=%s; only k=0 with p=1 (restart) is supported", k))
	}
	if h == nil {
		if t := s.receiving[id]; t != nil && !t.failed {
			return fail(fmt.Errorf("EINVAL:clip %d is still uploading", id))
		}
		return fail(fmt.Errorf("ENOENT:no clip %d; it was never uploaded, was refused, or was deleted", id))
	}
	current := s.current(h.bus)
	if current != nil && current.h != h {
		current = nil
	}
	if action == "play" && (current == nil || keys['k'] == "0") {
		s.play(h, int(volume), loops, int(fade), "")
		return nil
	}
	e := s.event(action, h, "")
	e.FadeMS = int(fade)
	switch {
	case current == nil:
		e.Detail = "was not playing, so nothing changed"
		e.Volume, e.Loops = int(volume), loops
	case action == "pause" || action == "stop":
		h.resume = 0
		if action == "pause" {
			h.resume = current.position(s.now())
		}
		e.Detail = fmt.Sprintf("at %v", current.position(s.now()).Round(time.Millisecond))
		delete(s.playing, h.bus)
	default: // a change to the playing clip
		if action == "play" {
			e.Action, e.Detail = "adjust", "already playing"
		}
		if keys['v'] != "" {
			current.volume = int(volume)
		}
		if keys['L'] != "" {
			current.loops = loops
		}
		e.Volume, e.Loops = current.volume, current.loops
	}
	if action == "stop" {
		h.resume = 0
	}
	s.log(e)
	return nil
}

// play starts h on its bus, replacing what plays there. Volume and loops
// not given are 100 and 0, as in the browser terminal.
func (s *Store) play(h *held, volume, loops, fade int, detail string) {
	var notes []string
	if detail != "" {
		notes = append(notes, detail)
	}
	if old := s.current(h.bus); old != nil {
		if old.h == h {
			notes = append(notes, "restarted")
			h.resume = 0
		} else {
			notes = append(notes, "replaces "+old.h.clip.sound)
		}
	}
	if h.resume > 0 {
		notes = append(notes, fmt.Sprintf("resumed at %v", h.resume.Round(time.Millisecond)))
	}
	s.playing[h.bus] = &stream{h: h, started: s.now().Add(-h.resume), volume: volume, loops: loops}
	h.resume = 0
	h.clip.plays++
	e := s.event("play", h, strings.Join(notes, ", "))
	e.Volume, e.Loops, e.FadeMS = volume, loops, fade
	s.log(e)
}

// position is how far into its clip the stream is.
func (st *stream) position(now time.Time) time.Duration {
	return max(now.Sub(st.started), 0) % max(st.h.clip.length, 1)
}

// current returns what plays on a bus, or nil once it has ended.
func (s *Store) current(bus string) *stream {
	st := s.playing[bus]
	if st != nil && st.loops != tap.Forever &&
		s.now().Sub(st.started).Seconds() >= st.h.clip.length.Seconds()*float64(st.loops+1) {
		delete(s.playing, bus)
		return nil
	}
	return st
}

func (s *Store) remove(id uint32) {
	h := s.held[id]
	if h == nil {
		return
	}
	if st := s.playing[h.bus]; st != nil && st.h == h {
		delete(s.playing, h.bus)
	}
	delete(s.held, id)
}

func (s *Store) delete(id uint32, keys map[byte]string) error {
	e := Event{Action: "delete", ID: id, Result: "OK"}
	var err error
	if err = only(keys, "aiq"); err == nil {
		switch h := s.held[id]; {
		case keys['i'] == "":
			err = fmt.Errorf("EINVAL:a=d needs a clip ID (i=), or i=0 for all")
		case id == 0:
			e.Detail = fmt.Sprintf("all %d clip(s)", len(s.held))
			s.clear()
		case h != nil:
			e = s.event("delete", h, "")
			s.remove(id)
		case s.receiving[id] != nil:
			e.Detail = "an unfinished upload"
			delete(s.receiving, id)
		default:
			err = fmt.Errorf("ENOENT:no clip %d to delete", id)
		}
	}
	if err != nil {
		e.Result = err.Error()
	}
	s.log(e)
	return err
}

func (s *Store) query(id uint32, keys map[byte]string) (string, error) {
	e := Event{Action: "query", ID: id, Detail: "capabilities", Result: "OK"}
	extra := ";V=1,r=44100|48000,c=1|2,s=" + tap.Opus + "|" + tap.PCM
	if s.mode == Mix {
		extra += ",x=" + tap.MixExtension
	}
	var err error
	if keys['t'] != "" {
		e.Detail = "transport t=" + keys['t']
		err = fmt.Errorf("EIO:only inline data (t=d) is supported")
	} else if id != 0 {
		e.Detail = "clip state"
		if h := s.held[id]; h == nil {
			err = fmt.Errorf("ENOENT:no clip %d", id)
		} else {
			e = s.event("query", h, "clip state")
			extra = s.state(h)
		}
	}
	if err != nil {
		e.Result = err.Error()
	} else if s.mode == Off {
		e.Result = "unanswered"
	}
	s.log(e)
	return extra, err
}

func (s *Store) state(h *held) string {
	p, volume, loops, position := 3, 100, uint32(0), h.resume
	if position > 0 {
		p = 2
	}
	if st := s.current(h.bus); st != nil && st.h == h {
		p, volume, loops, position = 1, st.volume, uint32(st.loops), st.position(s.now())
	}
	c := h.clip
	return fmt.Sprintf(";p=%d,v=%d,k=%d,K=%d,m=0,s=%s,r=%d,c=%d,L=%d",
		p, volume, position.Milliseconds(), c.length.Milliseconds(), c.Format, c.SampleRate, c.Channels, loops)
}

// Reset frees every clip, as a terminal reset does.
func (s *Store) Reset() {
	if n := len(s.held); n > 0 {
		s.log(Event{Action: "reset", Detail: fmt.Sprintf("terminal reset freed %d clip(s)", n), Result: "OK"})
	}
	s.clear()
}

func parseKeys(control string) (map[byte]string, error) {
	keys := map[byte]string{}
	var err error
	for _, field := range strings.Split(control, ",") {
		k, v, ok := strings.Cut(field, "=")
		if !ok || len(k) != 1 || v == "" {
			err = fmt.Errorf("EINVAL:malformed field %.40q", field)
			continue
		}
		if _, dup := keys[k[0]]; dup {
			err = fmt.Errorf("EINVAL:key %s appears twice", k)
		}
		keys[k[0]] = v
	}
	return keys, err
}

// number reads a decimal key, or def when it is absent.
func number(keys map[byte]string, k byte, def, limit uint64) (uint64, error) {
	v, ok := keys[k]
	if !ok {
		return def, nil
	}
	n, err := strconv.ParseUint(v, 10, 64)
	if err != nil || n > limit {
		return 0, fmt.Errorf("EINVAL:%c=%.20s is not a number from 0 to %d", k, v, limit)
	}
	return n, nil
}
