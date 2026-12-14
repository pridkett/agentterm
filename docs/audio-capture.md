# Audio capture

agentterm captures the sound a program sends with the
[Terminal Audio Protocol](https://gist.github.com/sopyb/ec682c9dbb1899f70039b6e81b0b546c)
(TAP, `ESC _ A` sequences), so a test can check which sounds played, when, on
which bus and how loud. It can also save the clips. Nothing reaches a speaker.

## Turn it on

Every audio command is captured in every mode. The mode decides how the
terminal answers a program that asks whether it has sound:

| `--audio` | Answer to the query | Use it for |
|---|---|---|
| `off` (default) | none | checking that a program stays silent |
| `clips` | effects: Ogg Opus and 16-bit PCM | terminals without the music extension |
| `mix` | effects and a music bus (`rg-mix-1`) | normal testing |

A program that asks first, as Renegade does over SSH and on the local
console, sends nothing while audio is `off`. A door game does not ask: it
reads the `audio` field of its launch context. When you start a door without
its board, put that field in the context:

```sh
agentterm run --audio mix --script play.txt \
  --env 'RENEGADE_CONTEXT_JSON={"version":1,"player_id":1,"alias":"Tester","seconds_left":3600,"kitty_graphics":true,"terminal":{"cols":100,"rows":30},"audio":{"profile":"tap-clips-1","formats":["ogg/opus","raw/s16le"],"extensions":["rg-mix-1"]}}' \
  -- mydoor
```

## Name the sounds

Programs pick clip IDs at random, so a test cannot rely on them. Point
`--audio-names` at the program's sound files (`.ogg`, `.opus`, `.s16le`,
`.pcm` or `.raw`) and a clip with the same bytes is reported by its path
there, without the extension: `move`, `music/title`. Other clips are reported
by hash. The option can be repeated, for a board and its doors.

A check takes one of these:

- a name, or its last part (`title` matches `music/title`)
- `any`, `bus:effects` or `bus:music`
- `sha:HASH`, with at least 8 digits

A name that no loaded file has is an error that lists the known names, so a
typo cannot pass a "did not play" check.

## Surfaces

| Where | How |
|---|---|
| MCP | `start` with `audio` and `audio_names`; results list the sounds since your last input and the music playing; `wait_for` with `sound`; `audio_log` (`last`, `json`, `out_dir`) |
| Script | `wait-sound`, `expect-sound`, `reject-sound`, `expect-music NAME` or `none`, `audio-mark`, `reject-audio-errors`, `audio-log [json]`, `audio-save DIR` |
| CLI | `agentterm run --audio mix --audio-names DIR --audio-out DIR`; `agentterm audio [--json] [--names DIR] [--out DIR] [--expect SOUND] CAST` for a `--record` cast |

```text
wait-sound bus:music      # the menu music started
expect-music grid         # and it is this track
audio-mark                # ignore sounds before this point
keys down
wait-sound move           # moves the mark past the sound it found
reject-sound error
reject-audio-errors
```

Saved clips are the uploaded bytes: Opus as `.ogg`, PCM with a `.wav` header.
`audio.json` beside them (`agentterm.audio.v1`) lists the clips, the events
and what was playing. Clips the program deleted are saved too.

## Errors

agentterm refuses what Renegade's browser terminal would drop without a word,
and says why: a play of a clip that was never uploaded, a broken or oversized
clip, a cue over two seconds, music over three minutes, more than 128 clips
held. Look for them with `reject-audio-errors` or in `audio_log`.

## Limits

- Opus clips are checked and saved but not decoded, so agentterm cannot tell
  that a clip is silent or sounds wrong, and it does not write a mix of what
  a person would hear.
- Only complete clips sent inline are supported. TAP's streaming, seeking and
  file or shared-memory transfers are refused.
- Sounds do not pause when the program switches between the main and
  alternate screens, as full TAP asks; Renegade's browser terminal does not
  do this either.
- SyncTERM audio and the terminal bell are not captured.
