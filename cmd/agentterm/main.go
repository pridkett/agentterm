// Command agentterm is a terminal emulator for agents.
//
//	agentterm mcp [flags] -- PROGRAM [ARGS...]   MCP server locked to one program
//	agentterm mcp --open [flags]                  MCP server that runs any command
//	agentterm run [flags] [--script FILE] -- PROGRAM [ARGS...]
//	                                              play a script (stdin by default)
//	agentterm mcp|run --ssh USER@HOST[:PORT] [flags]
//	                                              connect to a host (a BBS) instead
//	agentterm replay [--at SECONDS] [--shot FILE] CAST
//	                                              replay a --record cast
//	agentterm replay --fps N --capture DIR [--from S] [--at S] CAST
//	                                              capture a cast's animation as frames
//	agentterm audio [--json] [--names DIR] [--out DIR] [--expect SOUND] CAST
//	                                              report the sounds in a cast
//	agentterm diff BEFORE AFTER [--out PATH] [--tolerance N]
//	                                              compare two PNGs or capture directories
//	agentterm keys                                list key names
//
// Flags: --cols, --rows, --cell WxH, --profile kitty|kitty-silent|ansi|plain,
// --env KEY=VALUE (repeatable), --dir, --font DIR (regular.ttf, bold.ttf,
// italic.ttf, bolditalic.ttf), --settle, --timeout, --audio off|clips|mix,
// --audio-names DIR (repeatable), --audio-out DIR.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/pridkett/agentterm/audio"
	"github.com/pridkett/agentterm/conformance"
	"github.com/pridkett/agentterm/input"
	"github.com/pridkett/agentterm/liveview"
	"github.com/pridkett/agentterm/mcpserver"
	"github.com/pridkett/agentterm/record"
	"github.com/pridkett/agentterm/render"
	"github.com/pridkett/agentterm/script"
	"github.com/pridkett/agentterm/sshconn"
	"github.com/pridkett/agentterm/term"
)

var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

const usage = `agentterm %s, a terminal emulator for agents

usage:
  agentterm mcp [flags] -- PROGRAM [ARGS...]     MCP server (stdio) locked to one program
  agentterm mcp --open [flags]                    MCP server whose start tool runs any command
  agentterm run [flags] [--script FILE] -- PROGRAM [ARGS...]
                                                  play a script (stdin by default) and exit
  agentterm mcp|run --ssh USER@HOST[:PORT] [flags]
                                                  drive a remote host (a BBS) over SSH instead
  agentterm replay [--at SECONDS] [--shot FILE] [--every SECONDS --out DIR] CAST
                                                  replay a --record cast: screen text and PNGs
  agentterm replay --fps N --capture DIR [--from SECONDS] [--at SECONDS] CAST
                                                  capture frames, a contact sheet and a GIF
  agentterm audio [--json] [--names DIR] [--out DIR] [--expect SOUND] CAST
                                                  report the sounds in a --record cast and save
                                                  the clips (agentterm audio --help for more)
  agentterm diff BEFORE AFTER [--out PATH] [--tolerance N]
                                                  compare two PNGs or two capture directories
  agentterm conformance list|show NAME|render NAME PNG|render-all DIR
                                                  test patterns to compare with a real terminal
  agentterm keys                                  list key names for keys tools and scripts

flags:
`

type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

type common struct {
	fs       *flag.FlagSet
	cols     int
	rows     int
	cell     string
	profile  string
	env      stringList
	dir      string
	fonts    string
	settle   time.Duration
	timeout  time.Duration
	open     bool
	script   string
	shotsDir string

	ssh         string
	sshInsecure bool
	sshKeys     stringList
	sshAgent    bool
	sshPassEnv  string
	sshCommand  string
	knownHosts  string
	record      string
	replyDelay  time.Duration
	view        string
	viewPublic  bool
	audio       string
	audioNames  stringList
	audioOut    string
}

