## ADDED Requirements

### Requirement: The lyrics panel preserves space for the current track

The audio stage SHALL keep artwork and metadata bounded beside lyrics and distinguish pending lyrics from an empty result. The panel SHALL delay loading placeholders by 120 ms and respect reduced motion.

#### Scenario: A slow local lyrics read

- **WHEN** the lyrics read stays pending for 120 ms
- **THEN** the busy panel shows placeholders until the read resolves

#### Scenario: No lyrics for the track

- **WHEN** the current track has no nonblank lines
- **THEN** the panel shows the localized empty state without seek controls
