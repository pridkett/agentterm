// Package record writes terminal sessions as asciicast v2 files (the
// asciinema format) and replays them through agentterm's emulator, so a bug
// seen once can be looked at again frame by frame, Kitty images included.
//
// Output is recorded as "o" events, input sent to the program as "i" and
// window size changes as "r". A cell size change, which asciicast has no
// event for, is a marker ("m") whose data is "cell WxH"; the header's
// agentterm field holds the starting cell size.
package record

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Header is the first line of a cast.
type Header struct {
	Version   int               `json:"version"`
	Width     int               `json:"width"`
	Height    int               `json:"height"`
	Timestamp int64             `json:"timestamp,omitempty"`
	Command   string            `json:"command,omitempty"`
	Title     string            `json:"title,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	AgentTerm *Extra            `json:"agentterm,omitempty"`
}

// Extra is agentterm's part of the header.
type Extra struct {
	CellWidth  int    `json:"cell_width"`
	CellHeight int    `json:"cell_height"`
	Profile    string `json:"profile,omitempty"`
	Audio      string `json:"audio,omitempty"` // how audio queries were answered
}

// Event is one line after the header.
type Event struct {
	Time float64 // seconds since the start
	Code string  // o, i, r or m
	Data string
}

// Recorder writes a cast. It is safe for concurrent use.
type Recorder struct {
	mu    sync.Mutex
	w     *bufio.Writer
	c     io.Closer
	start time.Time
	carry []byte // an incomplete UTF-8 sequence held for the next output
	err   error
}

// New writes the header and returns a recorder. If w is an io.Closer, Close
// closes it.
func New(w io.Writer, h Header) (*Recorder, error) {
	h.Version = 2
	if h.Timestamp == 0 {
		h.Timestamp = time.Now().Unix()
	}
	r := &Recorder{w: bufio.NewWriter(w), start: time.Now()}
	if c, ok := w.(io.Closer); ok {
		r.c = c
	}
	b, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	r.w.Write(append(b, '\n'))
	return r, r.w.Flush()
}

func (r *Recorder) event(code, data string) {
	line, _ := json.Marshal([]any{roundTime(time.Since(r.start)), code, data})
	if _, err := r.w.Write(append(line, '\n')); err != nil && r.err == nil {
		r.err = err
	}
	if err := r.w.Flush(); err != nil && r.err == nil {
		r.err = err
	}
}

func roundTime(d time.Duration) float64 {
	return float64(d.Microseconds()) / 1e6
}

// Write records program output. A UTF-8 sequence split across writes is
// held back until it is complete; bytes that are not UTF-8 are recorded as
// U+FFFD, since a cast holds text.
func (r *Recorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	buf := append(r.carry, p...)
	cut := len(buf)
	// Hold back a trailing partial rune (at most 3 bytes).
	for i := 1; i <= 3 && i <= len(buf); i++ {
		b := buf[len(buf)-i]
		if b < 0x80 {
			break
		}
		if utf8.RuneStart(b) {
			if !utf8.FullRune(buf[len(buf)-i:]) {
				cut = len(buf) - i
			}
			break
		}
	}
	r.carry = append([]byte(nil), buf[cut:]...)
	if cut > 0 {
		r.event("o", strings.ToValidUTF8(string(buf[:cut]), "�"))
	}
	return len(p), nil
}

// Input records bytes sent to the program.
func (r *Recorder) Input(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.event("i", strings.ToValidUTF8(string(p), "�"))
}

// Resize records a window size, and a cell size marker when it changed.
func (r *Recorder) Resize(cols, rows int, cell image.Point) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.event("r", fmt.Sprintf("%dx%d", cols, rows))
	if cell.X > 0 && cell.Y > 0 {
		r.event("m", fmt.Sprintf("cell %dx%d", cell.X, cell.Y))
	}
}

// Mark records a marker, such as a note from the agent.
func (r *Recorder) Mark(label string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.event("m", label)
}

// Close flushes held bytes and closes the underlying writer.
func (r *Recorder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.carry) > 0 {
		r.event("o", strings.ToValidUTF8(string(r.carry), "�"))
		r.carry = nil
	}
	if r.c != nil {
		if err := r.c.Close(); err != nil && r.err == nil {
			r.err = err
		}
	}
	return r.err
}

// Read parses a cast.
func Read(rd io.Reader) (Header, []Event, error) {
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 64*1024), 64*1024*1024)
	var h Header
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return h, nil, err
		}
		return h, nil, errors.New("record: empty cast")
	}
	if err := json.Unmarshal(sc.Bytes(), &h); err != nil {
		return h, nil, fmt.Errorf("record: header: %w", err)
	}
	if h.Version != 2 {
		return h, nil, fmt.Errorf("record: asciicast version %d, want 2", h.Version)
	}
	var events []Event
	line := 1
	for sc.Scan() {
		line++
		if len(strings.TrimSpace(sc.Text())) == 0 {
			continue
		}
		var raw []json.RawMessage
		if err := json.Unmarshal(sc.Bytes(), &raw); err != nil || len(raw) != 3 {
			return h, events, fmt.Errorf("record: line %d is not [time, code, data]", line)
		}
		var e Event
		if json.Unmarshal(raw[0], &e.Time) != nil || json.Unmarshal(raw[1], &e.Code) != nil || json.Unmarshal(raw[2], &e.Data) != nil {
			return h, events, fmt.Errorf("record: line %d is not [time, code, data]", line)
		}
		events = append(events, e)
	}
	return h, events, sc.Err()
}

// CellSize reads a "cell WxH" marker.
func CellSize(e Event) (image.Point, bool) {
	var p image.Point
	if e.Code != "m" {
		return p, false
	}
	if _, err := fmt.Sscanf(e.Data, "cell %dx%d", &p.X, &p.Y); err != nil || p.X < 1 || p.Y < 1 {
		return p, false
	}
	return p, true
}

// Size reads an "r" event's "COLSxROWS".
func Size(e Event) (cols, rows int, ok bool) {
	if e.Code != "r" {
		return 0, 0, false
	}
	if _, err := fmt.Sscanf(e.Data, "%dx%d", &cols, &rows); err != nil || cols < 1 || rows < 1 {
		return 0, 0, false
	}
	return cols, rows, true
}
