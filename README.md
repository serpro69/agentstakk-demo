# Demo recordings

This branch holds the cut of the demo video in the [Agentstakk README](https://github.com/serpro69/agentstakk), and the scripts that produced it. It shares no history with `main` and is not meant to be merged.

The video shows one real run in this repository, recorded on 2026-11-28 in two Claude Code sessions:

- `/kk:design` from issue #1, then `/kk:review-design`, on Sonnet 5.5. Result: the design docs on `main` (`09df84f`).
- `/kk:implement` for Task 1 with `/kk:test`, a mutation check and two `/kk:review-code` rounds, on Opus 5.5. Result: draft PR #2 (`e50bcee`). The review rounds and the mutations the tests caught are recorded in that PR's `tasks.md`.

The sessions took 21 and 31 minutes. The video is 72 seconds: long stretches are sped up, each caption gives the real elapsed time of its stage, and nothing is staged or re-ordered.

## Files

| Path | What it is |
|---|---|
| `out/hero.cast`, `out/gif.cast` | The cut recordings ([asciicast v3](https://docs.asciinema.org/manual/asciicast/v3/)). Play them with `asciinema play`. |
| `out/*-captions.json` | Caption text and timing, in seconds of the cut. |
| `out/*-highlights.json` | Pixel boxes of the highlighted phrases, found in the emulated screen at each hold. |
| `out/hero.mp4` | The 72-second video, as in the Agentstakk README. The Agentstakk docs embed it from here. |
| `out/loop.gif` | The 12-second loop. |
| `timelines/` | Transcript events mapped to recording time, used to choose the cut points. |
| `compose.py` | The cut list. It turns the two source recordings into a cut recording, a caption timeline and highlight boxes. |
| `render.sh` | Renders a cut recording to GIF with [agg](https://github.com/asciinema/agg). |
| `mkvideo.py` | Adds the caption bar and highlights with ffmpeg, then writes the MP4 or the GIF loop. |
| `verify.py` | Fails if any screen state in a cut shows plan-usage values. |
| `screen.py` | Prints the emulated screen at given times, for picking hold frames. |

## What was removed

A cut replays the skipped parts of the source at zero delay, so the terminal reaches the right state. The file therefore contains nearly all of the session's terminal output, not only what is visible. Three things were removed from all of it:

- **Plan-usage meters in the statusline.** Claude Code repaints single characters, so matching text was not enough. `compose.py` replays every event in a terminal emulator and erases the meter values whenever they appear. `verify.py` checks the result.
- **The shell prompt's cloud and cluster context.** It is replaced with spaces of the same width. The strings come from `raw/private-strings.txt`, which is not published either.
- **Window-title sequences**, which carry the user and host name.

The source recordings are not published.

## Rebuilding

You need agg 1.9, ffmpeg with `drawtext`, Python 3 with [pyte](https://github.com/selectel/pyte), JetBrains Mono for the captions and JetBrainsMonoNL Nerd Font Mono for the terminal. Set `CAPTION_FONT_DIR` and `TERMINAL_FONT_DIR` if the fonts are not under `~/.local/share/fonts/`.

To rebuild the outputs from the cut recordings:

```bash
./render.sh hero 4.0 && python3 mkvideo.py hero        # out/hero.mp4
./render.sh gif 2.0 && python3 mkvideo.py gif          # out/loop.gif
```

Set `CRF` to change MP4 quality and `FPS` to change its frame rate. The defaults are 18 and 30; the published video uses CRF 25 to stay under GitHub's 10 MB upload limit.

`compose.py hero out` and `compose.py gif out` regenerate the cuts. They need the source recordings in `raw/`, or at the paths in `DESIGN_CAST` and `IMPLEMENTATION_CAST`.
