## ADDED Requirements

### Requirement: Operators can request on-demand HLS renditions

The server SHALL default to pairing eligible HLS renditions. When enabled by
`BEAMFALL_HLS_ON_DEMAND=true` or `--hls-on-demand`, it SHALL encode only
the requested rendition while advertising the same ladder. An explicit flag
SHALL override the environment. Invalid nonempty boolean values SHALL fail startup.

#### Scenario: Viewer changes quality on demand

- **GIVEN** on-demand mode and a ladder offering 720p and 480p
- **WHEN** a viewer requests 720p followed by an uncached 480p segment
- **THEN** the server SHALL replace the 720p encoder with a 480p encoder and retain only one active transcode lease

#### Scenario: Operator keeps pairing

- **GIVEN** the environment enables on-demand mode
- **WHEN** the operator supplies `--hls-on-demand=false`
- **THEN** eligible sessions SHALL continue to emit the neighbouring rendition

#### Scenario: Limit faster motion search to eligible on-demand streams

- **GIVEN** an operator enables on-demand mode on Apple silicon
- **WHEN** the server encodes a simple progressive 8-bit SDR H.264 source at the balanced 720p 4000 kbps software H.264 rung
- **THEN** it MAY use faster motion search while retaining the configured rate limits
- **AND** other quality profiles and hardware encoders SHALL retain their existing motion search settings
