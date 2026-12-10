package sshconn

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/pridkett/agentterm/session"
	"github.com/pridkett/agentterm/term"
)

// fakeBBS is an SSH server that accepts "none" auth like Renegade, records
// the terminal it is offered, and runs a tiny Kitty-aware program.
type fakeBBS struct {
	addr   string
	key    ssh.PublicKey
	mu     sync.Mutex
	term   string
	px     [2]uint32
	cells  [2]uint32
	env    map[string]string
	resize [][4]uint32
	user   string
}

func startBBS(t *testing.T, password string) *fakeBBS {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	b := &fakeBBS{key: signer.PublicKey(), env: map[string]string{}}
	cfg := &ssh.ServerConfig{}
	if password == "" {
		cfg.NoClientAuth = true
	} else {
		cfg.PasswordCallback = func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) == password {
				return nil, nil
			}
			return nil, errors.New("bad password")
		}
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	b.addr = ln.Addr().String()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go b.serve(c, cfg)
		}
	}()
	return b
}

func (b *fakeBBS) serve(c net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	b.mu.Lock()
	b.user = sc.User()
	b.mu.Unlock()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, reqs, err := nc.Accept()
		if err != nil {
			return
		}
		go func() {
			for req := range reqs {
				ok := true
				b.mu.Lock()
				switch req.Type {
				case "pty-req":
					var p struct {
						Term                 string
						Cols, Rows, PxW, PxH uint32
						Modes                string
					}
					ssh.Unmarshal(req.Payload, &p)
					b.term, b.cells, b.px = p.Term, [2]uint32{p.Cols, p.Rows}, [2]uint32{p.PxW, p.PxH}
				case "env":
					var e struct{ Name, Value string }
					ssh.Unmarshal(req.Payload, &e)
					b.env[e.Name] = e.Value
				case "window-change":
					var w struct{ Cols, Rows, PxW, PxH uint32 }
					ssh.Unmarshal(req.Payload, &w)
					b.resize = append(b.resize, [4]uint32{w.Cols, w.Rows, w.PxW, w.PxH})
				case "shell":
					go b.program(ch)
				default:
					ok = false
				}
				b.mu.Unlock()
				if req.WantReply {
					req.Reply(ok, nil)
				}
			}
		}()
	}
}

// program greets, probes for Kitty graphics, shows what it learned, and
// echoes a line before hanging up with an exit status.
func (b *fakeBBS) program(ch ssh.Channel) {
	defer ch.Close()
	b.mu.Lock()
	greet := fmt.Sprintf("Hi %s TERM=%s %dx%d px=%dx%d CT=%s\r\n", b.user, b.term, b.cells[0], b.cells[1], b.px[0], b.px[1], b.env["COLORTERM"])
	b.mu.Unlock()
	fmt.Fprint(ch, greet)
	fmt.Fprint(ch, "\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\\x1b[c")
	var got []byte
	buf := make([]byte, 64)
	for !bytes.Contains(got, []byte("c")) || !bytes.Contains(got, []byte("[?")) {
		n, err := ch.Read(buf)
		if err != nil {
			return
		}
		got = append(got, buf[:n]...)
	}
	fmt.Fprintf(ch, "kitty=%v\r\nName? ", bytes.Contains(got, []byte("_Gi=31;OK")))
	var line []byte
	for !bytes.Contains(line, []byte("\r")) {
		n, err := ch.Read(buf)
		if err != nil {
			return
		}
		ch.Write(buf[:n])
		line = append(line, buf[:n]...)
	}
	fmt.Fprintf(ch, "\r\nBye %s\r\n", strings.TrimSpace(string(line)))
	status := make([]byte, 4)
	binary.BigEndian.PutUint32(status, 3)
	ch.SendRequest("exit-status", false, status)
}

func dialTerm(t *testing.T, cfg Config, p term.Profile) *term.Terminal {
	t.Helper()
	cfg.Term, cfg.Cols, cfg.Rows, cfg.CellSize, cfg.Env = p.Term(), 60, 10, image.Pt(9, 18), p.Env()
	conn, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tm, err := term.Start(term.Options{Transport: conn, Profile: p, Cols: 60, Rows: 10, CellSize: image.Pt(9, 18)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tm.Close() })
	return tm
}

