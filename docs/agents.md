# Using agentterm from an AI agent

agentterm lets an agent run any terminal program and see what it draws:
screen text, exact colours, Kitty graphics, and PNG screenshots. This guide
has three parts:

1. **Set up once.** Register one generic MCP server with each agent client.
2. **Give the agent the general rules.** Paste one block into the agent's
   global instructions.
3. **Add a launch recipe to each project.** A few lines in the project's
   AGENTS.md or CLAUDE.md saying how to start it.

No per-app MCP servers are needed: the `start` tool on an `--open` server
takes the command, working directory and environment.

## 1. Set up once

```sh
go install github.com/pridkett/agentterm/cmd/agentterm@latest
```

Register `agentterm mcp --open` with your agent:

| Client | How |
|---|---|
| Claude Code | `claude mcp add --scope user agentterm -- agentterm mcp --open` |
| Codex CLI / IDE | in `~/.codex/config.toml`: `[mcp_servers.agentterm]`, then `command = "agentterm"` and `args = ["mcp", "--open"]` |
| Any client that takes JSON | `{"mcpServers": {"agentterm": {"command": "agentterm", "args": ["mcp", "--open"]}}}` |

The client needs to be able to run local programs (stdio MCP servers).
Hosted chat apps that can't launch local commands can't use agentterm. An
agent with only a shell can still use `agentterm run --script` (see below).

Server flags set the defaults that `start` can override: `--cols 80 --rows 24
--cell 10x20 --profile kitty`. Add `--record DIR/session.cast` to keep a
replayable recording of every session, or `--view 127.0.0.1:7681` to watch
the agent's terminal live in a browser.

An `--open` server runs whatever command the agent asks for, with your
user's permissions, like the agent's own shell tool. Use a locked server
(`agentterm mcp -- PROGRAM ARGS`) where that matters.

## 2. Rules for the agent

Paste this into the agent's global instructions (`~/.claude/CLAUDE.md`,
`~/.codex/AGENTS.md`, or your client's equivalent):

````markdown
## Terminal UIs: use agentterm, look before you judge

When you build, debug or review a program with a terminal UI (TUI,
full-screen CLI, curses app, BBS door, anything using Kitty graphics), run it
in the `agentterm` MCP server and look at what it draws. Don't reason about
layout from the source alone.

Starting:
- `start` with `command` (argv list), `dir`, `env` (["KEY=VALUE"]), `cols`,
  `rows`, `profile`. One program runs at a time; `start` replaces it, and
  `stop` hangs up (SIGHUP).
- Get the launch command from the project's AGENTS.md/CLAUDE.md "agentterm"
  section if it has one. Otherwise work it out from the README or build
  files, and offer to add a recipe (see the agentterm guide).
- To reach a remote or BBS-style app, start `ssh` itself as the command,
  e.g. `["ssh", "-p", "2222", "user@host"]`.

Looking:
- `screenshot` is the truth. If the program draws with Kitty graphics, the
  screen text can be stale or empty. After any action that changes the UI,
  take a screenshot, or pass `screenshot: true` to the action, and look at it.
- `screen` gives text, cursor and modes cheaply. Use it for text UIs and
  to find what to type, not to judge visuals.
- `inspect` reports exact colours and attributes for a region.
- `graphics_log` lists every image the program sent, with sizes and
  errors. Use it to confirm a redraw happened and to catch protocol errors.
- Animation never shows in one screenshot. When the screen header says a
  Kitty animation is playing, or a UI is meant to move (hover effects,
  transitions, sprites), use `capture` (`fps`, `duration_ms`, `keys` to
  trigger it) and look at the contact sheet. Each frame is labelled with its
  time and how much changed. Use `return: "changes"` to see the changed frames
  highlighted. Pass `baseline: "previous"` to check that a fix changed only
  what you meant to.
- `screenshot` with `diff_previous: true` shows exactly what an action
  changed, which is useful when a redraw should touch only one region.

Listening:
- For a program with sound, `start` with `audio: "mix"` and `audio_names`
  set to its sound directories. Each result then lists the sounds since your
  last input. Use `wait_for` with `sound` to wait for one, and `audio_log`
  for volumes, timing, errors and (with `out_dir`) the clips themselves.

Acting and waiting:
- `keys` takes names: enter, esc, tab, up, f1, ctrl+c, a single character.
  `type` sends text (`enter: true` to submit). `mouse` takes `col`/`row`
  counted from 1; with the default 10x20 cells, screenshot pixel (x, y) is
  col x/10+1, row y/20+1.
