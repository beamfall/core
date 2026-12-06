## ADDED Requirements

### Requirement: Per-codec decoder ceilings bound every delivered HLS variant

When a video codec capability carries a positive `maxBitrate`, the server SHALL NOT advertise or
serve a live or precomputed HLS variant of that codec whose recorded whole peak bandwidth exceeds
the ceiling. The live ladder and signed byte-serving grant SHALL apply the same per-codec ceiling.
An incompatible precomputed rendition SHALL be skipped in favor of a compatible live rendition.

#### Scenario: H.264 live rung above the ceiling

- **WHEN** an H.264-capable client declares a ceiling below a live rung's video, audio and mux peak
- **THEN** that rung is absent from both playback-info and the master reconstructed from its token

#### Scenario: HEVC and H.264 have independent ceilings

- **WHEN** a client declares different positive ceilings for HEVC and H.264
- **THEN** each ladder codec is filtered only by its own whole-variant ceiling

#### Scenario: Cached rendition exceeds the decoder ceiling

- **WHEN** a ready precomputed rendition's recorded whole peak is above its codec capability ceiling
- **THEN** the cached rendition is skipped and playback falls back to a fitting live rendition

#### Scenario: Ceiling is below every live rung

- **WHEN** a positive codec ceiling is below every fixed live rung
- **THEN** the server offers a synthesized single-rung floor whose video, selected audio, and mux peak does not exceed that codec ceiling

#### Scenario: Ceiling cannot fund a video variant

- **WHEN** selected audio and mux overhead consume all of a positive codec ceiling
- **THEN** the server fails closed without advertising, signing, or serving a video variant for that codec
