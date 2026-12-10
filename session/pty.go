//go:build unix

package session

import (
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// Start runs cfg.Argv in a new pseudo-terminal and attaches a session to it.
//
// The program runs directly (never through a shell) as the leader of a new
// session and process group, with the PTY as its controlling terminal, so
// Close can signal the program and everything it started.
//
// It does not inherit the parent's environment. It gets PATH, HOME, USER,
// LANG (default en_US.UTF-8) and TMPDIR from the parent when set, then
// TERM (cfg.Term), COLORTERM=truecolor, TERM_PROGRAM=agentterm, COLUMNS
// and LINES, and finally cfg.Env, whose entries override any of these.
// Argv[0] is looked up in the parent's PATH.
func Start(cfg Config) (*Session, error) {
	if len(cfg.Argv) == 0 || cfg.Argv[0] == "" {
		return nil, errors.New("session: Config.Argv is required")
	}
	cfg.defaults()
	cmd := exec.Command(cfg.Argv[0], cfg.Argv[1:]...)
	if cmd.Err != nil {
		return nil, fmt.Errorf("session: %w", cmd.Err)
	}
	cmd.Dir = cfg.Dir
	cmd.Env = environ(cfg)
	master, err := pty.StartWithSize(cmd, winsize(cfg.Cols, cfg.Rows, cfg.CellSize))
	if err != nil {
		return nil, fmt.Errorf("session: start %s: %w", cfg.Argv[0], err)
	}
	if master, err = pollable(master); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("session: %w", err)
	}
	t := &ptyTransport{
		master: master,
		cmd:    cmd,
		grace:  cfg.KillGrace,
		exited: make(chan struct{}),
	}
	go t.reap()
	return Attach(t, cfg)
}

// environ builds the program's minimal environment.
func environ(cfg Config) []string {
	var env []string
	keys := map[string]int{}
	set := func(k, v string) {
		if i, ok := keys[k]; ok {
			env[i] = k + "=" + v
			return
		}
		keys[k] = len(env)
		env = append(env, k+"="+v)
	}
	for _, k := range []string{"PATH", "HOME", "USER", "LANG", "TMPDIR"} {
		if v, ok := os.LookupEnv(k); ok {
			set(k, v)
		}
	}
	if _, ok := keys["PATH"]; !ok {
		set("PATH", "/usr/local/bin:/usr/bin:/bin")
	}
	if _, ok := keys["LANG"]; !ok {
		set("LANG", "en_US.UTF-8")
	}
	set("TERM", cfg.Term)
	set("COLORTERM", "truecolor")
	set("TERM_PROGRAM", "agentterm")
	set("COLUMNS", fmt.Sprint(cfg.Cols))
	set("LINES", fmt.Sprint(cfg.Rows))
	for _, kv := range cfg.Env {
		k, v, _ := strings.Cut(kv, "=")
		set(k, v)
	}
	return env
}

// pollable returns the PTY master in non-blocking mode, so that Close
// interrupts a pending Read even while a descendant still holds the
// terminal open. (pty's Setsize calls Fd, which makes the file blocking.)
func pollable(f *os.File) (*os.File, error) {
	fd, err := unix.Dup(int(f.Fd()))
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(fd)
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), "/dev/ptmx"), nil
}

func winsize(cols, rows int, cell image.Point) *pty.Winsize {
	return &pty.Winsize{
		Cols: uint16(cols), Rows: uint16(rows),
		X: uint16(cols * cell.X), Y: uint16(rows * cell.Y),
	}
}

// ptyTransport is a program running in a local pseudo-terminal.
type ptyTransport struct {
	master *os.File
	cmd    *exec.Cmd
	grace  time.Duration

	exited  chan struct{}
	exit    Exit
	waitErr error

	closeOnce sync.Once
	closeErr  error
}

func (t *ptyTransport) Read(p []byte) (int, error) {
	n, err := t.master.Read(p)
	if errors.Is(err, syscall.EIO) {
		// Linux reports EIO on the master once the slave side is closed.
		err = io.EOF
	}
	return n, err
}

func (t *ptyTransport) Write(p []byte) (int, error) { return t.master.Write(p) }

func (t *ptyTransport) Resize(cols, rows int, cell image.Point) error {
	ws := winsize(cols, rows, cell)
	rc, err := t.master.SyscallConn() // unlike Fd, keeps the file non-blocking
	if err != nil {
		return err
	}
	var ioErr error
	err = rc.Control(func(fd uintptr) {
		ioErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{
			Row: ws.Rows, Col: ws.Cols, Xpixel: ws.X, Ypixel: ws.Y,
		})
	})
	if err != nil {
		return err
	}
	return ioErr
}

// reap waits for the program and records how it ended.
func (t *ptyTransport) reap() {
	err := t.cmd.Wait()
	st := t.cmd.ProcessState
	switch {
	case st == nil:
		t.exit, t.waitErr = Exit{Code: -1}, err
	default:
		t.exit = Exit{Code: st.ExitCode()}
		if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			t.exit = Exit{Code: -1, Signal: unix.SignalName(ws.Signal())}
			if t.exit.Signal == "" {
				t.exit.Signal = ws.Signal().String()
			}
		}
	}
	close(t.exited)
}

func (t *ptyTransport) Wait() (Exit, error) {
	<-t.exited
	return t.exit, t.waitErr
}

// Close sends SIGHUP to the program's process group, SIGKILL if it is still
// running after the grace period, and then closes the PTY master.
func (t *ptyTransport) Close() error {
	t.closeOnce.Do(func() {
		pgid := t.cmd.Process.Pid // Setsid: the program leads its group
		select {
		case <-t.exited:
		default:
			_ = syscall.Kill(-pgid, syscall.SIGHUP)
			select {
			case <-t.exited:
			case <-time.After(t.grace):
				_ = syscall.Kill(-pgid, syscall.SIGKILL)
				select {
				case <-t.exited:
				case <-time.After(5 * time.Second):
				}
			}
		}
		// Closing the master also hangs up any descendants still on it.
		t.closeErr = t.master.Close()
	})
	return t.closeErr
}
