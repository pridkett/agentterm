//go:build unix

package session

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pridkett/agentterm/vt"
)

const timeout = 10 * time.Second

// leakCheck fails the test if goroutines started during it are still
// running once it ends.
func leakCheck(t *testing.T) {
	t.Helper()
	before := runtime.NumGoroutine()
	t.Cleanup(func() {
		deadline := time.Now().Add(3 * time.Second)
		for runtime.NumGoroutine() > before {
			if time.Now().After(deadline) {
				buf := make([]byte, 1<<16)
				t.Errorf("goroutines: %d before, %d after\n%s", before, runtime.NumGoroutine(), buf[:runtime.Stack(buf, true)])
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

func start(t *testing.T, cfg Config, args ...string) *Session {
	t.Helper()
	leakCheck(t)
	argv, env := helperArgv(args...)
	cfg.Argv = argv
	cfg.Env = append(env, cfg.Env...)
	s, err := Start(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func wait(t *testing.T, s *Session, c Cond) Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	r, err := s.WaitFor(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestOutputAndInput(t *testing.T) {
	s := start(t, Config{}, "echo")
	wait(t, s, Cond{Text: "ready"})
	if _, err := s.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	r := wait(t, s, Cond{Text: "got:hello"})
	if r.Matched != "text" || r.Match != "got:hello" {
		t.Errorf("result %+v", r)
	}
	if s.LastOutput().IsZero() {
		t.Error("LastOutput is zero after output")
	}
	_, _ = s.Write([]byte("quit\n"))
	r = wait(t, s, Cond{Exit: true})
	if r.Matched != "exit" || !r.Exited {
		t.Errorf("result %+v", r)
	}
	if ex, ok := s.Exit(); !ok || ex != (Exit{}) {
		t.Errorf("exit %+v %v", ex, ok)
	}
	if !strings.Contains(s.Text(), "got:quit") {
		t.Errorf("output not drained:\n%s", s.Text())
	}
}

func TestResize(t *testing.T) {
	s := start(t, Config{}, "size")
	wait(t, s, Cond{Text: "80x24 800x480"})
	if err := s.Resize(100, 30, image.Pt(8, 16)); err != nil {
		t.Fatal(err)
	}
	wait(t, s, Cond{Regex: `size \d+: 100x30 800x480`})
	s.Do(func(term *vt.Terminal) {
		if c, r := term.Size(); c != 100 || r != 30 {
			t.Errorf("emulator size %dx%d", c, r)
		}
		if cs := term.CellSize(); cs != image.Pt(8, 16) {
			t.Errorf("cell size %v", cs)
		}
	})
	// A zero cell keeps the current cell size.
	if err := s.Resize(40, 10, image.Point{}); err != nil {
		t.Fatal(err)
	}
	wait(t, s, Cond{Regex: `size \d+: 40x10 320x160`})
}

func TestEnvironment(t *testing.T) {
	t.Setenv("AGENTTERM_SECRET", "1")
	s := start(t, Config{Cols: 90, Rows: 30, Env: []string{"EXTRA=x", "LANG=C.UTF-8"}}, "env")
	wait(t, s, Cond{Exit: true})
	text := s.Text()
	for _, want := range []string{
		"TERM=xterm-kitty", "COLORTERM=truecolor", "TERM_PROGRAM=agentterm",
		"LANG=C.UTF-8", "COLUMNS=90", "LINES=30", "EXTRA=x", `secret="",false`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func TestTermOverride(t *testing.T) {
	s := start(t, Config{Term: "xterm-256color"}, "env")
	wait(t, s, Cond{Exit: true})
	if !strings.Contains(s.Text(), "TERM=xterm-256color") {
		t.Errorf("screen:\n%s", s.Text())
	}
}

func TestExitCode(t *testing.T) {
	s := start(t, Config{}, "exit", "3")
	select {
	case <-s.Done():
	case <-time.After(timeout):
		t.Fatal("no exit")
	}
	if ex, ok := s.Exit(); !ok || ex != (Exit{Code: 3}) {
		t.Errorf("exit %+v %v", ex, ok)
	}
	if !strings.Contains(s.Text(), "bye") {
		t.Errorf("output not drained:\n%q", s.Text())
	}
}

func TestExitSignal(t *testing.T) {
	s := start(t, Config{}, "kill")
	wait(t, s, Cond{Exit: true})
	if ex, _ := s.Exit(); ex != (Exit{Code: -1, Signal: "SIGTERM"}) {
		t.Errorf("exit %+v", ex)
	}
}

func TestCloseHangsUp(t *testing.T) {
	s := start(t, Config{}, "print", "hi")
	wait(t, s, Cond{Text: "hi"})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if ex, _ := s.Exit(); ex.Signal != "SIGHUP" {
		t.Errorf("exit %+v", ex)
	}
	if _, err := s.Write([]byte("x")); !errors.Is(err, ErrClosed) {
		t.Errorf("write after close: %v", err)
	}
}

func TestCloseKillsHupIgnorer(t *testing.T) {
	s := start(t, Config{KillGrace: 200 * time.Millisecond}, "hupignore")
	wait(t, s, Cond{Text: "ignoring"})
	begin := time.Now()
	var wg sync.WaitGroup
	for range 3 { // concurrent and repeated Close is safe
		wg.Add(1)
		go func() { defer wg.Done(); _ = s.Close() }()
	}
	wg.Wait()
	if d := time.Since(begin); d < 200*time.Millisecond {
		t.Errorf("closed after %v, before the grace period", d)
	}
	if ex, _ := s.Exit(); ex.Signal != "SIGKILL" {
		t.Errorf("exit %+v", ex)
	}
	_ = s.Close()
}

func TestExitWithDescendantHoldingTerminal(t *testing.T) {
	s := start(t, Config{}, "orphan")
	r := wait(t, s, Cond{Exit: true})
	if !strings.Contains(r.Text, "parent leaving") {
		t.Errorf("screen:\n%s", r.Text)
	}
	if ex, _ := s.Exit(); ex != (Exit{}) {
		t.Errorf("exit %+v", ex)
	}
}

func TestReplies(t *testing.T) {
	s := start(t, Config{}, "dsr")
	wait(t, s, Cond{Text: `reply="\x1b[1;4R"`})
}

func TestWaitTimeout(t *testing.T) {
	s := start(t, Config{}, "print", "visible text")
	wait(t, s, Cond{Text: "visible"})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := s.WaitFor(ctx, Cond{Text: "absent"})
	var we *WaitError
	if !errors.As(err, &we) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(err.Error(), "visible text") {
		t.Errorf("error lacks screen text: %v", err)
	}
}

func TestWaitAfterExit(t *testing.T) {
	s := start(t, Config{}, "exit", "0")
	_, err := s.WaitFor(context.Background(), Cond{Text: "never"})
	if !errors.Is(err, ErrExited) || !strings.Contains(err.Error(), "bye") {
		t.Fatalf("err %v", err)
	}
	// A condition already satisfied by the final screen still succeeds.
	if r := wait(t, s, Cond{Text: "bye"}); !r.Exited {
		t.Errorf("result %+v", r)
	}
}

func TestStartErrors(t *testing.T) {
	if _, err := Start(Config{}); err == nil {
		t.Error("no error for empty argv")
	}
	if _, err := Start(Config{Argv: []string{"/nonexistent/program"}}); err == nil {
		t.Error("no error for missing program")
	}
}

// fake is an in-memory Transport.
type fake struct {
	outR *io.PipeReader
	outW *io.PipeWriter

	mu      sync.Mutex
	in      []byte
	inWake  chan struct{}
	resizes []string
	exit    chan struct{}
	once    sync.Once
}

func newFake() *fake {
	r, w := io.Pipe()
	return &fake{outR: r, outW: w, inWake: make(chan struct{}), exit: make(chan struct{})}
}

func (f *fake) Read(p []byte) (int, error) { return f.outR.Read(p) }

func (f *fake) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.in = append(f.in, p...)
	close(f.inWake)
	f.inWake = make(chan struct{})
	return len(p), nil
}

func (f *fake) Resize(cols, rows int, cell image.Point) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resizes = append(f.resizes, fmt.Sprintf("%d,%d,%d,%d", cols, rows, cell.X, cell.Y))
	return nil
}

func (f *fake) Close() error {
	f.once.Do(func() {
		close(f.exit)
		_ = f.outW.Close()
	})
	return nil
}

func (f *fake) Wait() (Exit, error) {
	<-f.exit
	return Exit{Code: 7}, nil
}

func (f *fake) send(t *testing.T, s string) {
	t.Helper()
	if _, err := f.outW.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
}

// sendAsync writes output from another goroutine, ignoring errors.
func (f *fake) sendAsync(s string) { go func() { _, _ = f.outW.Write([]byte(s)) }() }

func (f *fake) waitInput(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		f.mu.Lock()
		got, wake := string(f.in), f.inWake
		f.mu.Unlock()
		if strings.Contains(got, want) {
			return
		}
		select {
		case <-wake:
		case <-deadline:
			t.Fatalf("input %q lacks %q", got, want)
		}
	}
}

type graphics struct {
	mu      sync.Mutex
	apc     []string
	scrolls int
	clears  int
	sawTerm bool
}

func (g *graphics) APC(t *vt.Terminal, data []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.apc = append(g.apc, string(data))
	g.sawTerm = t != nil && t.Cursor().X >= 0 // the emulator is usable here
}
func (g *graphics) Scroll(alt bool, top, bottom, n int) { g.mu.Lock(); g.scrolls++; g.mu.Unlock() }
func (g *graphics) Clear(alt, both bool)                { g.mu.Lock(); g.clears++; g.mu.Unlock() }

func TestAttach(t *testing.T) {
	leakCheck(t)
	f := newFake()
	g := &graphics{}
	var rec strings.Builder
	var recMu sync.Mutex
	s, err := Attach(f, Config{Cols: 20, Rows: 3, Graphics: g, Output: writerFunc(func(p []byte) {
		recMu.Lock()
		rec.Write(p)
		recMu.Unlock()
	})})
	if err != nil {
		t.Fatal(err)
	}

	f.send(t, "hello\x1b_Gimage\x1b\\")
	wait(t, s, Cond{Text: "hello"})
	_, _ = s.Write([]byte("typed"))
	f.waitInput(t, "typed")

	// Replies are written to the transport.
	f.send(t, "\x1b[6n")
	f.waitInput(t, "\x1b[1;6R")

	f.send(t, "\r\n2\r\n3\r\n4\x1b[2J")
	wait(t, s, Cond{Gone: "hello"})

	// Changed only fires on a change after the call.
	ch := s.Changed()
	f.sendAsync("x")
	<-ch
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	_, err = s.WaitFor(ctx, Cond{Changed: true})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("changed without a change: %v", err)
	}
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
				_, _ = f.outW.Write([]byte("y"))
			}
		}
	}()
	r := wait(t, s, Cond{Changed: true})
	close(stop)
	if r.Matched != "changed" {
		t.Errorf("result %+v", r)
	}

	if err := s.Resize(30, 5, image.Pt(7, 14)); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	if strings.Join(f.resizes, ";") != "30,5,7,14" {
		t.Errorf("resizes %v", f.resizes)
	}
	f.mu.Unlock()

	r = wait(t, s, Cond{Predicate: func(term *vt.Terminal) bool {
		c, _ := term.Size()
		return c == 30
	}})
	if r.Matched != "predicate" {
		t.Errorf("result %+v", r)
	}

	g.mu.Lock()
	if len(g.apc) != 1 || g.apc[0] != "Gimage" || !g.sawTerm || g.scrolls == 0 || g.clears == 0 {
		t.Errorf("graphics %+v", g)
	}
	g.mu.Unlock()

	recMu.Lock()
	if !strings.HasPrefix(rec.String(), "hello\x1b_G") {
		t.Errorf("recorded %q", rec.String())
	}
	recMu.Unlock()

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if ex, ok := s.Exit(); !ok || ex.Code != 7 {
		t.Errorf("exit %+v %v", ex, ok)
	}
}

func TestQuiet(t *testing.T) {
	leakCheck(t)
	f := newFake()
	s, err := Attach(f, Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	f.send(t, "frame")
	r := wait(t, s, Cond{Quiet: 50 * time.Millisecond})
	if r.Matched != "quiet" || r.Waited < 40*time.Millisecond {
		t.Errorf("result %+v", r)
	}

	// Inside a synchronized update the screen is not quiet.
	f.send(t, "\x1b[?2026h")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	_, err = s.WaitFor(ctx, Cond{Quiet: 20 * time.Millisecond})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("quiet during sync output: %v", err)
	}
	f.sendAsync("\x1b[?2026l")
	if r := wait(t, s, Cond{Quiet: 20 * time.Millisecond}); r.Matched != "quiet" {
		t.Errorf("result %+v", r)
	}
}

func TestWaitInvalid(t *testing.T) {
	f := newFake()
	s, _ := Attach(f, Config{})
	defer s.Close()
	if _, err := s.WaitFor(context.Background(), Cond{}); err == nil {
		t.Error("no error for empty condition")
	}
	if _, err := s.WaitFor(context.Background(), Cond{Regex: "("}); err == nil {
		t.Error("no error for bad regex")
	}
}

type writerFunc func([]byte)

func (w writerFunc) Write(p []byte) (int, error) { w(p); return len(p), nil }
