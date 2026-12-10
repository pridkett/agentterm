// Package sshconn connects agentterm to a remote host over SSH, so an agent
// can drive a BBS (or any SSH service) the way a person's terminal would. It
// asks for a PTY with the window's pixel size, sends COLORTERM, starts a
// shell (or a command) and passes window changes on.
package sshconn

import (
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/pridkett/agentterm/session"
)

// Config says where to connect and how to authenticate.
type Config struct {
	// Addr is host:port; a bare host gets port 22.
	Addr string
	// User is the login name.
	User string
	// Password, if set, is offered for password and keyboard-interactive
	// authentication.
	Password string
	// KeyFiles are private keys to offer.
	KeyFiles []string
	// Agent offers the keys of the agent at $SSH_AUTH_SOCK.
	Agent bool
	// KnownHosts is a known_hosts file; the default is ~/.ssh/known_hosts.
	KnownHosts string
	// Insecure accepts any host key. Meant for local test BBSes.
	Insecure bool
	// Command runs instead of a shell.
	Command string
	// Term, Cols, Rows and CellSize describe the terminal.
	Term       string
	Cols, Rows int
	CellSize   image.Point
	// Env is sent as SSH env requests (servers usually accept only a few,
	// such as COLORTERM and LANG).
	Env []string
	// Timeout bounds the connection and handshake (default 10s).
	Timeout time.Duration
}

// Conn is a session.Transport over an SSH channel.
type Conn struct {
	client *ssh.Client
	sess   *ssh.Session
	stdin  io.WriteCloser
	stdout io.Reader
	once   sync.Once
	done   chan struct{}
	exit   session.Exit
	err    error
}

// ErrHostKey is returned when the host key is unknown or changed.
var ErrHostKey = errors.New("ssh host key not trusted")

// Dial connects, authenticates and starts the shell or command.
func Dial(c Config) (*Conn, error) {
	if c.Addr == "" {
		return nil, errors.New("ssh: no address")
	}
	if _, _, err := net.SplitHostPort(c.Addr); err != nil {
		c.Addr = net.JoinHostPort(c.Addr, "22")
	}
	if c.Timeout <= 0 {
		c.Timeout = 10 * time.Second
	}
	if c.Cols <= 0 {
		c.Cols = 80
	}
	if c.Rows <= 0 {
		c.Rows = 24
	}
	if c.Term == "" {
		c.Term = "xterm-kitty"
	}
	hostKey, err := hostKeyCallback(c)
	if err != nil {
		return nil, err
	}
	auth, err := authMethods(c)
	if err != nil {
		return nil, err
	}
	client, err := ssh.Dial("tcp", c.Addr, &ssh.ClientConfig{
		User: c.User, Auth: auth, HostKeyCallback: hostKey, Timeout: c.Timeout,
	})
	if err != nil {
		return nil, fmt.Errorf("ssh %s: %w", c.Addr, err)
	}
	conn, err := start(client, c)
	if err != nil {
		client.Close()
		return nil, err
	}
	return conn, nil
}

func start(client *ssh.Client, c Config) (*Conn, error) {
	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	for _, kv := range c.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			_ = sess.Setenv(k, v) // servers may refuse; that is not fatal
		}
	}
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 38400, ssh.TTY_OP_OSPEED: 38400}
	if err := requestPty(sess, c.Term, c.Cols, c.Rows, c.CellSize, modes); err != nil {
		sess.Close()
		return nil, fmt.Errorf("ssh pty: %w", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return nil, err
	}
	sess.Stderr = nil // a PTY merges stderr into stdout
	if c.Command != "" {
		err = sess.Start(c.Command)
	} else {
		err = sess.Shell()
	}
	if err != nil {
		sess.Close()
		return nil, fmt.Errorf("ssh start: %w", err)
	}
	conn := &Conn{client: client, sess: sess, stdin: stdin, stdout: stdout, done: make(chan struct{})}
	go conn.wait()
	return conn, nil
}

