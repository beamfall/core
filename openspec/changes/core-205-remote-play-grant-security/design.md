# Remote-play grant and input security design

## Existing boundaries

Core already has strong reusable primitives, but none is itself a remote-play grant:

- Stream Tokens bind media byte access to Device, Session, Profile, target Media, expiry and live
  session/Reveal generations. Their targets and seven-day maximum lifetime are inappropriate for
  controller input.
- Renderer session control is a low-rate, durable, idempotent media-command ledger. Controller
  samples need ordered low-latency delivery, bounded staleness and fail-safe neutralization.
- Device enrollment and authenticated sessions remain the principal identity boundary. Remote play
  adds a narrower lease below that boundary; it never substitutes for enrollment or session auth.

## Grant hierarchy

The authority chain is:

1. An authenticated client requests a launch after Core rechecks current Profile, Reveal,
   permissions, target visibility, runtime policy and an accepted capability receipt.
2. Core issues a single-use launch grant with a maximum 30-second lifetime. Redemption creates one
   durable session identity and a monotonic lease generation.
3. Core derives separate short-lived media, input, haptics and optional sensor channel grants. A
   grant names exactly one audience and channel and is bound to the accepted transport handshake.
4. Reconnect creates a new lease generation after full authorization. An old generation can never
   resume sending input, even when its token has not reached wall-clock expiry.

Every launch grant carries a random identifier, issuer/server-instance epoch, audience, enrolled
Device ID, authenticated Session ID, Profile ID and Reveal generation, target ID, runtime artifact
and configuration digests, capability-receipt digest, policy revision, issue/not-before/expiry
times, and one-time redemption state. Web redemption additionally binds the exact HTTPS origin.

Channel grants add remote-play Session ID, lease generation, channel kind, controller/player slot
where applicable, and a transport channel-binding value derived from the authenticated handshake.
Tokens and identifiers remain opaque outside Core and are never placed in URLs, logs, telemetry,
diagnostics, crash reports or plugin-visible data.

## Revocation and ownership

Core stores only hashes or keyed digests of bearer material. It keeps live session and lease rows so
logout, device revocation, Profile switch, relock, permission change, runtime quarantine, operator
termination and server shutdown can revoke authority immediately. A fresh server-instance epoch on
restart invalidates every pre-restart launch and channel grant.

One lease generation owns a player slot at a time. Handoff first revokes the old owner and delivers
a neutral snapshot, then advances the generation, then admits the new owner. Multi-controller
sessions use independent controller IDs and sequences; devices are never merged implicitly.

## Input safety

Each input message carries session ID, lease generation, controller ID, player slot, monotonically
increasing sequence, monotonic capture time, message kind, and bounded state. The receiver rejects
wrong bindings, replays, duplicates, older sequences, and state older than 100 milliseconds.
Button edges are reliable and acknowledged; analog and motion samples are latest-wins. A complete
button/axis snapshot arrives at least 20 times per second.

The receiver synthesizes release-all/neutral state within 250 milliseconds after missing a complete
snapshot, focus or pointer-lock loss, app background, controller detach, handoff, relock, logout,
device revocation, authorization expiry, transport close or server shutdown. It stops accepting
input before tearing down the host surface or runtime.

Every client provides a host-owned emergency release control that plugins and streamed content
cannot hide, capture, disable or forward. Platforms with a reserved secure-attention gesture use
it; other clients keep an always-reachable host overlay action plus an accessible alternative.
Clipboard, microphone, camera, host text input and filesystem forwarding are absent by default and
need separately specified, negotiated and authorized channels.

## Capability receipts

The capability registry uses closed IDs with units and dependency rules for template version,
transport, codec, low-delay decode, input kinds, controller count, haptics, motion, secure release
and accessibility modalities. Core distinguishes platform/build facts bound to a signed release or
operator-approved build digest from runtime measurements and untrusted self-report.

An accepted receipt binds client family, distinct form factor, build digest, enrollment, Device ID,
OS/API level, registry version, supported limits, unavailable features, issue time and nonce. Core
hashes the normalized receipt into the launch grant. A changed receipt requires new negotiation;
the server never upgrades authority from an untrusted positive claim.

## Conformance

The security harness exercises expiry, duplicate redemption, cross-device/session/Profile/target/
origin/audience/channel substitution, replay and reordering, stale packets, reconnect races,
concurrent handoff, lost button-up, process death and every revocation trigger. Ten thousand
impairment/disconnect cycles must produce zero stuck inputs and release-all p99 no later than 250
milliseconds. No event may reach the runtime after the applicable binding or generation is lost.

