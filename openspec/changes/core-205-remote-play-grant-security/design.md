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

Core is the sole issuer. It performs the same live fail-closed authorization check before issuance,
launch redemption, every channel open, reconnect and handoff: server epoch, enrollment, Device,
Session, Profile and Reveal generation, permission and target visibility, runtime quarantine and
artifact identity, accepted capability receipt and resource policy must still agree. A store or
policy read failure refuses the transition; cached success is not authority.

Every launch grant carries a CSPRNG-generated identifier with at least 256 bits of entropy,
issuer/server-instance epoch, audience, enrolled Device ID, authenticated Session ID, Profile ID and
Reveal generation, target ID, runtime artifact and configuration digests, capability-receipt digest,
policy revision, issue/not-before/expiry times, and one-time redemption state. Web redemption also
binds the exact HTTPS origin.

Redemption uses one serialized compare-and-consume transaction that also reserves the bounded
runtime, GPU, encoder, relay/TURN and session capacity. Exactly one concurrent redeemer can win.
Allocation happens only against that reservation; any allocation, startup or response failure
releases every reservation and partial resource without making the grant redeemable again.

Channel grants add remote-play Session ID, lease generation, channel kind, controller/player slot
where applicable, and a transport channel-binding value derived from the authenticated handshake.
Tokens and identifiers remain opaque outside Core and are never placed in URLs, logs, telemetry,
diagnostics, crash reports or plugin-visible data.

Channel grants have a short redemption TTL, are consumed by exactly one authenticated handshake and
cannot be reused as session tickets. A live channel sends bounded authorization heartbeats and
rotates its proof before expiry. Core retains consumed IDs and replay windows beyond the maximum
grant, retry and clock-skew interval. Missing or failed heartbeat/rotation closes authority.

Before parsing or allocating SDP, ICE, DTLS, TURN, codecs or media state, Core authenticates the
request and applies per-source, Device, Session, Profile, account/server and target admission quotas.
Only then may a bounded signaling parser accept closed codecs, candidate counts and lengths,
address classes, trickle rate and renegotiation count. Address policy is path-specific: a selected
same-device path may use loopback, and authenticated LAN-direct peers may use same-scope private
addresses. Metadata-service, multicast, cross-scope/private rebinding and addresses inappropriate
to a relay path fail policy rather than becoming probes.

Remote-play grants use purpose-separated versioned authenticated-token keys, closed algorithms and
key IDs. Verification is constant-time where applicable; rotation has an explicit bounded overlap.
A fresh unpredictable process epoch invalidates every prior launch/channel proof at each restart,
including after backup rollback. Dedicated keys are not silently restored from application backups;
restore rekeys and requires reauthorization.

## Revocation and ownership

Core stores only hashes or keyed digests of bearer material. It keeps live session and lease rows so
logout, device revocation, Profile switch, relock, permission change, runtime quarantine, operator
termination and server shutdown can revoke authority immediately. A fresh server-instance epoch on
restart invalidates every pre-restart launch and channel grant.

One lease generation owns a player slot at a time. Handoff first revokes the old owner and delivers
a neutral snapshot, then advances the generation, then admits the new owner. Multi-controller
sessions use independent controller IDs and sequences; devices are never merged implicitly.

Revocation is one serialized cutoff: mark the lease closed and advance its generation, detach the
Core-owned session virtual device from the runtime, send neutral state, and wait only for a bounded
acknowledgement. If neutral is not acknowledged, Core kills or quarantines the runtime and revokes
the session device/file descriptor. Failure to read or write revocation state stops the channel.
The runtime receives only a per-session Core-owned virtual controller endpoint; host HID, evdev,
uinput, USB and global input destinations are never exposed to a plugin or emulator process.

## Input safety

Each input message carries channel epoch, session ID, lease generation, controller ID, player slot,
bounded-width sequence, client monotonic capture time, message kind, and bounded state. Negotiation
sets sequence rollover semantics and a conservative client-to-server monotonic offset/future-skew
window. Server ingress time and heartbeat freshness remain authoritative; wall clocks never decide
input freshness. The receiver rejects wrong bindings, replay-window misses, invalid rollover, older
sequences and events more than 100 milliseconds stale after offset/skew validation.
Button edges are reliable and acknowledged; analog and motion samples are latest-wins. A complete
button/axis snapshot arrives at least 20 times per second.