- In a menu you haven't seen in this run, read the screen before each key.
  Single-letter keys differ between screens (G may be "Goodbye" on one and
  "Graphics" on the next), and a "pause" prompt swallows the next key.
  Wait for the text of the screen you expect (`wait_for`) before acting on it.
- Never sleep. Use `wait_for` with `text` or `regex` for text UIs,
  `images: 1` when you expect a Kitty redraw, `gone` for spinners, and
  `quiet_ms: 1000` when unsure.

What to check in a UI change:
- The screen you changed, at the default size, compared against what it
  was meant to look like.
- Resizing: `resize` to a large size (120x40) and a small one (60x20), wait,
  then screenshot. A good UI redraws to fit, and Kitty images come back at
  the new pixel size (check `graphics_log`).
- Fallbacks: `profile: "ansi"` or `"plain"` for terminals without graphics,
  and `"kitty-silent"` for a terminal that claims Kitty but never answers.
- Non-ASCII input and names (e.g. "Zoë"), and the keys that go back or quit.

Hygiene:
- Programs keep state between runs, and `stop` is a dropped connection. A
  later run may land on a "resume" or "already in use" screen. Use a fresh
  data directory or test fixture when you need a known starting point, and
  read the screen before assuming where you are.
- Report visual bugs with the terminal size, the exact keys that reproduce
  them, and the screenshot.
````

## 3. A launch recipe in each project

The rules above are general; each project adds what's specific to it. Put a
short section in the project's AGENTS.md or CLAUDE.md:

````markdown
## agentterm

- Start: `command: ["./bin/myapp", "--data", "testdata/world"]`,
  `dir: "<repo root>"`, `cols: 80`, `rows: 25`
- Build first: `go build -o bin/myapp ./cmd/myapp`
- Graphics: on with `env: ["MYAPP_KITTY=1"]`; without it the app uses ANSI.
- Clean state: `./bin/myapp reset --data testdata/world` before a run.
- Ready when: the title screen appears (`wait_for` text "Press any key", or
  `images: 1` in Kitty mode).
- Leave with: `q`, then `y`.
````

Only the start command is essential. The rest saves the agent from
rediscovering it on every run.

### Example: a BBS door game

````markdown
## agentterm

- Build: `go build -o bin/bre ./cmd/bre`
- World: unpack `bre0987.arj` into a scratch dir once, then
  `bin/bre autoreset -d WORLD` for a fresh game before each run.
- Start: `command: ["bin/bre", "-d", "WORLD", "-a", "Tester"]`,
  `env: ["RENEGADE_KITTY_GRAPHICS=1"]` for the Kitty UI.
- A fresh world goes from the title straight to "Name your Realm"; an empty
  name quits the game.
- Through the BBS: `command: ["ssh", "-p", "2222", "-o",
  "StrictHostKeyChecking=accept-new", "bbs@127.0.0.1"]` (the `bbs` name goes
  to the board's own login prompt). Log in, turn on Kitty graphics under
  U (Your account) → G → Y, then open D (Door games).
````

## Without MCP: scripts

An agent with only a shell, or a regression test, can run the same steps from
a script:

```sh
agentterm run --cols 80 --rows 25 --env MYAPP_KITTY=1 --script check.txt -- ./bin/myapp
```

```
timeout 20s
wait-images 1          # title drawn
keys enter
line Zoë               # type, then Enter
wait-images 1
shot name.png          # saved next to the script, or under --out DIR
resize 60 20
wait-images 1
shot small.png
expect Zoë             # fail unless the screen text contains it
log                    # print the Kitty graphics log
```

Commands: `wait`, `wait-regex`, `wait-gone`, `wait-images N`,
`wait-quiet DUR`, `wait-exit`, `timeout DUR`, `keys`, `type`, `line`,
`paste`, `click COL ROW`, `mouse BUTTON ACTION COL ROW`, `resize COLS ROWS`,
`cell W H`, `settle`, `sleep`, `expect`, `reject`, `screen`,
`shot FILE [c r w h]`, `inspect [c r w h]`, `log`, and the sound checks in
[audio-capture.md](audio-capture.md). The run fails with the
line number and the screen text if a wait times out or an `expect` fails.

`--record session.cast` saves the session. `agentterm replay --at 5 --shot
frame.png session.cast` renders any moment of it later.
