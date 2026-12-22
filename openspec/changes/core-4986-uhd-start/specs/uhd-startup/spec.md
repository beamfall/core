## ADDED Requirements

### Requirement: Reduce UHD startup latency

The system SHALL reduce initial waiting for UHD on-demand transcodes. Use aligned two-second segments for live video transcode ladders offering UHD. Preserve the existing grids for other sessions.

#### Scenario: Start a UHD stream

- **WHEN** the negotiated live ladder includes a video encode above 1080 lines
- **THEN** all variants MUST use the same two-second grid for encoding, advertised durations, resume and seeking
