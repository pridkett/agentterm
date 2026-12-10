// Package session runs one terminal program and keeps its screen in a vt
// emulator. Output from the program is fed to the emulator by a reader
// goroutine; callers send input with Write, resize the window, inspect the
// screen under the session lock with Do, and wait for conditions with
// WaitFor.
//
// Start runs a local program in a pseudo-terminal. Attach runs a session
// over any Transport, such as an SSH channel or an in-memory fake in tests.
package session

import (
	"errors"
	"image"
	"io"
	"sync"
	"time"

	"github.com/pridkett/agentterm/vt"
)

// Transport is the byte pipe to a program: a local PTY, or another channel
// such as SSH.
type Transport interface {
	io.Reader // program output
	io.Writer // program input
	// Resize tells the program its window size in cells and the size of a
	// cell in pixels (for a PTY, TIOCSWINSZ with ws_xpixel = cols*cell.X
	// and ws_ypixel = rows*cell.Y, which raises SIGWINCH).
	Resize(cols, rows int, cell image.Point) error
	// Close hangs up: it stops the program and unblocks Read.
	Close() error
	// Wait blocks until the program ends.
	Wait() (Exit, error)
}

// Exit describes how a program ended.
type Exit struct {
	// Code is the exit status, or -1 when the program was killed by a signal.
	Code int
	// Signal names the signal that killed the program ("SIGKILL"), or is
	// empty when the program exited normally.
	Signal string
}

// Graphics receives the emulator's APC strings, scrolls and clears, so it
// can keep images attached to lines. Its methods run with the emulator
// locked, from inside the emulator's processing; they must not call back
// into the Session.
type Graphics interface {
	APC(t *vt.Terminal, data []byte)
	Scroll(alt bool, top, bottom, n int)
	Clear(alt, both bool)
}

// Config describes the program to run and its terminal.
type Config struct {
	// Argv is the program and its arguments. It is required and is run
	// directly, never through a shell.
	Argv []string
	// Dir is the working directory; empty means the current one.
	Dir string
	// Env holds KEY=VALUE entries added to, or overriding, the minimal
	// environment a local program starts with (see Start).
	Env []string
	// Cols and Rows are the window size in cells; the default is 80x24.
	Cols, Rows int
	// CellSize is the size of a cell in pixels; the default is 10x20.
	CellSize image.Point
	// Graphics, if set, receives APC strings, scrolls and clears.
	Graphics Graphics
	// Term is the TERM value; the default is "xterm-kitty".
	Term string
	// KillGrace is how long Close waits after SIGHUP before SIGKILL; the
	// default is 2s.
	KillGrace time.Duration
	// Output, if set, receives a copy of the program's raw output, before
	// the emulator sees it (for recording and replay). It is called from
	// the reader goroutine and should not block.
	Output io.Writer
	// ReplyDelay holds back the emulator's answers (cursor reports, device
	// attributes, Kitty graphics replies) by this long, as a slow or remote
	// terminal would, to test a program's probe timeouts.
	ReplyDelay time.Duration
}

func (c *Config) defaults() {
	if c.Cols <= 0 {
		c.Cols = 80
	}
	if c.Rows <= 0 {
		c.Rows = 24
	}
	if c.CellSize.X <= 0 || c.CellSize.Y <= 0 {
		c.CellSize = image.Pt(10, 20)
	}
	if c.Term == "" {
		c.Term = "xterm-kitty"
	}
	if c.KillGrace <= 0 {
		c.KillGrace = 2 * time.Second
	}
}

// ErrClosed is returned by Write and Resize after Close.
var ErrClosed = errors.New("session: closed")

// drainGrace bounds how long the session waits for output to drain after
// the program exits, in case a descendant still holds the terminal open.
const drainGrace = time.Second

// Session is a running program and its emulated screen. Its methods are
// safe for concurrent use.
type Session struct {
	tr         Transport
	out        io.Writer
	replyDelay time.Duration

	mu        sync.Mutex
	term      *vt.Terminal
	changed   chan struct{}
	started   time.Time
	lastOut   time.Time
	lastIn    time.Time
	exit      Exit
	exitErr   error
	exited    bool
	closed    bool
	wmu       sync.Mutex // serializes writes to the transport
	replyMu   sync.Mutex
	replies   []byte
	replyWake chan struct{}

	readerDone chan struct{}
	done       chan struct{}
	stop       chan struct{} // tells the reply writer to quit
	wg         sync.WaitGroup
	closeOnce  sync.Once
	closeErr   error
}

