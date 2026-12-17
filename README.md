# agentterm

A headless terminal built for agents. It runs one terminal program and lets an
agent:
- send keys, text and mouse events
- resize the window or change the cell size
- wait for the screen
- take PNG screenshots that include Kitty graphics
- check which sounds played, and save them

It works over MCP or from a script. No GUI terminal, browser or
screen-recording permission is needed.

It was built to develop the BBS door games in `pridkett/doorgames-*`. Nothing
in it is specific to them: it works with any program that runs in a terminal.

## Install

```sh
go install github.com/pridkett/agentterm/cmd/agentterm@latest
```

## Use it from an agent (MCP)

Lock a server to one program. The agent can start, restart and drive that
program, but nothing else:

```sh
claude mcp add lord -- agentterm mcp --cols 80 --rows 25 \
  --env RENEGADE_KITTY_GRAPHICS=1 -- lord -d ~/lord-world -a Tester
```

Or let the agent choose the command with `agentterm mcp --open`.
[docs/agents.md](docs/agents.md) has setup for Claude Code, Codex and other
MCP clients, rules to paste into an agent's instructions, and a per-project
launch recipe template.

The MCP tools:

| tool | does |
|---|---|
| `start` | fresh terminal (size, cell px, profile, env; `command` and `dir` on `--open` servers), optional `wait_for` text |
| `keys` / `type` | send input, then return the screen once output is quiet |
| `mouse` | click, press, release, drag, move or scroll at a cell (cells are numbered from 1) |
| `resize` | change the window's cells and/or the cell size in pixels |
| `wait_for` | wait for text, a regex, text gone, quiet, N new images, a sound, or exit |
| `screenshot` | PNG with Kitty images; crop to cells or scale; JSON state; `diff_previous` shows what changed since the last one |
| `capture` | record frames at a set fps (optionally pressing keys to start the animation): contact sheet, per-frame diffs, GIF, manifest; `baseline` diffs against an earlier capture |
| `diff_images` | compare two PNGs, two captures, or a PNG with the screen now; returns changed regions and a highlight image |
| `screen` | text and state without a picture |
| `graphics_log` | every Kitty graphics command and how it was answered |
| `audio_log` | every sound and audio command, with bus, volume and timing; optionally saves the clips |
| `stop` | hang up and report the exit |

## Connect to a BBS (SSH)

Instead of running a program, agentterm can dial a host. It asks for a PTY
with the window's pixel size and sends `COLORTERM`. It also passes on window
changes, so a BBS sees what a person's kitty would send:

```sh
claude mcp add bbs -- agentterm mcp --ssh bbs@127.0.0.1:62395 --ssh-insecure
agentterm run --ssh bbs@127.0.0.1:62395 --ssh-insecure --script login.txt
```

Authentication:
- `none` by default, which suits BBSes that log in on-screen.
- `--ssh-key FILE` and `--ssh-agent` offer keys.
- `--ssh-password-env VAR` reads a password from an environment variable,
  never from the command line.

Host keys are checked against `~/.ssh/known_hosts` (or `--known-hosts`).
`--ssh-insecure` skips the check, for local test boards only. Each `start`
dials a fresh connection.

## Use it from a script

```sh
agentterm run --env RENEGADE_KITTY_GRAPHICS=1 --script play.txt -- lord -a Tester
```

```text
timeout 15s
wait-quiet 800ms
shot title.png
keys enter
wait Enter realm
line some text
click 10 3
resize 100 30
cell 8 16
expect Day 0
log
```

Append `ctrl`, `shift` or `alt` to a click or mouse command. For example,
`click 10 3 ctrl` holds Ctrl through both press and release. Use
`mouse right click 10 3 shift alt` for a modified right click. For a drag,
repeat the modifiers on each `press`, `move` and `release` command.
The program must have enabled the corresponding mouse reports.

See `go doc github.com/pridkett/agentterm/script` for every command, and run
`agentterm keys` for the key names.

## Watch it live

`--view 127.0.0.1:7681` serves a read-only page that shows the screen,
Kitty images included. It updates as the program draws, so a person can
watch what an agent is doing:

```sh
claude mcp add lord -- agentterm mcp --view 127.0.0.1:7681 -- lord -a Tester
```

The view binds only to loopback addresses unless `--view-public` is given.

## Record and replay

`--record session.cast` writes each start as an asciicast v2 file (asciinema
can play it). The file holds output, input, window resizes, and a marker for
each cell-size change. `agentterm replay` feeds a cast back through the
emulator, so a bug can be looked at frame by frame, Kitty images included:

```sh
agentterm replay session.cast                         # screen text at the end
agentterm replay --at 12.5 --shot at12.png session.cast
agentterm replay --every 0.5 --out frames session.cast
```

## Capture animation

