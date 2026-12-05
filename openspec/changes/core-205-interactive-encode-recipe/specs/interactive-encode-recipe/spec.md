## ADDED Requirements

### Requirement: Interactive encode profiles are closed and bounded

Core SHALL accept only even 640..1920 pixel widths, even 360..1080 pixel heights, 30 or 60 frames
per second, 500..20000 kbps H.264 video, 32..256 kbps stereo Opus audio, and 5 or 10 millisecond
Opus frames. Input SHALL explicitly declare the canonical 8-bit SDR BT.709 limited-range YUV420P
capture format. Invalid or unknown profiles SHALL fail before an encoder or resource is allocated.

#### Scenario: Profile exceeds the first-slice ceiling

- **WHEN** a caller requests 4K, 120 fps, an odd dimension, or an out-of-range bitrate
- **THEN** plan construction fails without returning partial arguments

#### Scenario: Capture color is unknown or HDR

- **WHEN** a caller omits the capture format or supplies HDR, wide-gamut, full-range, or 10-bit input
- **THEN** plan construction fails instead of silently converting it through YUV420P or NV12

### Requirement: Interactive plans are not playback transcodes

An interactive plan SHALL contain codec and queue arguments only. It SHALL NOT contain HLS, DASH,
CMAF, fragmented MP4, a segment duration, a file path, a network endpoint, an output muxer, or an
overwrite flag. A later authenticated transport SHALL own packetization and output attachment.

#### Scenario: Plan is inspected before transport exists

- **WHEN** Core creates a valid interactive plan
- **THEN** the plan has no output destination, muxer, segmenter, URL, or file-writing argument

### Requirement: H.264 encoding has no intentional reorder queue

The plan SHALL set the following video input's packet queue to one packet, preserve input timestamps,
disable B-frames, lookahead, scene-cut keyframes, and multi-frame asynchronous depth where supported,
and use a closed encoder-specific low-delay preset. Its GOP SHALL be at most one second. This packet
queue SHALL NOT be represented as a bound on capture, decoder, encoder, audio, or output queues;
the spawn/runtime slice SHALL bound and measure each of those independently.

#### Scenario: Verified hardware is unavailable

- **WHEN** no verified H.264 hardware encoder is selected or policy requires software
- **THEN** the plan uses libx264 with `zerolatency`, no B-frames, no lookahead, and a bounded GOP

### Requirement: Hardware selection cannot widen capability

Core SHALL select hardware only when both the ordinary H.264 probe and a separate exact
interactive-recipe probe verified the same accelerator, low-power mode, ordered arguments, and
effective FFmpeg build. The current encode policy SHALL allow it. A missing, stale, failed, or
mismatched interactive verdict SHALL fall back to software and SHALL NOT advertise hardware.

#### Scenario: Operator selects software-only policy

- **WHEN** a verified GPU exists but the current encode policy is software-only
- **THEN** the interactive plan uses libx264 and contains no GPU device or hardware encoder option

#### Scenario: Only the playback recipe was probed

- **WHEN** the ordinary H.264 probe passed but no exact interactive-recipe verdict exists
- **THEN** the plan uses libx264 and Core does not advertise interactive hardware encoding

### Requirement: Output color and H.264 shape are explicit

Every plan SHALL emit 8-bit YUV420P-compatible H.264 High Profile Level 4.2 with BT.709 primaries,
transfer, matrix, and limited range. Hardware ingest MAY use NV12 only as an explicit equivalent
8-bit 4:2:0 representation. The plan SHALL NOT infer or preserve unknown source color metadata.

#### Scenario: Canonical capture reaches a hardware uploader

- **WHEN** a verified VA-API, QSV, or AMF recipe requires NV12 ingest
- **THEN** the plan explicitly converts canonical YUV420P to 8-bit NV12 and still signals BT.709 limited output

### Requirement: Backend rate control is closed but still requires probing

The reviewed recipes SHALL select explicit low-delay rate control: NVENC CBR, QSV low-delay BRC,
VA-API CBR, VideoToolbox constant bit rate, and AMF CBR. All SHALL use a one-frame bitrate-buffer
intent. Exact interactive probing and runtime queue/latency gates SHALL still determine availability;
these arguments alone SHALL NOT be called deterministic performance evidence.

#### Scenario: Backend rejects its closed rate-control recipe

- **WHEN** the exact interactive probe rejects an option or misses its queue/timing gate
- **THEN** that hardware recipe is unavailable and the plan falls back to software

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
