package script

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/pridkett/agentterm/audio"
	"github.com/pridkett/agentterm/term"
)

// audio runs the sound commands; see the package comment.
func (r *Runner) audio(ctx context.Context, cmd string, fields []string) error {
	arg := strings.Join(fields, " ")
	takes := map[string]int{"audio-mark": 0, "reject-audio-errors": 0, "audio-log": len(fields)}
	want, ok := takes[cmd]
	if !ok {
		want = 1
	}
	if len(fields) != want {
		return fmt.Errorf("%s takes %d argument(s), got %d", cmd, want, len(fields))
	}
	rep := r.T.Audio()
	if strings.HasSuffix(cmd, "-sound") {
		if err := rep.CheckPattern(arg); err != nil {
			return err
		}
	}
	switch cmd {
	case "audio-mark":
		r.audioMark = rep.Seq
	case "wait-sound":
		if err := r.wait(ctx, term.Cond{Sound: arg, SoundAfter: r.audioMark}); err != nil {
			return fmt.Errorf("waiting for sound %q: %w; %s", arg, err, r.T.Audio().Heard(r.audioMark))
		}
		r.audioMark = r.T.Audio().Plays(r.audioMark, arg)[0].Seq
	case "expect-sound":
		if len(rep.Plays(r.audioMark, arg)) == 0 {
			return fmt.Errorf("sound %q did not play; %s", arg, rep.Heard(r.audioMark))
		}
	case "reject-sound":
		if plays := rep.Plays(r.audioMark, arg); len(plays) > 0 {
			return fmt.Errorf("sound %q played: %s", arg, plays[0])
		}
	case "expect-music":
		now, playing := rep.On(audio.Music)
		if arg == "none" {
			if playing {
				return fmt.Errorf("music %q is playing, expected none", now.Sound)
			}
			return nil
		}
		if err := rep.CheckPattern(arg); err != nil {
			return err
		}
		if !playing {
			return fmt.Errorf("no music is playing, expected %q; %s", arg, rep.Heard(0))
		}
		if !now.Matches(arg) {
			return fmt.Errorf("music %q is playing, expected %q", now.Sound, arg)
		}
	case "reject-audio-errors":
		if rep.Errors == 0 {
			return nil
		}
		msg := fmt.Sprintf("%d audio command(s) failed:", rep.Errors)
		for _, e := range rep.Events {
			if e.Failed() {
				msg += "\n  " + e.String()
			}
		}
		return fmt.Errorf("%s", msg)
	case "audio-log":
		switch arg {
		case "":
			fmt.Fprint(r.Out, rep.Text(0))
		case "json":
			_, err := r.Out.Write(rep.JSON())
			return err
		default:
			return fmt.Errorf("audio-log takes nothing or json, got %q", arg)
		}
	case "audio-save":
		dir := arg
		if !filepath.IsAbs(dir) && r.Dir != "" {
			dir = filepath.Join(r.Dir, dir)
		}
		if err := rep.Save(dir); err != nil {
			return err
		}
		fmt.Fprintf(r.Out, "saved %d clip(s) and %s\n", len(rep.Clips), filepath.Join(dir, audio.ManifestFile))
	}
	return nil
}
