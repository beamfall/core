## ADDED Requirements

### Requirement: Copied-video HLS advertises the selected source rate

When an HLS rendition stream-copies video and transcodes only audio, playback negotiation and the
served HLS master SHALL advertise the same signed bandwidth. When the selected file's bitrate is
known, that bandwidth SHALL be no lower than the whole-file source bitrate plus the audio/mux
allowance, and SHALL never be lower than the legacy copied-video fallback. When the bitrate is
unknown or a legacy grant carries no value, the server SHALL retain the fallback.

#### Scenario: High-bitrate remux

- **WHEN** a selected source file has a known 100 Mbit/s average bitrate and playback copies its video
- **THEN** playback info and the HLS master advertise at least 100 Mbit/s plus the audio/mux allowance

#### Scenario: Unknown source bitrate

- **WHEN** duration or file size is unknown and playback copies the video
- **THEN** playback info and the HLS master advertise the legacy copied-video fallback

#### Scenario: Signed reconstruction

- **WHEN** the byte route reconstructs an audio-copy session from its HLS grant
- **THEN** it uses the copied-video bandwidth signed by playback negotiation

