# agentterm

A headless terminal built for agents. It runs one terminal program, lets an
agent send keys and mouse events, resize the window, and take PNG snapshots
that include Kitty graphics, all over MCP. No GUI terminal, browser or screen
recording permission is needed.

Status: under construction. Progress is tracked in the issues.

## Layout

| Package | Purpose |
|---|---|
| `vt` | Terminal emulator: text grid, cursor, modes, scrolling, replies |
| `kitty` | Kitty graphics protocol: image store, placements, replies |
| `render` | Composes the screen and images into a PNG |
| `input` | Encodes keys, text and mouse events for the program's modes |
| `session` | Runs a program (PTY) or connects to a host (SSH) and ties it together |
| `mcpserver` | The MCP tools agents use |
| `cmd/agentterm` | The command-line tool |
