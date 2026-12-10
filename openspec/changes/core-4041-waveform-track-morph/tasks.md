## 1. Implementation

- [x] Draft OpenSpec change `core-4041-waveform-track-morph` and validate with `openspec validate --all --strict`.
- [x] Morph `WaveformBars` heights on a peaks change with a staggered rAF loop writing the SVG paths directly; settle to the placeholder while peaks load; restart from drawn heights on interruption; swap at once under reduced motion or a width change.
- [x] Ease the played fill clip while a morph runs.
- [x] Unit tests for the morph, interruption, placeholder floor and reduced motion.
- [x] Biome, focused vitest, muted browser capture of a track change.