`capture` samples the screen at a set frame rate and writes
`frame-NNNN.png`, `change-NNNN.png` (changes in red, regions outlined),
`contact.png` (every frame labelled with its time and how much changed),
`capture.gif` and `manifest.json`. Real-time captures see both a program's
own redraws and Kitty playback. `virtual` captures render back to back on a
stepped clock: exact and instant for Kitty playback, but the program does not
advance. See [docs/animation-capture.md](docs/animation-capture.md).

```sh
# in a script: press a key, record 2s at 15 fps, fail on >0.5% drift
capture run2 fps=15 for=2s keys=a baseline=run1 max-diff=0.5
# from a recording, on the recording's clock
agentterm replay --fps 10 --capture frames --from 3 --at 6 session.cast
# compare two PNGs or two capture directories (exit 1 when they differ)
agentterm diff run1 run2 --out diffs
```

## Capture audio

Programs that play sound with the Terminal Audio Protocol can be tested too.
`--audio mix` answers their query for sound support, and `--audio-names`
gives each sound its file's name. Sounds are captured, not played. See
[docs/audio-capture.md](docs/audio-capture.md).

```sh
# in a script: wait-sound move, expect-music grid, reject-audio-errors, ...
agentterm run --audio mix --audio-names sounds/ --audio-out clips --script play.txt -- mydoor
# from a recording: list the sounds, fail unless one played
agentterm audio --names sounds/ --expect login session.cast
```

## Profiles

| profile | TERM | graphics |
|---|---|---|
| `kitty` (default) | xterm-kitty | answered and drawn |
| `kitty-silent` | xterm-kitty | never answered; tests a probe that times out |
| `ansi` | xterm-256color | none |
| `plain` | xterm | none, and no truecolor |

`--reply-delay 300ms` (or `reply_delay_ms` on `start`) holds back every answer
to the program's queries: cursor reports, device attributes and Kitty
replies. It acts like a slow or distant terminal, to test probe timeouts.

Some programs turn graphics on only when told to, not by probing. The door
games, for example, need `RENEGADE_KITTY_GRAPHICS=1` or a Renegade launch
context.

## What is supported

- **Emulator:** xterm/VT text, colors, scroll regions, the alt screen, modes,
  and the replies programs ask for: DA, DSR, window and cell size in pixels,
  and DECRQM.
- **Kitty graphics:** transmit, display, put, delete and query; PNG and raw
  RGB/RGBA data; zlib; chunked and file transfers. Placements can have an id,
  z-index, source rectangle, cell size and pixel offset. Images scroll with
  the text.
  - Images follow kitty's and Ghostty's storage rules, which xterm.js does not:
    each screen (main and alternate) has its own images, and a full clear
    (ED 2 or ED 3) frees every image left without a placement, including one
    uploaded but not yet placed. Upload, clear, then place fails with ENOENT
    here, as in those terminals; erasing with ED 0 keeps images.
  - A z-index below -1,073,741,824 draws under cells that set a background
    color; other negative values draw over cell backgrounds and under text.
  - Animation: frames (`a=f`, including in-place edits of the root frame),
    playback (`a=a`) and composition (`a=c`). Playback runs on the store's
    clock, so captures and replays show the frame a person would see.
  - Not supported: Unicode placeholders and shared memory. These are
    answered with an error, so a program's use of them is visible.
- **Rendering:** embedded Go Mono, with box-drawing and block characters
  drawn from geometry so BBS art joins without gaps.

## Compare with a real terminal

`agentterm conformance` holds test patterns where emulators often disagree:
box drawing, blocks, colors, wide characters, pending wrap, and Kitty
placement, z-order, scrolling and deletion. To compare one case:
1. Run `agentterm conformance show NAME` in kitty and screenshot the window.
2. Run `agentterm conformance render NAME out.png`, or `render-all DIR` for
   every case.
3. Compare the two images.

Known differences: dashed box lines are drawn solid and rounded corners
square; the diagonals ╱╲╳ and CJK use a fallback box.

## Layout

| Package | Purpose |
|---|---|
| `vt` | Terminal emulator: text grid, cursor, modes, scrolling, replies |
| `kitty` | Kitty graphics protocol: image store, placements, replies |
| `render` | Composes the screen and images into a PNG |
| `audio` | Terminal Audio Protocol capture: clips, sound events, saved files |
| `input` | Encodes keys, text and mouse events for the program's modes |
| `session` | Runs a program in a PTY (or attaches a transport) with wait conditions |
| `sshconn` | SSH transport: PTY with pixel size, env, window changes, host keys |
| `term` | Ties session, graphics and renderer into one terminal |
| `mcpserver` | The MCP tools agents use |
| `script` | The script player behind `agentterm run` |
| `record` | asciicast v2 recording and deterministic replay |
| `liveview` | Read-only live web view of the screen |
| `conformance` | Test patterns for comparing with a real terminal |
| `cmd/agentterm` | The command-line tool |