// requestPty sends pty-req with the pixel size, which ssh.Session.RequestPty
// leaves at zero.
func requestPty(s *ssh.Session, term string, cols, rows int, cell image.Point, modes ssh.TerminalModes) error {
	var tm []byte
	for k, v := range modes {
		tm = append(tm, ssh.Marshal(struct {
			Key byte
			Val uint32
		}{k, v})...)
	}
	tm = append(tm, 0) // TTY_OP_END
	req := struct {
		Term                                   string
		Columns, Rows, PixelWidth, PixelHeight uint32
		Modes                                  string
	}{term, uint32(cols), uint32(rows), uint32(cols * cell.X), uint32(rows * cell.Y), string(tm)}
	ok, err := s.SendRequest("pty-req", true, ssh.Marshal(&req))
	if err == nil && !ok {
		err = errors.New("server refused the PTY")
	}
	return err
}

func (c *Conn) wait() {
	err := c.sess.Wait()
	var ee *ssh.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		c.exit.Code = ee.ExitStatus()
		if sig := ee.Signal(); sig != "" {
			c.exit.Code, c.exit.Signal = -1, "SIG"+sig
		}
	case errors.As(err, new(*ssh.ExitMissingError)):
		// The server closed the channel without a status, as BBSes often do.
	default:
		c.err = err
	}
	close(c.done)
}

// Read returns the remote output.
func (c *Conn) Read(p []byte) (int, error) { return c.stdout.Read(p) }

// Write sends input.
func (c *Conn) Write(p []byte) (int, error) { return c.stdin.Write(p) }

// Resize sends window-change with the pixel size.
func (c *Conn) Resize(cols, rows int, cell image.Point) error {
	req := struct {
		Columns, Rows, PixelWidth, PixelHeight uint32
	}{uint32(cols), uint32(rows), uint32(cols * cell.X), uint32(rows * cell.Y)}
	_, err := c.sess.SendRequest("window-change", false, ssh.Marshal(&req))
	return err
}

// Close hangs up the connection.
func (c *Conn) Close() error {
	c.once.Do(func() {
		c.sess.Close()
		c.client.Close()
	})
	return nil
}

// Wait blocks until the remote side ends the session.
func (c *Conn) Wait() (session.Exit, error) {
	<-c.done
	return c.exit, c.err
}

func hostKeyCallback(c Config) (ssh.HostKeyCallback, error) {
	if c.Insecure {
		return ssh.InsecureIgnoreHostKey(), nil //nolint:gosec // asked for: local test hosts
	}
	path := c.KnownHosts
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(home, ".ssh", "known_hosts")
	}
	check, err := knownhosts.New(path)
	if err != nil {
		return nil, fmt.Errorf("ssh known hosts %s: %w (use Insecure for a local test host)", path, err)
	}
	return func(host string, remote net.Addr, key ssh.PublicKey) error {
		if err := check(host, remote, key); err != nil {
			return fmt.Errorf("%w: %s presented %s %s: %v (add it to %s, or connect insecurely to a local test host)",
				ErrHostKey, host, key.Type(), ssh.FingerprintSHA256(key), err, path)
		}
		return nil
	}, nil
}

func authMethods(c Config) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	var signers []ssh.Signer
	for _, f := range c.KeyFiles {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		s, err := ssh.ParsePrivateKey(b)
		if err != nil {
			return nil, fmt.Errorf("ssh key %s: %w", f, err)
		}
		signers = append(signers, s)
	}
	if c.Agent {
		if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
			if a, err := net.Dial("unix", sock); err == nil {
				if s, err := agent.NewClient(a).Signers(); err == nil {
					signers = append(signers, s...)
				}
			}
		}
	}
	if len(signers) > 0 {
		methods = append(methods, ssh.PublicKeys(signers...))
	}
	if c.Password != "" {
		pw := c.Password
		methods = append(methods, ssh.Password(pw), ssh.KeyboardInteractive(
			func(_, _ string, questions []string, _ []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range answers {
					answers[i] = pw
				}
				return answers, nil
			}))
	}
	// With no methods the client tries "none", which BBSes that log in
	// on-screen accept.
	return methods, nil
}

// ParseTarget splits user@host[:port] into its parts.
func ParseTarget(s string) (user, addr string, err error) {
	user, addr, ok := strings.Cut(s, "@")
	if !ok {
		addr, user = s, os.Getenv("USER")
	}
	if addr == "" {
		return "", "", fmt.Errorf("ssh target %q has no host", s)
	}
	if h, p, err := net.SplitHostPort(addr); err == nil {
		if _, err := strconv.Atoi(p); err != nil || h == "" {
			return "", "", fmt.Errorf("ssh target %q has a bad port", s)
		}
	}
	return user, addr, nil
}
