#!/usr/bin/env bash
# render.sh <name> <last-frame-seconds>: out/<name>.cast -> out/<name>.gif with the handoff theme and font.
set -euo pipefail
cd "$(dirname "$0")"
THEME=1e1e2e,cdd6f4,45475a,f38ba8,a6e3a1,f9e2af,89b4fa,f5c2e7,94e2d5,bac2de,585b70,f38ba8,a6e3a1,f9e2af,89b4fa,f5c2e7,94e2d5,a6adc8
agg --quiet --theme "$THEME" \
  --font-dir "${TERMINAL_FONT_DIR:-$HOME/.local/share/fonts/jetbrains-mono-nf}" \
  --font-family "JetBrainsMonoNL Nerd Font Mono,Noto Color Emoji" \
  --font-size 16 --idle-time-limit 30 --last-frame-duration "$2" --fps-cap 30 \
  "out/$1.cast" "out/$1.gif"
