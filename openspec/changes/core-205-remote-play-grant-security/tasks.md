## 1. Contract

- [x] 1.1 Record the dedicated launch/channel grant hierarchy and why media credentials cannot be
  reused.
- [x] 1.2 Define identity, audience, channel, origin, runtime, capability and lease bindings.
- [x] 1.3 Define replay, revocation, ownership, emergency release and neutralization invariants.
- [x] 1.4 Define provenance-bound capability receipts and adversarial acceptance fixtures.
- [x] 1.5 Define pre-parser admission, signaling/input resource bounds and address policy.
- [x] 1.6 Define atomic revocation, virtual-device confinement, haptic and sensor safety.
- [x] 1.7 Define key rotation, restart/restore rollback resistance and audit privacy.
- [x] 1.8 Define 256-bit grant entropy, atomic redemption/reservation and rollback cleanup.
- [x] 1.9 Define server-derived client identity and path-specific ICE address policy.

## 2. Core implementation

- [ ] 2.1 Add the remote-play session, lease and hashed-grant store model with restart epoch.
- [ ] 2.2 Implement single-use launch redemption and channel-grant mint/verify/revoke services.
- [ ] 2.3 Connect logout, relock, Profile switch, device revocation and runtime quarantine to lease
  revocation.
- [ ] 2.4 Add bounded audit events that contain no tokens, raw input or restricted target identity.
- [ ] 2.5 Add Core-owned per-session virtual controllers with no host HID/uinput access and a
  fail-closed runtime kill/quarantine fallback.
- [ ] 2.6 Add dedicated purpose-separated keys, boot epoch, bounded rotation and restore rekeying.
- [ ] 2.7 Implement atomic compare-consume-reserve redemption and failure cleanup.

## 3. Transport and clients

- [ ] 3.1 Publish the closed capability registry and signed/operator-approved receipt format.
- [ ] 3.2 Implement the ordered input envelope, replay window, snapshot watchdog and neutral handoff.
- [ ] 3.3 Implement secure release controls and default-deny peripheral forwarding on every client.
- [ ] 3.4 Add relay channel isolation without weakening the direct Core authorization boundary.
- [ ] 3.5 Enforce authorization and quotas before bounded SDP/ICE/DTLS/TURN allocation or parsing.
- [ ] 3.6 Implement independent bounded haptic and opt-in motion channels.

## 4. Verification

- [ ] 4.1 Add grant substitution, replay, restart and revocation fixtures.
- [ ] 4.2 Run 10,000 impairment/disconnect cycles with zero stuck inputs and neutral p99 at or below
  250 milliseconds.
- [ ] 4.3 Prove no input is forwarded after blur, background, relock, logout, revocation, expiry,
  handoff, disconnect or server restart.
- [ ] 4.4 Fuzz grant, signaling and input parsers and gate CPU, memory, goroutine, socket, TURN and
  audit-growth ceilings under hostile traffic.
- [ ] 4.5 Prove key rotation, process restart and backup restore reject every old launch/channel proof.
- [ ] 4.6 Race concurrent launch redemption and inject allocation/startup/response failures with no
  leaked reservation, process, socket, encoder, relay/TURN allocation or session row.

