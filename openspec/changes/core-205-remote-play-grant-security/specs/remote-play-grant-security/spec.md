## ADDED Requirements

### Requirement: Remote play uses dedicated least-authority grants

Core SHALL use a dedicated remote-play grant family. Stream Tokens, media session-control tokens,
plugin credentials and relay credentials SHALL NOT authorize launch or input. Launch grants SHALL
expire within 30 seconds and be redeemable exactly once.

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

### Requirement: Reconnect and handoff advance exclusive ownership

Each player slot SHALL have at most one input-owning lease generation. Reconnect and handoff SHALL
reauthorize, neutralize and revoke the old owner, advance the generation, and only then admit the
new owner. A packet from any older generation SHALL be rejected.

#### Scenario: Old connection races a reconnect

- **WHEN** the old and reconnected transports send otherwise valid input concurrently
- **THEN** only the current lease generation reaches the runtime

#### Scenario: Controller changes player slot

- **WHEN** a controller is reassigned
- **THEN** the old slot receives neutral state before the new slot accepts that controller

### Requirement: Input rejects replay and stale state

Each input message SHALL carry session, lease generation, controller, player slot, monotonic
sequence, monotonic capture time, kind and bounded state. The receiver SHALL reject a wrong binding,
duplicate, replay, older sequence or state older than 100 milliseconds.

#### Scenario: Delayed button-down arrives after release

- **WHEN** a button-down packet arrives with an older sequence than the applied release
- **THEN** it is discarded and the released state remains authoritative

#### Scenario: Captured packet is replayed

- **WHEN** an attacker replays a previously accepted input envelope
- **THEN** the runtime receives no second input transition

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

### Requirement: Remote-play secrets and input stay out of observability

Core SHALL store only hashes or keyed digests of bearer material. Logs, audits, metrics, telemetry,
diagnostics, crash reports, plugin data and URLs SHALL contain no grant, transport key, raw input,
restricted target identity or capability nonce.

#### Scenario: Input authentication fails

- **WHEN** a channel grant fails validation
- **THEN** bounded audit data records only a fixed reason, client class and non-secret correlation ID

### Requirement: Adversarial fixtures prove revocation and neutralization

Conformance SHALL test cross-binding substitution, duplicate redemption, replay, reordering, stale
input, reconnect races, lost releases, process death and every revocation trigger. Ten thousand
impairment cycles SHALL yield zero stuck inputs and release-all p99 at or below 250 milliseconds.

#### Scenario: Revocation matrix runs under impairment

- **WHEN** each authority-ending event is injected with loss, duplication, reordering and delay
- **THEN** no post-revocation event reaches the runtime and every controller becomes neutral in time

