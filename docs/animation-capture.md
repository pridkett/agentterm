# Animation capture: plan and reference

## Problem

A screenshot is one instant. Agents reviewing Kitty-graphics UIs could not
check animation, for two reasons:

1. agentterm answered Kitty animation commands (`a=f`, `a=a`, `a=c`) with
   `EINVAL`. Programs that edit images in place (bbs-common's `kitty.Frame`
   with `EditInPlace`) or play terminal-side animation drew nothing new.
   Probing programs also concluded that frames were unsupported.
2. There was no way to sample the screen over time, compare samples, or
   compare one run with another.

## Design

**Animation in the emulator (`kitty/animation.go`).** Each image can carry a
frame list. Frame 1 is the image itself.

- `a=f` appends frames (`c=` base frame, `Y=` background, `x,y` offset,
  `z=` gap, `X=1` replace). With `r=` it edits a frame in place.
- `a=a` sets the playback state (`s=1/2/3`), the current frame (`c=`), a
  frame's gap (`r=`+`z=`) and the loop count (`v=`).
- `a=c` copies a rectangle between frames.
- Frames are copied on write, so a screenshot that is still drawing never
  sees half an edit.
- Playback is not a timer. The frame shown is computed from the store's
  clock when a screen is drawn (`Store.LayersAt`), so a render at time T is
  exact and deterministic. A replay sets the clock to the recording's time.
- Gapless frames (negative `z`) are skipped by playback, which is how sprite
  sheets are stored.

**Capture (`capture` package).** The package does not depend on the
terminal. `Record` calls a `Source(at time.Time) image.Image` at the frame
rate, and has two modes:

- **Real time** (the default) waits between samples, so a program's own
  redraws and Kitty playback both show.
- **Virtual** steps the clock by 1/fps and renders back to back. It is exact
  and instant for Kitty playback, and for replays, where the player advances
  the cast to each sample time.

**Diffs.**

- `Compare` counts changed pixels, with an optional per-channel tolerance.
  It groups changed tiles (16 px) into connected regions with exact pixel
  bounds and returns a mask.
- `Highlight` dims the image and paints the changes red, with each region
  outlined.
- `CompareRuns` pairs two captures frame by frame. It is meant for "before
  and after my change" and for regression checks in CI.

**Outputs.** `Capture.Write` produces:

- `frame-NNNN.png`
- `change-NNNN.png`
- `contact.png`, where each frame is labelled `#i Nms X%`. Unchanged frames
  are greyed out and changed regions are outlined.
- `capture.gif`, which uses the recorded timing and merges repeated frames.
- `manifest.json` (`agentterm.capture.v1`).

`Load` reads a capture back in for comparison.

## Surfaces

| Where | How |
|---|---|
| MCP | `capture` (fps, duration_ms, max_frames, virtual, keys, out_dir, baseline, return: contact, changes, gif or none, crop and scale), `diff_images`, `screenshot` with `diff_previous`. The screen header notes when a Kitty animation is playing. |
| Script | `capture DIR [fps=] [for=] [virtual] [keys=a,b] [baseline=DIR] [max-diff=PCT]` |
| CLI | `agentterm replay --fps N --capture DIR [--from S] [--at S] CAST`, `agentterm diff A B [--out] [--tolerance] [--json]` (exits 1 on differences) |

## Limits

- Real-time sampling is only as fast as rendering. At a large size, a frame
  takes a few milliseconds, and the manifest records the actual times.
- Captures are capped at 60 fps, and MCP captures at 30 s. The default cap
  is 300 frames, or 2000 frames for a replay.
- The GIF uses the web-safe palette with dithering. It is a preview, and the
  PNG frames are exact.
