## ADDED Requirements

### Requirement: Remote play uses dedicated least-authority grants

Core SHALL be the sole issuer of a dedicated remote-play grant family. Stream Tokens, media
session-control tokens, plugin credentials and relay credentials SHALL NOT authorize launch or
input. Launch grants SHALL expire within 30 seconds and be redeemable exactly once.

#### Scenario: Media token is presented to the input channel

- **WHEN** a valid Stream Token is presented as remote-play input authority
- **THEN** Core rejects it without opening a session or forwarding input

#### Scenario: Launch grant is replayed

- **WHEN** a launch grant has already been redeemed
- **THEN** a second redemption fails without creating or joining a session

### Requirement: Launch authority binds the complete security context

A launch grant SHALL bind issuer/server epoch, audience, enrolled Device, authenticated Session,
Profile and Reveal generation, target, runtime artifact and configuration digests, capability
receipt digest, policy revision, random grant ID, not-before time and expiry. Web grants SHALL also
bind the exact HTTPS origin.

#### Scenario: Grant crosses an identity boundary

- **WHEN** any Device, Session, Profile, target, origin, runtime or capability binding differs
- **THEN** redemption fails with no reveal of whether the substituted target exists

#### Scenario: Server restarted

- **WHEN** a pre-restart launch grant is presented after Core advances its server epoch
- **THEN** redemption fails even when its wall-clock expiry is still in the future

### Requirement: Every authority transition rechecks live policy

Core SHALL recheck server epoch, enrollment, Device, Session, Profile and Reveal generation,
permission, target visibility, runtime identity/quarantine, capability receipt and resource policy
at issuance, redemption, channel open, reconnect and handoff. A failed store or policy read SHALL
refuse authority.

#### Scenario: Cached authorization outlives a relock

- **WHEN** a previously accepted launch is redeemed after its Profile relocks
- **THEN** the live recheck refuses redemption without revealing target identity

#### Scenario: Revocation store is unavailable

- **WHEN** Core cannot prove current authorization during a channel transition
- **THEN** it closes or refuses the channel instead of using cached success

### Requirement: Channel authority is narrow and handshake-bound

Core SHALL derive separate media, input, haptics and optional sensor grants from an accepted launch.
Each SHALL bind the remote-play session, lease generation, one audience, one channel kind and the
authenticated transport handshake. Controller grants SHALL also bind controller ID and player slot.

#### Scenario: Input grant is used for a different channel

- **WHEN** an input grant is presented to media, haptics, sensor or another session's channel
- **THEN** the receiver rejects it before processing payload data

#### Scenario: Grant is copied to another connection

- **WHEN** bearer material is replayed over a transport with a different channel binding
- **THEN** authentication fails without admitting input

### Requirement: Channel redemption and continuation are replay bounded

A channel grant SHALL expire within 10 seconds and be consumed by exactly one authenticated
handshake. Live channels SHALL heartbeat and reauthorize at least every 5 seconds and rotate proof
at least every 60 seconds. Core SHALL retain consumed IDs and replay state beyond the maximum grant,
retry and skew interval.

#### Scenario: Handshake proof is reused

- **WHEN** a consumed channel grant is presented in a second handshake
- **THEN** Core refuses it without allocating media, controller or relay resources

#### Scenario: Reauthorization heartbeat stops

- **WHEN** a live channel misses its bounded authorization heartbeat or proof rotation
- **THEN** Core revokes its lease and initiates neutral shutdown

### Requirement: Admission precedes signaling parsing and allocation

Core SHALL authenticate and apply per-source, Device, Session, Profile, server and target quotas
before parsing or allocating SDP, ICE, DTLS, TURN, codecs or media state. Offers, codecs, candidates,
trickle, renegotiation, lengths and address classes SHALL use closed bounds and policy.

#### Scenario: Unauthenticated client sends a giant offer