func newFlags(name string, stderr io.Writer) *common {
	c := &common{fs: flag.NewFlagSet(name, flag.ContinueOnError)}
	c.fs.SetOutput(stderr)
	c.fs.IntVar(&c.cols, "cols", 80, "columns")
	c.fs.IntVar(&c.rows, "rows", 24, "rows")
	c.fs.StringVar(&c.cell, "cell", "10x20", "cell size in pixels, WxH")
	c.fs.StringVar(&c.profile, "profile", "kitty", "kitty, kitty-silent, ansi or plain")
	c.fs.Var(&c.env, "env", "KEY=VALUE added to the program's environment (repeatable)")
	c.fs.StringVar(&c.dir, "dir", "", "working directory for the program")
	c.fs.StringVar(&c.fonts, "font", "", "directory with regular.ttf, bold.ttf, italic.ttf, bolditalic.ttf")
	c.fs.DurationVar(&c.settle, "settle", 150*time.Millisecond, "quiet time before input tools read the screen")
	c.fs.DurationVar(&c.timeout, "timeout", 10*time.Second, "default wait timeout (run)")
	c.fs.StringVar(&c.ssh, "ssh", "", "connect to USER@HOST[:PORT] over SSH instead of running a program")
	c.fs.BoolVar(&c.sshInsecure, "ssh-insecure", false, "accept any SSH host key (local test hosts)")
	c.fs.Var(&c.sshKeys, "ssh-key", "SSH private key file (repeatable)")
	c.fs.BoolVar(&c.sshAgent, "ssh-agent", false, "offer keys from $SSH_AUTH_SOCK")
	c.fs.StringVar(&c.sshPassEnv, "ssh-password-env", "", "name of an environment variable holding the SSH password")
	c.fs.StringVar(&c.sshCommand, "ssh-command", "", "remote command instead of a shell")
	c.fs.StringVar(&c.knownHosts, "known-hosts", "", "known_hosts file (default ~/.ssh/known_hosts)")
	c.fs.DurationVar(&c.replyDelay, "reply-delay", 0, "answer the program's terminal queries this late (e.g. 300ms), like a remote terminal")
	c.fs.StringVar(&c.view, "view", "", "serve a live, read-only view of the screen at this address (e.g. 127.0.0.1:7681)")
	c.fs.BoolVar(&c.viewPublic, "view-public", false, "allow --view on a non-loopback address")
	c.fs.StringVar(&c.record, "record", "", "record each start as an asciicast v2 file (FILE, FILE-2, ...)")
	c.fs.StringVar(&c.audio, "audio", "off", "answer a program that asks whether the terminal plays sound: off (never), clips (effects) or mix (effects and music); audio is captured, not played, in every mode")
	c.fs.Var(&c.audioNames, "audio-names", "directory of the program's sound files, to report sounds by file name (repeatable)")
	if name == "mcp" {
		c.fs.BoolVar(&c.open, "open", false, "let the start tool run any command")
	}
	if name == "run" {
		c.fs.StringVar(&c.script, "script", "-", "script file, - for stdin")
		c.fs.StringVar(&c.audioOut, "audio-out", "", "directory for the captured sound clips and audio.json, written when the script ends, even if it fails")
		c.fs.StringVar(&c.shotsDir, "out", "", "directory for screenshots (default: the script's)")
	}
	return c
}

