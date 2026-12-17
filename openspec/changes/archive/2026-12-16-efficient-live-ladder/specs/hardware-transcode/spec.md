## ADDED Requirements

### Requirement: Bandwidth-constrained HD playback

With an explicit streaming ceiling the server SHALL offer a lower-rate HD tier only when the corresponding H.264 peak exceeds that ceiling, the alternative whole variant fits, the client declares the codec, the encoder is verified and the operator and device policies allow it. The server SHALL bind these choices to the grant, retain existing H.264 renditions and refuse to substitute H.264 bytes inside a hardware-only variant.

#### Scenario: Constrained capable client

- **WHEN** a 1080p source has a 6 Mbit/s streaming ceiling and HEVC Main is available on both ends with stereo AAC
- **THEN** playback includes an HEVC 1080p alternative and the existing H.264 720p and 480p options

#### Scenario: Unsupported or disabled hardware

- **WHEN** the encoder is unverified or Console limits output to H.264
- **THEN** the new session omits the alternative

#### Scenario: Existing session

- **WHEN** the operator changes policy after a session starts
- **THEN** the session keeps its pinned policy and the signed choices
