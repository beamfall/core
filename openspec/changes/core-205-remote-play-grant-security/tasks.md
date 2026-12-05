## 1. Contract

- [x] 1.1 Record the dedicated launch/channel grant hierarchy and why media credentials cannot be
  reused.
- [x] 1.2 Define identity, audience, channel, origin, runtime, capability and lease bindings.
- [x] 1.3 Define replay, revocation, ownership, emergency release and neutralization invariants.
- [x] 1.4 Define provenance-bound capability receipts and adversarial acceptance fixtures.

## 2. Core implementation

- [ ] 2.1 Add the remote-play session, lease and hashed-grant store model with restart epoch.
- [ ] 2.2 Implement single-use launch redemption and channel-grant mint/verify/revoke services.
- [ ] 2.3 Connect logout, relock, Profile switch, device revocation and runtime quarantine to lease
  revocation.
- [ ] 2.4 Add bounded audit events that contain no tokens, raw input or restricted target identity.

## 3. Transport and clients

- [ ] 3.1 Publish the closed capability registry and signed/operator-approved receipt format.
- [ ] 3.2 Implement the ordered input envelope, replay window, snapshot watchdog and neutral handoff.
- [ ] 3.3 Implement secure release controls and default-deny peripheral forwarding on every client.
- [ ] 3.4 Add relay channel isolation without weakening the direct Core authorization boundary.

## 4. Verification

- [ ] 4.1 Add grant substitution, replay, restart and revocation fixtures.
- [ ] 4.2 Run 10,000 impairment/disconnect cycles with zero stuck inputs and neutral p99 at or below
  250 milliseconds.
- [ ] 4.3 Prove no input is forwarded after blur, background, relock, logout, revocation, expiry,
  handoff, disconnect or server restart.