func (c *common) options(argv []string) (term.Options, error) {
	var w, h int
	if _, err := fmt.Sscanf(c.cell, "%dx%d", &w, &h); err != nil || w < 1 || h < 1 {
		return term.Options{}, fmt.Errorf("--cell wants WxH, like 10x20")
	}
	o := term.Options{Argv: argv, Dir: c.dir, Env: c.env, Cols: c.cols, Rows: c.rows,
		CellSize: image.Pt(w, h), Profile: term.Profile(c.profile), ReplyDelay: c.replyDelay,
		Audio: audio.Mode(c.audio), AudioNames: c.audioNames}
	if err := o.Audio.Valid(); err != nil {
		return o, fmt.Errorf("--audio: %w", err)
	}
	if c.fonts != "" {
		f, err := render.LoadFonts(filepath.Join(c.fonts, "regular.ttf"), filepath.Join(c.fonts, "bold.ttf"),
			filepath.Join(c.fonts, "italic.ttf"), filepath.Join(c.fonts, "bolditalic.ttf"))
		if err != nil {
			return o, err
		}
		o.Fonts = f
	}
	return o, nil
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintf(stderr, usage, version)
		newFlags("run", stderr).fs.PrintDefaults()
		return 2
	}
	switch args[0] {
	case "version", "--version":
		fmt.Fprintln(stdout, version)
		return 0
	case "keys":
		fmt.Fprintln(stdout, input.KeyHelp)
		fmt.Fprintln(stdout, strings.Join(input.KeyNames(), " "))
		return 0
	case "replay":
		return replay(args[1:], stdout, stderr)
	case "conformance":
		return conform(args[1:], stdin, stdout, stderr)
	case "audio":
		return audioCmd(args[1:], stdout, stderr)
	case "diff":
		return diffCmd(args[1:], stdout, stderr)
	case "mcp", "run":
	default:
		fmt.Fprintf(stderr, "agentterm: unknown command %q (mcp, run, replay, audio, diff, conformance or keys)\n", args[0])
		return 2
	}
	c := newFlags(args[0], stderr)
	if err := c.fs.Parse(args[1:]); err != nil {
		return 2
	}
	argv := c.fs.Args()
	if c.ssh != "" && (len(argv) > 0 || c.open) {
		fmt.Fprintf(stderr, "agentterm %s: --ssh connects to a host; do not also name a program or --open\n", args[0])
		return 2
	}
	if len(argv) == 0 && !c.open && c.ssh == "" {
		fmt.Fprintf(stderr, "agentterm %s: name the program after --, e.g. agentterm %s -- lord door\n", args[0], args[0])
		return 2
	}
	o, err := c.options(argv)
	if err != nil {
		fmt.Fprintln(stderr, "agentterm:", err)
		return 2
	}
	starter := term.Start
	if c.ssh != "" {
		if starter, err = c.sshStarter(); err != nil {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 2
		}
		o.Argv = []string{"ssh", c.ssh}
	}
	if c.record != "" {
		starter = recording(starter, c.record, c.profile)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if args[0] == "mcp" {
		srv := mcpserver.New(mcpserver.Options{Defaults: o, Open: c.open, Settle: c.settle, Version: version, Starter: starter})
		if err := c.serveView(ctx, srv.Current, stderr); err != nil {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 2
		}
		if err := srv.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 1
		}
		return 0
	}
	return runScript(ctx, c, o, starter, stdin, stdout, stderr)
}

// sshStarter returns a starter that dials a fresh SSH connection for each
// start, sized and labelled for the terminal's options.
func (c *common) sshStarter() (func(term.Options) (*term.Terminal, error), error) {
	user, addr, err := sshconn.ParseTarget(c.ssh)
	if err != nil {
		return nil, err
	}
	cfg := sshconn.Config{Addr: addr, User: user, KeyFiles: c.sshKeys, Agent: c.sshAgent,
		Insecure: c.sshInsecure, KnownHosts: c.knownHosts, Command: c.sshCommand}
	if c.sshPassEnv != "" {
		if cfg.Password = os.Getenv(c.sshPassEnv); cfg.Password == "" {
			return nil, fmt.Errorf("--ssh-password-env: $%s is empty", c.sshPassEnv)
		}
	}
	return func(o term.Options) (*term.Terminal, error) {
		if err := o.Profile.Valid(); err != nil {
			return nil, err
		}
		d := cfg
		d.Term, d.Cols, d.Rows, d.CellSize = o.Profile.Term(), o.Cols, o.Rows, o.CellSize
		d.Env = append(o.Profile.Env(), o.Env...)
		conn, err := sshconn.Dial(d)
		if err != nil {
			return nil, err
		}
		o.Transport = conn
		t, err := term.Start(o)
		if err != nil {
			conn.Close()
		}
		return t, err
	}, nil
}