func wait(t *testing.T, tm *term.Terminal, c session.Cond) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := tm.Wait(ctx, term.Cond{Cond: c}); err != nil {
		t.Fatal(err)
	}
}

func TestBBSOverSSH(t *testing.T) {
	bbs := startBBS(t, "")
	tm := dialTerm(t, Config{Addr: bbs.addr, User: "bbs", Insecure: true}, term.Kitty)
	wait(t, tm, session.Cond{Text: "Name?"})
	s, _ := tm.Snapshot(term.SnapshotOptions{})
	for _, want := range []string{"Hi bbs TERM=xterm-kitty 60x10 px=540x180 CT=truecolor", "kitty=true"} {
		if !strings.Contains(s.Text, want) {
			t.Fatalf("screen lacks %q:\n%s", want, s.Text)
		}
	}
	if err := tm.Resize(80, 25, image.Pt(10, 20)); err != nil {
		t.Fatal(err)
	}
	tm.Type("Zoë\n", false)
	wait(t, tm, session.Cond{Exit: true})
	s, _ = tm.Snapshot(term.SnapshotOptions{})
	if !strings.Contains(s.Text, "Bye Zoë") || s.Exited == nil || s.Exited.Code != 3 {
		t.Fatalf("end: %+v\n%s", s.Exited, s.Text)
	}
	bbs.mu.Lock()
	defer bbs.mu.Unlock()
	if len(bbs.resize) != 1 || bbs.resize[0] != [4]uint32{80, 25, 800, 500} {
		t.Fatalf("window-change = %v", bbs.resize)
	}
}

func TestPlainProfileAndPassword(t *testing.T) {
	bbs := startBBS(t, "s3cret")
	if _, err := Dial(Config{Addr: bbs.addr, User: "sysop", Password: "nope", Insecure: true}); err == nil {
		t.Fatal("wrong password accepted")
	}
	tm := dialTerm(t, Config{Addr: bbs.addr, User: "sysop", Password: "s3cret", Insecure: true}, term.Plain)
	wait(t, tm, session.Cond{Text: "Name?"})
	s, _ := tm.Snapshot(term.SnapshotOptions{})
	if !strings.Contains(s.Text, "TERM=xterm ") || !strings.Contains(s.Text, "kitty=false") {
		t.Fatalf("plain over ssh:\n%s", s.Text)
	}
}

func TestHostKeys(t *testing.T) {
	bbs := startBBS(t, "")
	dir := t.TempDir()
	kh := filepath.Join(dir, "known_hosts")
	os.WriteFile(kh, nil, 0o600)
	_, err := Dial(Config{Addr: bbs.addr, User: "bbs", KnownHosts: kh})
	if !errors.Is(err, ErrHostKey) || !strings.Contains(err.Error(), "SHA256:") {
		t.Fatalf("unknown host: %v", err)
	}
	line := fmt.Sprintf("[127.0.0.1]:%s %s", portOf(bbs.addr), ssh.MarshalAuthorizedKey(bbs.key))
	os.WriteFile(kh, []byte(line), 0o600)
	c, err := Dial(Config{Addr: bbs.addr, User: "bbs", KnownHosts: kh})
	if err != nil {
		t.Fatalf("known host: %v", err)
	}
	c.Close()
}

func portOf(addr string) string { _, p, _ := net.SplitHostPort(addr); return p }

func TestParseTarget(t *testing.T) {
	for in, want := range map[string][2]string{
		"bbs@localhost:62395": {"bbs", "localhost:62395"},
		"guest@example.org":   {"guest", "example.org"},
	} {
		u, a, err := ParseTarget(in)
		if err != nil || u != want[0] || a != want[1] {
			t.Errorf("%s: %s %s %v", in, u, a, err)
		}
	}
	for _, bad := range []string{"bbs@", "bbs@host:port"} {
		if _, _, err := ParseTarget(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}
