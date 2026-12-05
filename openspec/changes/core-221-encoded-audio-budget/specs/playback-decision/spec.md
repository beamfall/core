## ADDED Requirements

### Requirement: Encoded HLS audio has one authoritative bandwidth budget

For a video HLS variant whose audio is encoded, Core SHALL derive the advertised peak from the
enforced video maxrate, the exact audio bitrate configured on FFmpeg, and the declared HLS/fMP4
overhead allowance. The same audio bitrate selector SHALL drive the encoder arguments and playback
bandwidth calculation.

#### Scenario: Stereo AAC is advertised

- **WHEN** a video rendition encodes stereo AAC at 192 kbit/s
- **THEN** its advertised bandwidth includes 192 kbit/s plus the mux allowance above its enforced
  video maxrate

#### Scenario: Surround E-AC-3 is advertised

- **WHEN** a video rendition encodes six-channel E-AC-3 at 448 kbit/s
- **THEN** playbackInfo and the live HTTP master advertise the same larger whole-stream peak

### Requirement: Whole-stream caps use the selected encoded-audio budget

Core SHALL compare a bitrate cap with video maxrate plus the selected encoded-audio and mux budget.
It SHALL omit a rung that fits only when audio is ignored. Calculations SHALL saturate instead of
wrapping for malformed or maximum integer inputs.

#### Scenario: Audio makes a rung exceed the cap

- **WHEN** a rung's video maxrate fits a cap but its video, selected encoded audio, and mux total do
  not
- **THEN** Core selects the next lower fitting rung and both decision and byte layers reconstruct it

#### Scenario: Arithmetic would overflow

- **WHEN** an internal bitrate input would overflow the platform integer while converting or adding
- **THEN** the calculated bandwidth saturates and cannot wrap below a cap

### Requirement: Copied-media peaks require source evidence

Core SHALL NOT use the encoded-audio budget to claim a peak for copied audio or copied video.
Copied-media peak work remains governed by CORE-220 and CORE-222.

#### Scenario: Audio is copied

- **WHEN** the selected HLS profile copies audio
- **THEN** this change preserves the existing copied-media path without inventing an encoded bitrate