func runScript(ctx context.Context, c *common, o term.Options, starter func(term.Options) (*term.Terminal, error), stdin io.Reader, stdout, stderr io.Writer) int {
	src, dir := stdin, c.shotsDir
	if c.script != "-" {
		f, err := os.Open(c.script)
		if err != nil {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 2
		}
		defer f.Close()
		src = f
		if dir == "" {
			dir = filepath.Dir(c.script)
		}
	}
	t, err := starter(o)
	if err != nil {
		fmt.Fprintln(stderr, "agentterm:", err)
		return 1
	}
	defer t.Close()
	if err := c.serveView(ctx, func() *term.Terminal { return t }, stderr); err != nil {
		fmt.Fprintln(stderr, "agentterm:", err)
		return 2
	}
	r := &script.Runner{T: t, Out: stdout, Dir: dir, Timeout: c.timeout, Settle: c.settle}
	code := 0
	if err := r.Run(ctx, src); err != nil {
		fmt.Fprintln(stderr, "agentterm:", err)
		code = 1
	}
	if c.audioOut != "" {
		rep := t.Audio()
		if err := rep.Save(c.audioOut); err != nil {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 1
		}
		fmt.Fprintf(stderr, "saved %d sound clip(s) and %s\n", len(rep.Clips), filepath.Join(c.audioOut, audio.ManifestFile))
	}
	return code
}

// recording wraps a starter so each start writes its own cast: path for the
// first, then path-2, path-3, ... before the extension.
func recording(start func(term.Options) (*term.Terminal, error), path, profile string) func(term.Options) (*term.Terminal, error) {
	n := 0
	return func(o term.Options) (*term.Terminal, error) {
		n++
		name := path
		if n > 1 {
			ext := filepath.Ext(path)
			name = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(path, ext), n, ext)
		}
		f, err := os.Create(name)
		if err != nil {
			return nil, err
		}
		p := string(o.Profile)
		if p == "" {
			p = profile
		}
		rec, err := record.New(f, record.Header{Width: o.Cols, Height: o.Rows, Command: strings.Join(o.Argv, " "),
			Env:       map[string]string{"TERM": term.Profile(p).Term()},
			AgentTerm: &record.Extra{CellWidth: o.CellSize.X, CellHeight: o.CellSize.Y, Profile: p, Audio: string(o.Audio)}})
		if err != nil {
			f.Close()
			return nil, err
		}
		o.Output, o.Recorder = rec, rec
		t, err := start(o)
		if err != nil {
			rec.Close()
			return nil, err
		}
		go func() { <-t.Done(); rec.Close() }()
		return t, nil
	}
}

func replay(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	at := fs.Float64("at", -1, "seconds into the cast (default: the end)")
	shot := fs.String("shot", "", "save a PNG of the screen at --at")
	every := fs.Float64("every", 0, "save a PNG every SECONDS into --out")
	out := fs.String("out", ".", "directory for --every PNGs")
	quiet := fs.Bool("quiet", false, "do not print the screen text")
	fps := fs.Float64("fps", 0, "with --capture: frames per second")
	captureDir := fs.String("capture", "", "write a capture (frames, contact sheet, GIF, manifest) from --from to --at into DIR")
	from := fs.Float64("from", 0, "with --capture: start time in seconds")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "agentterm replay: name one cast file")
		return 2
	}
	f, err := os.Open(fs.Arg(0))
	if err != nil {
		fmt.Fprintln(stderr, "agentterm:", err)
		return 1
	}
	h, events, err := record.Read(f)
	f.Close()
	if err != nil {
		fmt.Fprintln(stderr, "agentterm:", err)
		return 1
	}
	p, err := record.NewPlayer(h, events, term.Options{})
	if err != nil {
		fmt.Fprintln(stderr, "agentterm:", err)
		return 1
	}
	defer p.Close()
	end := 0.0
	if len(events) > 0 {
		end = events[len(events)-1].Time
	}
	if *at < 0 {
		*at = end
	}
	save := func(path string) error {
		s, err := p.T.Snapshot(term.SnapshotOptions{Image: true})
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, s.PNG, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "saved %s at %.3fs\n", path, p.Time())
		return nil
	}
	if *captureDir != "" {
		if err := replayCapture(p, *captureDir, *fps, *from, *at, stderr); err != nil {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 1
		}
	}
	if *every > 0 {
		for i, t := 0, 0.0; t <= *at+*every/2; i, t = i+1, t+*every {
			if err := p.Until(t); err != nil {
				fmt.Fprintln(stderr, "agentterm:", err)
				return 1
			}
			if err := save(filepath.Join(*out, fmt.Sprintf("frame-%04d.png", i))); err != nil {
				fmt.Fprintln(stderr, "agentterm:", err)
				return 1
			}
		}
	}
	if err := p.Until(*at); err != nil {
		fmt.Fprintln(stderr, "agentterm:", err)
		return 1
	}
	if *shot != "" {
		if err := save(*shot); err != nil {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 1
		}
	}
	if !*quiet {
		s, _ := p.T.Snapshot(term.SnapshotOptions{})
		fmt.Fprintf(stdout, "%.3fs of %.3fs, %dx%d\n%s\n", p.Time(), end, s.Cols, s.Rows, s.Text)
		for _, m := range record.Markers(events) {
			fmt.Fprintf(stdout, "marker %.3fs: %s\n", m.Time, m.Data)
		}
	}
	return 0
}