- **WHEN** an unauthenticated request carries oversized SDP or candidate data
- **THEN** Core rejects it before deep parsing, socket creation, TURN allocation or codec work

#### Scenario: Candidate targets a prohibited address class

- **WHEN** signaling names loopback, link-local, multicast, metadata-service or policy-blocked space
- **THEN** Core refuses the candidate without probing or disclosing reachability

### Requirement: Reconnect and handoff advance exclusive ownership

Each player slot SHALL have at most one input-owning lease generation. Reconnect and handoff SHALL
reauthorize, neutralize and revoke the old owner, advance the generation, and only then admit the
new owner. A controller ID SHALL be unique within a session and bound to one player slot at a time.
A packet from any older generation SHALL be rejected.

#### Scenario: Old connection races a reconnect

- **WHEN** the old and reconnected transports send otherwise valid input concurrently
- **THEN** only the current lease generation reaches the runtime

#### Scenario: Controller changes player slot

- **WHEN** a controller is reassigned
- **THEN** the old slot receives neutral state before the new slot accepts that controller

### Requirement: Input rejects replay and stale state

Each input message SHALL carry channel epoch, session, lease generation, controller, player slot,
bounded sequence, client monotonic capture time, kind and bounded state. Negotiation SHALL define
rollover and a bounded monotonic offset/future-skew window. Server ingress and heartbeat time SHALL
remain authoritative; wall clocks SHALL NOT decide freshness. After offset validation, Core SHALL
reject input more than 100 milliseconds stale or more than 25 milliseconds in the future.

#### Scenario: Delayed button-down arrives after release

- **WHEN** a button-down packet arrives with an older sequence than the applied release
- **THEN** it is discarded and the released state remains authoritative

#### Scenario: Captured packet is replayed

- **WHEN** an attacker replays a previously accepted input envelope
- **THEN** the runtime receives no second input transition

#### Scenario: Client clock differs from the server

- **WHEN** a capture timestamp is evaluated under the negotiated monotonic offset and skew window
- **THEN** Core accepts or rejects it from channel/sequence/ingress state without comparing wall clocks

#### Scenario: Sequence rolls over unexpectedly

- **WHEN** a sequence crosses its bounded rollover outside the negotiated channel-epoch transition
- **THEN** Core rejects it without expanding the replay window

### Requirement: Input envelopes and rates are allocation bounded

Core SHALL cap envelope bytes, batch length, controllers, buttons, axes, message rates and replay
memory per controller and session. Closed integer ranges SHALL represent input. NaN, infinity,
unknown fields, malformed lengths and attacker-selected sequence gaps SHALL fail before allocation
or runtime delivery.

#### Scenario: Motion flood carries invalid values

- **WHEN** a client sends an oversized motion batch containing NaN or infinity
- **THEN** Core rejects it within fixed memory and does not delay another controller

#### Scenario: Sequence jumps across the numeric space

- **WHEN** a packet uses a huge future sequence to grow replay state
- **THEN** Core rejects it and keeps replay memory at its fixed bound

### Requirement: Input state fails neutral

Button edges SHALL be reliable and acknowledged; analog and motion state SHALL be latest-wins. The
sender SHALL transmit a complete state snapshot at least 20 times per second. The receiver SHALL
synthesize neutral/release-all within 250 milliseconds after authority, focus or connectivity loss.

#### Scenario: Button-up is lost

- **WHEN** a release edge is lost and complete snapshots stop
- **THEN** the watchdog releases every held input within 250 milliseconds

#### Scenario: Profile relocks during input

- **WHEN** the active Profile relocks while controls are held
- **THEN** Core revokes the lease and the runtime receives neutral state before further UI teardown

### Requirement: Every authority-ending event revokes input

Logout, Profile switch, relock, permission change, device revocation, runtime quarantine, operator
termination, grant expiry, transport close, app background, process death, handoff and server
shutdown SHALL stop input. Restart SHALL invalidate every pre-restart grant and lease.

#### Scenario: Device is revoked while transport stays connected