// Attach runs a session over t. cfg.Argv, Dir and Env are ignored; the
// transport has already started the program.
func Attach(t Transport, cfg Config) (*Session, error) {
	if t == nil {
		return nil, errors.New("session: nil transport")
	}
	cfg.defaults()
	now := time.Now()
	s := &Session{
		tr:         t,
		out:        cfg.Output,
		replyDelay: cfg.ReplyDelay,
		changed:    make(chan struct{}),
		started:    now,
		replyWake:  make(chan struct{}, 1),
		readerDone: make(chan struct{}),
		done:       make(chan struct{}),
		stop:       make(chan struct{}),
	}
	opts := vt.Options{Reply: replyWriter{s}, CellSize: cfg.CellSize}
	if g := cfg.Graphics; g != nil {
		opts.Hooks = vt.Hooks{
			// s.term is set before any output is processed.
			APC:    func(data []byte) { g.APC(s.term, data) },
			Scroll: g.Scroll,
			Clear:  g.Clear,
		}
	}
	s.term = vt.New(cfg.Cols, cfg.Rows, opts)
	s.wg.Add(3)
	go s.read()
	go s.writeReplies()
	go s.waitExit()
	return s, nil
}

// read feeds program output to the emulator until the transport ends.
func (s *Session) read() {
	defer s.wg.Done()
	defer close(s.readerDone)
	buf := make([]byte, 32*1024)
	for {
		n, err := s.tr.Read(buf)
		if n > 0 {
			if s.out != nil {
				_, _ = s.out.Write(buf[:n])
			}
			s.mu.Lock()
			_, _ = s.term.Write(buf[:n])
			s.lastOut = time.Now()
			s.broadcastLocked()
			s.mu.Unlock()
		}
		if err != nil {
			// EOF, or EIO from a PTY master once the child is gone (Linux),
			// or a closed file after Close: all mean the output has ended.
			return
		}
	}
}

// waitExit records the program's exit once its output is drained.
func (s *Session) waitExit() {
	defer s.wg.Done()
	ex, err := s.tr.Wait()
	select {
	case <-s.readerDone:
	case <-time.After(drainGrace):
		// A descendant may hold the terminal open; hang up to stop reading.
		_ = s.tr.Close()
		<-s.readerDone
	}
	s.mu.Lock()
	s.exit, s.exitErr, s.exited = ex, err, true
	close(s.done)
	s.broadcastLocked()
	s.mu.Unlock()
	close(s.stop)
}

// replyWriter queues the emulator's replies; it never blocks the reader.
type replyWriter struct{ s *Session }

func (w replyWriter) Write(p []byte) (int, error) {
	s := w.s
	s.replyMu.Lock()
	s.replies = append(s.replies, p...)
	s.replyMu.Unlock()
	select {
	case s.replyWake <- struct{}{}:
	default:
	}
	return len(p), nil
}

// writeReplies sends queued replies to the program.
func (s *Session) writeReplies() {
	defer s.wg.Done()
	for {
		select {
		case <-s.stop:
			return
		case <-s.replyWake:
		}
		if d := s.replyDelay; d > 0 {
			// Answer as a slow or distant terminal would.
			t := time.NewTimer(d)
			select {
			case <-s.stop:
				t.Stop()
				return
			case <-t.C:
			}
		}
		s.replyMu.Lock()
		p := s.replies
		s.replies = nil
		s.replyMu.Unlock()
		if len(p) > 0 {
			s.wmu.Lock()
			_, _ = s.tr.Write(p)
			s.wmu.Unlock()
		}
	}
}

func (s *Session) broadcastLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// Write sends input bytes to the program.
func (s *Session) Write(p []byte) (int, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, ErrClosed
	}
	s.lastIn = time.Now()
	s.mu.Unlock()
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.tr.Write(p)
}

// Resize changes the window size of the emulator and the program, which
// receives SIGWINCH. A zero cell keeps the current cell size.
func (s *Session) Resize(cols, rows int, cell image.Point) error {
	if cols <= 0 || rows <= 0 {
		return errors.New("session: invalid size")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	if cell.X <= 0 || cell.Y <= 0 {
		cell = s.term.CellSize()
	}
	s.term.Resize(cols, rows)
	s.term.SetCellSize(cell)
	s.broadcastLocked()
	s.mu.Unlock()
	return s.tr.Resize(cols, rows, cell)
}

// Do runs f with the emulator locked. f must not call other Session
// methods.
func (s *Session) Do(f func(t *vt.Terminal)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s.term)
}

// Text returns the screen's text.
func (s *Session) Text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.term.Text()
}

// Changed returns a channel that is closed at the next output, resize or
// exit. Call it again for the change after that.
func (s *Session) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

// LastOutput returns when the program last produced output, or the zero
// time if it has produced none.
func (s *Session) LastOutput() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastOut
}

// Done is closed when the program has exited and its output is drained.
func (s *Session) Done() <-chan struct{} { return s.done }

// Exit returns how the program ended, and whether it has.
func (s *Session) Exit() (Exit, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exit, s.exited
}

// Close hangs up: for a local program, SIGHUP to its process group, then
// SIGKILL after Config.KillGrace. It waits for the session's goroutines to
// finish. Close is idempotent.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.closeErr = s.tr.Close()
		<-s.done
		s.wg.Wait()
	})
	return s.closeErr
}