// serveView starts the live view when --view is set. It reports the URL on
// stderr, since stdout may be the MCP channel.
func (c *common) serveView(ctx context.Context, src liveview.Source, stderr io.Writer) error {
	if c.view == "" {
		return nil
	}
	errc := make(chan error, 1)
	ready := make(chan string, 1)
	go func() {
		errc <- liveview.Serve(ctx, c.view, c.viewPublic, src, func(addr string) { ready <- addr })
	}()
	select {
	case addr := <-ready:
		fmt.Fprintf(stderr, "agentterm: live view at http://%s/\n", addr)
		return nil
	case err := <-errc:
		return err
	}
}

func conform(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("conformance", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cell := fs.String("cell", "10x20", "cell size in pixels for render, WxH")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	a := fs.Args()
	if len(a) == 0 {
		a = []string{"list"}
	}
	var cw, ch int
	if _, err := fmt.Sscanf(*cell, "%dx%d", &cw, &ch); err != nil || cw < 1 || ch < 1 {
		fmt.Fprintln(stderr, "agentterm conformance: --cell wants WxH")
		return 2
	}
	render := func(c conformance.Case, path string) error {
		p, err := record.NewPlayer(record.Header{Width: c.Cols, Height: c.Rows,
			AgentTerm: &record.Extra{CellWidth: cw, CellHeight: ch, Profile: "kitty"}},
			[]record.Event{{Code: "o", Data: c.Stream()}}, term.Options{})
		if err != nil {
			return err
		}
		defer p.Close()
		if err := p.Until(1); err != nil {
			return err
		}
		s, err := p.T.Snapshot(term.SnapshotOptions{Image: true})
		if err != nil {
			return err
		}
		return os.WriteFile(path, s.PNG, 0o644)
	}
	lookup := func(name string) (conformance.Case, bool) {
		c, ok := conformance.Find(name)
		if !ok {
			fmt.Fprintf(stderr, "agentterm conformance: no case %q (run agentterm conformance list)\n", name)
		}
		return c, ok
	}
	switch {
	case a[0] == "list":
		for _, c := range conformance.Cases() {
			fmt.Fprintf(stdout, "%-14s %dx%d  %s\n", c.Name, c.Cols, c.Rows, c.About)
		}
	case a[0] == "show" && len(a) == 2:
		c, ok := lookup(a[1])
		if !ok {
			return 2
		}
		// Size the window to the case (kitty honours this), draw, and park
		// the cursor below so a screenshot shows only the pattern.
		fmt.Fprintf(stdout, "\x1b[8;%d;%dt%s\x1b[%d;1H", c.Rows+1, c.Cols, c.Stream(), c.Rows+1)
		if f, ok := stdout.(*os.File); ok {
			f.Sync()
		}
		io.ReadAtLeast(stdin, make([]byte, 1), 1) // wait for Enter
	case a[0] == "render" && len(a) == 3:
		c, ok := lookup(a[1])
		if !ok {
			return 2
		}
		if err := render(c, a[2]); err != nil {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 1
		}
	case a[0] == "render-all" && len(a) == 2:
		for _, c := range conformance.Cases() {
			path := filepath.Join(a[1], c.Name+".png")
			if err := render(c, path); err != nil {
				fmt.Fprintln(stderr, "agentterm:", err)
				return 1
			}
			fmt.Fprintln(stdout, path)
		}
	default:
		fmt.Fprintln(stderr, "usage: agentterm conformance [--cell WxH] list | show NAME | render NAME PNG | render-all DIR")
		return 2
	}
	return 0
}