- **WHEN** an operator revokes the enrolled Device
- **THEN** its live input lease ends, held controls release, and later packets are rejected

#### Scenario: Server loses the client connection

- **WHEN** the input transport closes without an orderly release
- **THEN** the receiver neutralizes that controller and cannot retain ownership across reconnect

### Requirement: Revocation is an atomic fail-closed cutoff

Revocation SHALL serialize lease closure and generation advance before detaching the Core-owned
session virtual controller. Core SHALL send neutral and wait only for a bounded acknowledgement. If
neutral fails, Core SHALL kill or quarantine the runtime and revoke its session device descriptor.

#### Scenario: Runtime does not acknowledge neutral

- **WHEN** revocation advances the lease but the runtime does not acknowledge neutral in time
- **THEN** Core removes the controller endpoint and kills or quarantines the runtime

#### Scenario: Revocation persistence fails

- **WHEN** Core cannot durably close or advance the lease
- **THEN** it closes transport and removes runtime input rather than keeping the session active

### Requirement: Runtime input is confined to a session virtual device

Core SHALL expose only a per-session Core-owned virtual controller endpoint to the emulator runtime.
Plugins and emulator processes SHALL NOT receive host HID, evdev, uinput, USB, global keyboard,
global pointer or other host input destinations.

#### Scenario: Runtime requests a host input device

- **WHEN** a plugin or emulator attempts to open host HID, evdev or uinput
- **THEN** confinement denies it and remote-play authority does not broaden

### Requirement: Emergency release remains local and host-owned

Every client SHALL expose a host-owned emergency release that plugins, remote content and the input
capture layer cannot hide, disable, capture or forward. The video canvas SHALL NOT trap focus or
pointer lock. Input SHALL stop before the surface or runtime is torn down.

#### Scenario: Streamed content captures ordinary controls

- **WHEN** remote content holds focus, pointer lock or every mapped controller button
- **THEN** the local emergency release still neutralizes input and returns to host controls

#### Scenario: Accessibility input is the only available control

- **WHEN** a user operates the client through Switch Control, keyboard or an adaptive controller
- **THEN** an accessible host release action remains reachable without entering streamed content

### Requirement: Peripheral forwarding is default-deny

Clipboard, microphone, camera, host text input and filesystem data SHALL NOT enter a remote-play
session by default. A future channel SHALL require a closed capability, explicit user action,
separate grant and visible active-state indicator.

#### Scenario: Runtime requests microphone access

- **WHEN** no separately specified microphone channel was negotiated and authorized
- **THEN** the request is refused without prompting the plugin or forwarding audio

### Requirement: Haptics are independent bounded effects

Haptic commands SHALL carry sequence, actuator, bounded duration/amplitude and expiry no later than
100 milliseconds. Core SHALL clamp values and rate, drop stale effects and send stop-all on detach,
background, handoff and revocation. Haptics SHALL NOT delay input or media.

#### Scenario: Haptic storm arrives

- **WHEN** a controller exceeds its haptic rate or amplitude limit
- **THEN** Core clamps or drops effects while input delivery continues

#### Scenario: Controller detaches during vibration

- **WHEN** a controller detaches with a live effect
- **THEN** Core sends stop-all and expires queued effects without blocking neutral input

### Requirement: Motion sensors are explicit ephemeral input

Motion SHALL require opt-in capability and authorization with a visible active state. Its closed
units, ranges and rate SHALL be negotiated. Samples SHALL be latest-wins, support calibration and
recenter, stop on background or revocation, and SHALL NOT be persisted.

#### Scenario: Sensor permission is absent

- **WHEN** a target requires motion but the client did not authorize that channel
- **THEN** launch uses an explicit compatible mapping or fails without guessing sensor input

### Requirement: Capability receipts are closed and provenance-bound

