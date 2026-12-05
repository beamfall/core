# Bind and revoke remote-play authority safely

Ticket: CORE-205 (`queue:core:main`).

## Why

Emulator remote play adds a hostile-input boundary that ordinary media playback does not have. A
stolen or replayed input grant could operate another Profile's runtime, while a lost button-up or
late packet can leave a game receiving input after the user has disconnected. Existing Stream
Tokens authorize media bytes and existing session-control commands control playback; neither is a
safe authority model for high-rate controller input.

## What Changes

- Define a dedicated, short-lived remote-play grant family rather than extending Stream Tokens or
  media session-control credentials.
- Bind launch and channel authority to the server instance, enrolled device, authenticated session,
  Profile and Reveal epoch, target and runtime identity, capability receipt, lease generation,
  audience, channel, origin where applicable, and expiry.
- Require replay-resistant input sequencing, stale-input refusal, explicit ownership, revocation,
  fail-safe neutralization, and a host-owned emergency release path.
- Define closed, provenance-bound capability receipts and adversarial conformance fixtures before
  any client or relay advertises remote-play support.

## Non-goals

- Choosing an emulator, acquiring games or firmware, bypassing DRM, or redistributing copyrighted
  material.
- Defining the media codec, relay packet format, or visual surface template; those remain separate
  CORE-205 and CORE-204 slices.
- Reusing the generic relay latency gate as proof that remote play is responsive.

