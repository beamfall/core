## ADDED Requirements

### Requirement: Master playlists declare absent in-band captions

The server SHALL declare `CLOSED-CAPTIONS=NONE` on every HLS variant whose video it re-encodes or
that carries no video, so players offer no closed-caption option that the stream does not carry. A
variant that copies the source video unchanged SHALL NOT make that declaration.

#### Scenario: Re-encoded ladder

- **WHEN** a client opens the master playlist of a transcoded session
- **THEN** each `EXT-X-STREAM-INF` line carries `CLOSED-CAPTIONS=NONE`

#### Scenario: Copied video

- **WHEN** a session copies the source video and transcodes only the audio
- **THEN** its variant has no `CLOSED-CAPTIONS` attribute

#### Scenario: Precomputed rendition

- **WHEN** a client opens a precomputed or encrypted rendition's master playlist
- **THEN** its variant carries `CLOSED-CAPTIONS=NONE`

### Requirement: Re-encodes drop source A53 captions where the encoder allows

A re-encode SHALL tell the encoder not to write the source's A53 (CEA-608/708) caption side data
when the encoder supports that switch (libx264, h264_videotoolbox).

#### Scenario: Software encode

- **WHEN** a rung is re-encoded with libx264
- **THEN** the FFmpeg arguments include `-a53cc 0`
