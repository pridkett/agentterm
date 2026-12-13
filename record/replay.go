package record

import (
	"errors"
	"image"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pridkett/agentterm/audio"
	"github.com/pridkett/agentterm/session"
	"github.com/pridkett/agentterm/term"
)

// Player replays a cast into a terminal, event by event.
type Player struct {
	T      *term.Terminal
	Header Header
	Events []Event
	next   int
	tr     *feed
	clock  atomic.Int64 // replay time in microseconds
}

// feed is a transport whose Read hands out recorded output one chunk at a
// time. The session calls Read again only after feeding the previous chunk
// to the emulator, so waiting for that call is a barrier.
type feed struct {
	data  chan []byte
	ready chan struct{}
	done  chan struct{}
	once  sync.Once
	rest  []byte
}

func (f *feed) Read(p []byte) (int, error) {
	if len(f.rest) == 0 {
		select {
		case f.ready <- struct{}{}:
		case <-f.done:
			return 0, io.EOF
		}
		select {
		case f.rest = <-f.data:
		case <-f.done:
			return 0, io.EOF
		}
	}
	n := copy(p, f.rest)
	f.rest = f.rest[n:]
	return n, nil
}

func (f *feed) Write(p []byte) (int, error)        { return len(p), nil } // replies go nowhere
func (f *feed) Resize(int, int, image.Point) error { return nil }
func (f *feed) Close() error                       { f.once.Do(func() { close(f.done) }); return nil }
func (f *feed) Wait() (session.Exit, error)        { <-f.done; return session.Exit{}, nil }
func (f *feed) send(b []byte)                      { <-f.ready; f.data <- b }
func (f *feed) barrier()                           { <-f.ready; f.ready <- struct{}{} }

// NewPlayer starts a terminal sized from the header, ready to replay.
// Kitty graphics commands are stored and drawn when the profile is kitty
// (the default), but never answered.
func NewPlayer(h Header, events []Event, o term.Options) (*Player, error) {
	f := &feed{data: make(chan []byte), ready: make(chan struct{}, 1), done: make(chan struct{})}
	o.Transport, o.Argv = f, nil
	o.Cols, o.Rows = h.Width, h.Height
	if h.AgentTerm != nil {
		o.CellSize = image.Pt(h.AgentTerm.CellWidth, h.AgentTerm.CellHeight)
		if o.Profile == "" && h.AgentTerm.Profile != "" {
			o.Profile = term.Profile(h.AgentTerm.Profile)
		}
		if o.Audio == "" {
			o.Audio = audio.Mode(h.AgentTerm.Audio)
		}
	}
	t, err := term.Start(o)
	if err != nil {
		return nil, err
	}
	p := &Player{T: t, Header: h, Events: events, tr: f}
	// Kitty animations play on the recording's clock, so a frame taken at
	// --at shows what a person saw then, however fast the replay runs.
	base := time.Unix(h.Timestamp, 0)
	t.SetClock(func() time.Time { return base.Add(time.Duration(p.clock.Load()) * time.Microsecond) })
	return p, nil
}

// Close stops the terminal.
func (p *Player) Close() error {
	p.tr.Close()
	return p.T.Close()
}

// Time is the time of the last event played.
func (p *Player) Time() float64 {
	if p.next == 0 {
		return 0
	}
	return p.Events[p.next-1].Time
}

// Done reports whether every event has been played.
func (p *Player) Done() bool { return p.next >= len(p.Events) }

// Until plays every event at or before t seconds and returns once the
// emulator has taken them in.
func (p *Player) Until(t float64) error {
	for p.next < len(p.Events) && p.Events[p.next].Time <= t {
		if err := p.Step(); err != nil {
			return err
		}
	}
	p.setClock(t)
	return nil
}

func (p *Player) setClock(seconds float64) { p.clock.Store(int64(seconds * 1e6)) }

// Step plays one event.
func (p *Player) Step() error {
	if p.Done() {
		return io.EOF
	}
	e := p.Events[p.next]
	p.next++
	p.setClock(e.Time)
	switch e.Code {
	case "o":
		p.tr.send([]byte(e.Data))
		p.tr.barrier()
	case "r":
		if cols, rows, ok := Size(e); ok {
			return p.T.Resize(cols, rows, image.Point{})
		}
	case "m":
		if cell, ok := CellSize(e); ok {
			s, err := p.T.Snapshot(term.SnapshotOptions{})
			if err != nil {
				return err
			}
			return p.T.Resize(s.Cols, s.Rows, cell)
		}
	}
	return nil
}

// Markers lists the times and labels of markers that are not cell sizes.
func Markers(events []Event) []Event {
	var out []Event
	for _, e := range events {
		if _, cell := CellSize(e); e.Code == "m" && !cell {
			out = append(out, e)
		}
	}
	return out
}

// ErrNoEvents is returned for a cast without output.
var ErrNoEvents = errors.New("record: the cast has no events")