Core SHALL negotiate from a versioned closed capability registry. An accepted receipt SHALL bind
client family and form factor, build provenance, enrollment, Device, OS/API level, registry version,
limits, unavailable features, issue time and nonce. Its normalized digest SHALL bind the launch.

#### Scenario: Client changes its capability report

- **WHEN** a reconnect presents a receipt with a different normalized digest
- **THEN** Core requires fresh negotiation and does not inherit the previous launch authority

#### Scenario: Client makes an untrusted positive claim

- **WHEN** a self-report claims a feature not proved by signed or operator-approved build provenance
- **THEN** Core does not upgrade launch or input authority from that claim

### Requirement: Capability receipts are fresh and resist rollback

Core SHALL challenge receipts with fresh entropy and verify enrollment/build proof, freshness and a
monotonic minimum registry and build-security revision. Revoked builds and older security revisions
SHALL NOT lower a previously enforced floor. Runtime measurements SHALL NOT prove build identity.

#### Scenario: Old signed build receipt is replayed

- **WHEN** a valid but superseded receipt is replayed below the enforced security revision
- **THEN** Core refuses it despite its signature and unexpired build certificate

### Requirement: Grant cryptography is purpose separated and rollback safe

Remote-play grants SHALL use versioned purpose-separated authenticated-token keys, closed algorithms
and key IDs, with constant-time verification where applicable and bounded rotation overlap. Every
process start SHALL create a fresh unpredictable epoch. Restore SHALL rekey and reauthorize.

#### Scenario: Backup restores old keys and consumed-grant state

- **WHEN** Core starts after restoring an older application backup
- **THEN** the fresh epoch and rekey reject every pre-restore launch and channel proof

#### Scenario: Verification sees an unknown algorithm or key

- **WHEN** a grant names an unapproved algorithm, retired key or invalid version
- **THEN** verification fails without fallback to another token purpose

### Requirement: Remote-play secrets and input stay out of observability

Core SHALL store only hashes or keyed digests of bearer material. Logs, audits, metrics, telemetry,
diagnostics, crash reports, plugin data and URLs SHALL contain no grant, transport key, raw input,
restricted target identity or capability nonce.

#### Scenario: Input authentication fails

- **WHEN** a channel grant fails validation
- **THEN** bounded audit data records only a fixed reason, client class and non-secret correlation ID

### Requirement: Security audits are bounded and non-linkable

Remote-play security audits SHALL use fixed reasons, coarse classes and random per-event correlation
IDs. They SHALL NOT carry stable cross-session identifiers. Repeated abuse SHALL be rate-limited and
coalesced with bounded counts. Retention and deletion SHALL be explicit and bounded.

#### Scenario: Attacker floods invalid grants

- **WHEN** one source repeats the same invalid-grant event
- **THEN** audit growth stays bounded and exposes no token, target or reusable identifier

#### Scenario: Operator reads remote-play security events

- **WHEN** a Manager lacks a fresh Admin Session
- **THEN** Core refuses the audit read without revealing event counts

### Requirement: Adversarial fixtures prove revocation and neutralization

Conformance SHALL test cross-binding substitution, redemption, replay, signaling and input bounds,
reconnect races, lost releases, resource exhaustion, restart/restore and every revocation trigger.
Ten thousand impairment cycles SHALL yield zero stuck inputs and release-all p99 at or below 250ms.

#### Scenario: Revocation matrix runs under impairment

- **WHEN** each authority-ending event is injected with loss, duplication, reordering and delay
- **THEN** no post-revocation event reaches the runtime and every controller becomes neutral in time

#### Scenario: Hostile parsers run under fuzz and resource gates

- **WHEN** token, signaling, envelope and state-machine fuzz corpora run with hostile lengths and rates
- **THEN** CPU, memory, goroutine, socket, TURN, replay and audit ceilings remain bounded

#### Scenario: Restart and restore invalidate authority

- **WHEN** a session crosses process restart, key rotation or backup restore
- **THEN** old grants, handshakes, capability challenges and input epochs are all refused

