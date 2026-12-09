## ADDED Requirements

### Requirement: The live master declares CODECS only when it is exact

Core SHALL declare CODECS on a live HLS master variant only when the encoder writes exactly that
value. An encoded H.264 rung of 1080p or smaller encoded by libx264 with AAC-LC audio SHALL declare
`avc1.64002a,mp4a.40.2`, and the libx264 encode SHALL pin High profile and level 4.2. Any other
variant SHALL omit CODECS.

#### Scenario: A software-encoded session starts

- **WHEN** a session whose H.264 encoder is libx264 writes its master playlist
- **THEN** each H.264 rung of 1080p or smaller declares `avc1.64002a,mp4a.40.2`, and the init
  segment libx264 writes carries that profile and level

#### Scenario: The encoder is hardware or unknown

- **WHEN** the session's H.264 encoder is a hardware encoder, or the transcoder reports no encode policy
- **THEN** the master declares no CODECS
