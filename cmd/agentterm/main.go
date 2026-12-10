// Command agentterm is a terminal emulator for agents.
//
//	agentterm mcp [flags] -- PROGRAM [ARGS...]   MCP server locked to one program
//	agentterm mcp --open [flags]                  MCP server that runs any command
//	agentterm run [flags] [--script FILE] -- PROGRAM [ARGS...]
//	                                              play a script (stdin by default)
//	agentterm keys                                list key names
//
// Flags: --cols, --rows, --cell WxH, --profile kitty|kitty-silent|ansi|plain,
// --env KEY=VALUE (repeatable), --dir, --font DIR (regular.ttf, bold.ttf,
// italic.ttf, bolditalic.ttf), --settle, --timeout.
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

	"github.com/pridkett/agentterm/input"
	"github.com/pridkett/agentterm/mcpserver"
	"github.com/pridkett/agentterm/render"
	"github.com/pridkett/agentterm/script"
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
	if name == "mcp" {
		c.fs.BoolVar(&c.open, "open", false, "let the start tool run any command")
	}
	if name == "run" {
		c.fs.StringVar(&c.script, "script", "-", "script file, - for stdin")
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
		CellSize: image.Pt(w, h), Profile: term.Profile(c.profile)}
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
	case "mcp", "run":
	default:
		fmt.Fprintf(stderr, "agentterm: unknown command %q (mcp, run or keys)\n", args[0])
		return 2
	}
	c := newFlags(args[0], stderr)
	if err := c.fs.Parse(args[1:]); err != nil {
		return 2
	}
	argv := c.fs.Args()
	if len(argv) == 0 && !c.open {
		fmt.Fprintf(stderr, "agentterm %s: name the program after --, e.g. agentterm %s -- lord door\n", args[0], args[0])
		return 2
	}
	o, err := c.options(argv)
	if err != nil {
		fmt.Fprintln(stderr, "agentterm:", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if args[0] == "mcp" {
		srv := mcpserver.New(mcpserver.Options{Defaults: o, Open: c.open, Settle: c.settle, Version: version})
		if err := srv.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			fmt.Fprintln(stderr, "agentterm:", err)
			return 1
		}
		return 0
	}
	return runScript(ctx, c, o, stdin, stdout, stderr)
}

func runScript(ctx context.Context, c *common, o term.Options, stdin io.Reader, stdout, stderr io.Writer) int {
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
	t, err := term.Start(o)
	if err != nil {
		fmt.Fprintln(stderr, "agentterm:", err)
		return 1
	}
	defer t.Close()
	r := &script.Runner{T: t, Out: stdout, Dir: dir, Timeout: c.timeout, Settle: c.settle}
	if err := r.Run(ctx, src); err != nil {
		fmt.Fprintln(stderr, "agentterm:", err)
		return 1
	}
	return 0
}
