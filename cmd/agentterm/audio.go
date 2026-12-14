package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/pridkett/agentterm/record"
	"github.com/pridkett/agentterm/term"
)

const audioUsage = `usage: agentterm audio [flags] CAST

Report the sounds a program played (Terminal Audio Protocol) in a recording
made with --record: each audio command with its time, bus, volume and result,
the clips uploaded, and what was still playing at the end.

Record with --audio mix, or a program that asks for sound support first will
have stayed silent:

  agentterm run --audio mix --record s.cast --script play.txt -- PROGRAM
  agentterm audio --names path/to/sounds --expect login s.cast
  agentterm audio --json --out clips s.cast

A SOUND is a file name under --names without its extension, any, bus:effects,
bus:music, or sha:HASH. Exit status: 0, 1 when an --expect sound did not play
or the cast cannot be read, 2 for a usage error.

flags:
`

// audioCmd reports the sounds in a recording.
func audioCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("audio", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, audioUsage)
		fs.PrintDefaults()
	}
	var names, expect stringList
	asJSON := fs.Bool("json", false, "print the report as JSON (agentterm.audio.v1)")
	out := fs.String("out", "", "save every clip (.ogg, or .wav for PCM) and audio.json in this directory")
	at := fs.Float64("at", -1, "stop this many seconds into the cast (default: the end)")
	fs.Var(&names, "names", "directory of the program's sound files, to report sounds by file name (repeatable)")
	fs.Var(&expect, "expect", "fail unless this SOUND played (repeatable)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintf(stderr, "agentterm audio: name one cast file after the flags, got %d arguments (agentterm audio --help)\n", fs.NArg())
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "agentterm audio:", err)
		return 1
	}
	f, err := os.Open(fs.Arg(0))
	if err != nil {
		return fail(err)
	}
	h, events, err := record.Read(f)
	f.Close()
	if err != nil {
		return fail(fmt.Errorf("%s: %w", fs.Arg(0), err))
	}
	p, err := record.NewPlayer(h, events, term.Options{AudioNames: names})
	if err != nil {
		return fail(err)
	}
	defer p.Close()
	end := *at
	if end < 0 && len(events) > 0 {
		end = events[len(events)-1].Time
	}
	if err := p.Until(end); err != nil {
		return fail(err)
	}
	r := p.T.Audio()
	if *out != "" {
		if err := r.Save(*out); err != nil {
			return fail(err)
		}
	}
	if *asJSON {
		stdout.Write(r.JSON())
	} else {
		fmt.Fprint(stdout, r.Text(0))
	}
	code := 0
	for _, want := range expect {
		if err := r.CheckPattern(want); err != nil {
			fmt.Fprintln(stderr, "agentterm audio: --expect:", err)
			code = 1
		} else if len(r.Plays(0, want)) == 0 {
			fmt.Fprintf(stderr, "agentterm audio: --expect: sound %q did not play; %s\n", want, r.Heard(0))
			code = 1
		}
	}
	return code
}