The input envelope has fixed maximum bytes, controller/axis/button counts and messages per second.
Closed integer ranges represent buttons and axes; NaN, infinity, unknown fields, malformed
varints/lengths and oversized batches fail before allocation or runtime delivery. Per-controller and
per-session token buckets bound edge, snapshot and motion traffic. Replay memory is fixed per channel
and cannot grow with attacker-selected sequence gaps.

The receiver synthesizes release-all/neutral state within 250 milliseconds after missing a complete
snapshot, focus or pointer-lock loss, app background, controller detach, handoff, relock, logout,
device revocation, authorization expiry, transport close or server shutdown. It stops accepting
input before tearing down the host surface or runtime.

Every client provides a host-owned emergency release control that plugins and streamed content
cannot hide, capture, disable or forward. Platforms with a reserved secure-attention gesture use
it; other clients keep an always-reachable host overlay action plus an accessible alternative.
Clipboard, microphone, camera, host text input and filesystem forwarding are absent by default and
need separately specified, negotiated and authorized channels.

Haptics use an independent best-effort channel with sequence, actuator, bounded duration/amplitude
and expiry no later than 100 milliseconds. Core clamps values and rate, drops stale effects and sends
stop-all on detach, background, handoff or revocation; haptics never block input or media. Motion is
explicit opt-in with visible active state, closed units/ranges/rate, calibration and recenter. It is
latest-wins, stops on background/revocation and is never persisted.

## Capability receipts

The capability registry uses closed IDs with units and dependency rules for template version,
transport, codec, low-delay decode, input kinds, controller count, haptics, motion, secure release
and accessibility modalities. Core distinguishes platform/build facts bound to a signed release or
operator-approved build digest from runtime measurements and untrusted self-report.

An accepted receipt binds client family, distinct form factor, build digest, enrollment, Device ID,
OS/API level, registry version, supported limits, unavailable features, issue time and nonce. Core
derives family, form factor, build and minimum security revision from its verified catalog,
enrollment and attestation evidence, never caller-provided identity fields. It hashes the normalized
receipt into the launch grant. A changed receipt requires new negotiation; untrusted positive claims
never upgrade authority.

Core challenges each receipt with fresh server entropy and verifies enrollment/build proof, freshness
and a monotonic minimum registry/build-security revision. A receipt from a revoked build or older
security revision cannot roll back a previously enforced floor. Runtime measurements remain bounded
claims and do not prove build identity.

## Audit and privacy

Security audit rows use fixed reason codes, coarse client/runtime classes, a random per-event
correlation ID and no stable cross-session identifier. Identical abuse events are rate-limited and
coalesced with bounded counts. Only authorized Managers with a fresh Admin Session may read them;
retention is explicit and bounded, and deletion follows the server privacy lifecycle.

Logs, audits, metrics, telemetry, diagnostics and crash reports contain no token, transport secret,
raw input, restricted target, capability nonce or stable remote-play identifier. Observability uses
bounded aggregate counters and ephemeral non-linkable correlation only.

## Conformance

The security harness exercises expiry, duplicate redemption, cross-device/session/Profile/target/
origin/audience/channel substitution, replay and reordering, stale packets, reconnect races,
concurrent handoff, lost button-up, process death and every revocation trigger. Ten thousand
impairment/disconnect cycles must produce zero stuck inputs and release-all p99 no later than 250
milliseconds. No event may reach the runtime after the applicable binding or generation is lost.
Concurrent-redemption fixtures synchronize competing callers and prove exactly one reservation;
allocation/startup/response-failure fixtures prove every partial resource is released.
Fuzzers cover token/signaling/envelope parsers, NaN/range/length/sequence edges and state machines.
Resource tests bound CPU, memory, goroutines, sockets, TURN allocations and audit growth before and
after authorization. Restart/backup-restore fixtures prove old grants, handshakes and receipts fail.

