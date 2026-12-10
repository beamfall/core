# Morph the waveform seek bar between tracks

Ticket: CORE-4041 (`queue:core:main`).

## Why

The owner asked for a transition on the Now Playing waveform when switching songs (2026-12-10).
Today the seek bar's bars snap from one track's peaks to the next, and the played fill jumps from
wherever the last track ended back to the start.

## What Changes

- `WaveformBars` (`internal/web/app/src/areas/viewer/player/WaveformBars.tsx`) keeps the heights it
  last drew and, when the peaks change, morphs every bar from its drawn height to the new height,
  staggered left to right (about 550 ms in all). One `requestAnimationFrame` loop writes the two SVG
  paths directly; React does not re-render per frame.
- When the new peaks are not loaded yet the bars settle to the flat placeholder and morph again when
  they arrive; bars never drop below the placeholder hairline.
- A change during a morph restarts it from the heights on screen.
- The played fill's clip eases back over the same span while a morph runs.
- With `prefers-reduced-motion: reduce`, or on a width change, the bars swap at once.

UI motion in the web host only; no Oscillux visual effect, wire or server change.
