# Add an isolated synthetic interactive benchmark fixture

## Ticket

CORE-205

## Why

Remote-play latency and stuck-input gates need a deterministic proof source before an emulator,
runtime adapter, WebRTC stack, or relay allocation exists. Ordinary playback fixtures cannot prove
that one accepted controller sequence caused one observable frame, and a production endpoint would
prematurely widen the internet-facing attack surface.

## What changes

- Add an offline internal fixture that consumes already-authorized synthetic controller samples.
- Generate fixed 1280x720 RGBA frames with a robust visual marker containing frame and input
  sequence numbers.
- Record bounded, monotonic input-capture, Core-receive, guest-apply, and frame-capture spans.
- Commit deterministic golden evidence and test marker decoding under bounded pixel noise.
- Keep the fixture free of network, filesystem, process, credential, grant, and authorization code.

## What does not change

- No production route, Graph field, listener, signaling path, transport, emulator, ROM, firmware,
  runtime adapter, or relay allocation is added.
- The fixture does not mint, parse, validate, or widen CORE-205 grants.
- The marker CRC detects accidental corruption only; it never authenticates input or transport.
- Existing playback and FFmpeg behavior is unchanged.
