# Add a bounded low-delay interactive encode recipe

Ticket: CORE-205 (`queue:core:main`).

## Why

Beamfall's existing FFmpeg paths target segmented media playback. Their HLS/CMAF muxers, normal
rate-control policy, and optional quality lookahead are incompatible with remote-play latency. The
first CORE-205 media slice needs a separately validated codec plan before signaling, RTP, WebRTC,
an emulator adapter, or runtime allocation can depend on it.

## What Changes

- Add a bounded H.264 and Opus interactive encode profile and immutable FFmpeg argument plan.
- Require an exact interactive-recipe probe in addition to Core's ordinary H.264 hardware probe;
  the ordinary playback probe alone cannot authorize interactive hardware.
- Require no B-frames, lookahead, frame reordering, segment muxer, file output, or transport.
- Bound capture input queueing, resolution, frame rate, bitrate, GOP, Opus packet duration, and
  channel count.
- Keep process spawn, media packetization, PLI handling, session authority, and adaptation outside
  this slice.
- Accept only the canonical 8-bit SDR BT.709 limited-range capture format and emit matching H.264
  High Profile Level 4.2 metadata; unknown color, HDR, wide-gamut, and 10-bit input fail closed.

## Non-goals

- Starting FFmpeg or opening a socket, pipe, RTP, WebRTC, relay, or emulator session.
- Claiming that a syntactically valid encoder plan meets input-to-photon acceptance budgets.
- Adding HEVC, AV1, surround audio, HDR, arbitrary frame rates, or unverified encoder options.
