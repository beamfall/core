## ADDED Requirements

### Requirement: Interactive encode profiles are closed and bounded

Core SHALL accept only even 640..1920 pixel widths, even 360..1080 pixel heights, 30 or 60 frames
per second, 500..20000 kbps H.264 video, 32..256 kbps stereo Opus audio, and 5 or 10 millisecond
Opus frames. Invalid profiles SHALL fail before an encoder or resource is allocated.

#### Scenario: Profile exceeds the first-slice ceiling

- **WHEN** a caller requests 4K, 120 fps, an odd dimension, or an out-of-range bitrate
- **THEN** plan construction fails without returning partial arguments

### Requirement: Interactive plans are not playback transcodes

An interactive plan SHALL contain codec and queue arguments only. It SHALL NOT contain HLS, DASH,
CMAF, fragmented MP4, a segment duration, a file path, a network endpoint, an output muxer, or an
overwrite flag. A later authenticated transport SHALL own packetization and output attachment.

#### Scenario: Plan is inspected before transport exists

- **WHEN** Core creates a valid interactive plan
- **THEN** the plan has no output destination, muxer, segmenter, URL, or file-writing argument

### Requirement: H.264 encoding has no intentional reorder queue

The plan SHALL set the input thread queue to one frame, preserve input timestamps, disable
B-frames, lookahead, scene-cut keyframes, and multi-frame asynchronous depth where supported, and
use a closed encoder-specific low-delay preset. Its GOP SHALL be at most one second.

#### Scenario: Verified hardware is unavailable

- **WHEN** no verified H.264 hardware encoder is selected or policy requires software
- **THEN** the plan uses libx264 with `zerolatency`, no B-frames, no lookahead, and a bounded GOP

### Requirement: Hardware selection cannot widen capability

Core SHALL select only the H.264 encoder already verified by its hardware probe and allowed by the
current encode policy. Unknown, unverified, HEVC, and AV1 encoders SHALL NOT enter the interactive
plan. Unsupported accelerator-specific low-delay recipes SHALL fail closed to software.

#### Scenario: Operator selects software-only policy

- **WHEN** a verified GPU exists but the current encode policy is software-only
- **THEN** the interactive plan uses libx264 and contains no GPU device or hardware encoder option

### Requirement: Opus packets are explicitly low delay

The audio plan SHALL use libopus at 48 kHz stereo, the low-delay application, and the selected 5 or
10 millisecond frame duration. It SHALL contain a bounded bitrate and SHALL NOT copy source audio.

#### Scenario: Caller requests ordinary Opus framing

- **WHEN** a caller requests a 20 millisecond or unbounded Opus frame
- **THEN** plan construction fails rather than silently increasing interactive latency

### Requirement: A plan is not latency evidence

Plan construction SHALL make no availability or latency claim. A future spawn and transport slice
SHALL separately prove encoder/decode timing, queue age, frame dropping, PLI recovery, and physical
input-to-photon budgets on the selected device and shall refuse or degrade when those gates fail.

#### Scenario: Hardware accepts the planned arguments

- **WHEN** an encoder starts successfully with a valid plan
- **THEN** Core still does not advertise remote-play capability until the independent runtime gates pass

