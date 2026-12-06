# bound-lan-origin Specification

## ADDED Requirements

### Requirement: Bindings are unguessable scoped references

Core SHALL issue a binding identifier from at least 192 bits of cryptographic randomness. A binding
SHALL be scoped to exactly one server, plugin, Library and enrolled device, and SHALL contain an
immutable numeric peer address, port, IPv6 zone where applicable, transport, verifier policy,
operator approval, expiry and policy/revocation epoch. The identifier alone SHALL NOT authorize an
open, and bindings SHALL NOT be exported in backups.

#### Scenario: Cross-Library replay

- **WHEN** a caller presents a current binding under a different Library scope
- **THEN** lookup refuses it before dialing

#### Scenario: Revoked snapshot races an open

- **WHEN** revocation advances the epoch while an open holds an older snapshot
- **THEN** revocation linearizes against the first request write: if revocation wins no request
  bytes are sent, otherwise revocation waits for that bounded write and then cancels the stream

Core SHALL own the current epoch for every complete scope. A plugin-supplied origin SHALL NOT
choose or assert the epoch used by lookup or open.

#### Scenario: Policy epoch advances

- **WHEN** the host advances one scope from epoch N to N+1
- **THEN** every epoch-N binding and active open is revoked and an old plugin reference cannot
  select epoch N again

### Requirement: Durable bindings are encrypted and excluded from backups

Before activation, Core SHALL persist bindings and host-owned scope epochs in an authenticated
encrypted store beneath the fixed `non-backup/lan-origin` data-directory subtree. The encryption
key SHALL come from a server-local secret source, SHALL NOT be stored with the ciphertext, and
SHALL NOT be exported in Beamfall backups. Store files and directories SHALL be owner-only.

#### Scenario: Backup is created

- **WHEN** Core snapshots operational identity, configuration and integration state
- **THEN** neither the LAN binding ciphertext nor its encryption key is included

### Requirement: Durable binding input is bounded and authenticated

Core SHALL strictly bound ciphertext bytes, decrypted bytes, binding count and scope-epoch count.
It SHALL reject symlinks, unknown envelope or schema versions, duplicate IDs or scopes, invalid
bindings, tampering and wrong keys using redacted stable errors. Filesystem rollback resistance
beyond compare-and-swap SHALL remain an activation prerequisite unless the server-local key source
also provides a monotonic generation anchor.

#### Scenario: Ciphertext is malformed or tampered

- **WHEN** the store envelope, authenticated generation or decrypted snapshot is malformed
- **THEN** startup fails closed without returning any binding, key, plaintext, path or provider
  error detail

### Requirement: Durable updates use exact atomic compare-and-swap

Every durable mutation SHALL take the cross-process store lock, authenticate the current immutable
snapshot, compare its exact generation, and publish a fully synced encrypted replacement by atomic
rename. Concurrent writers using a stale generation SHALL fail without writing. Filesystems that do
not provide the required lock, atomic rename or directory-sync semantics SHALL fail closed.

#### Scenario: Two writers race

- **WHEN** two processes compare generation N and attempt different generation-N+1 updates
- **THEN** exactly one publishes and the other receives a conflict without overwriting it

### Requirement: Interrupted durable publication fails recoverably

Cancellation before rename SHALL leave the old generation installed and remove encrypted staging
files. A failure after rename SHALL return an explicit commit-uncertain result so the caller reloads
rather than blindly retrying.

#### Scenario: Crash or cancellation interrupts publication

- **WHEN** publication stops before the atomic rename
- **THEN** generation N remains authoritative and the next locked load removes encrypted temporary
  files before returning state

### Requirement: Authenticated store migration preserves generation

Authenticated legacy schemas SHALL migrate under the cross-process lock by atomic encrypted
replacement without changing the logical generation. Corrupt, unsupported or ambiguous legacy
state SHALL fail closed without falling back to an older snapshot.

#### Scenario: Legacy scope epochs are ambiguous

- **WHEN** an authenticated legacy snapshot contains two epochs for one complete scope
- **THEN** migration refuses it without publishing a replacement

### Requirement: Core owns request authority

The caller SHALL supply only a binding identifier, method, bounded origin-form request target and
allowed end-to-end headers. Core SHALL enforce an enrollment-time method/path/query-key allowlist
and SHALL reject absolute or network-path targets, fragments, userinfo, nested escapes, encoded
separators, traversal, protocol upgrades, CONNECT, redirects and hop-by-hop, framing, routing or
credential headers outside the binding's explicit header policy.

#### Scenario: Stream binding targets management

- **WHEN** a stream binding is presented with an account, management or unrelated plugin route
- **THEN** Core refuses it before dialing even though the target is syntactically valid

### Requirement: The connected socket proves peer identity

Core SHALL dial only the binding's pinned numeric address and exact port with proxy and fallback
disabled. Before any HTTP request bytes or caller headers are written, Core SHALL compare the
socket's actual remote address, port, address family and IPv6 zone/interface to the binding and run
the binding's identity verifier. DNS and discovery SHALL NOT run on the open path.

#### Scenario: Dialer substitutes a peer

- **WHEN** a dialer returns a socket whose remote address, port, family, zone or verified identity
  differs from the binding
- **THEN** Core closes it without writing request bytes or credentials

### Requirement: Identity verifiers are trusted and cancellable

Identity verifiers SHALL be trusted Core components, SHALL use only the supplied socket, SHALL
honor context cancellation promptly and SHALL pass cancellation conformance before production
registration.

#### Scenario: Identity verifier exceeds its deadline

- **WHEN** a registered verifier is cancelled during its handshake
- **THEN** it returns promptly, Core closes the pinned socket and no request headers are written

### Requirement: Opens are bounded and revocable

Core SHALL bound request-target and header bytes, connect and header time, per-read idle time, response
header bytes, identity-verifier time, streamed body bytes, per-binding and global concurrency, and
queued admission. Caller
cancellation, binding revocation, device removal, Library removal or plugin removal SHALL promptly
close queued and active opens. Errors and audit events SHALL use redacted stable reason codes.

#### Scenario: Slow or oversized peer

- **WHEN** a verified peer stalls headers or streams beyond the byte/idle budget
- **THEN** Core closes the connection and releases its admission slot

### Requirement: Plaintext tuner activation fails closed

A plaintext tuner transport SHALL remain disabled unless its binding names an explicit verifier
policy that proves the identity of the device owning the actual connected socket, or a separately
reviewed, operator-visible trusted-LAN policy is explicitly enabled. IP equality, interface
locality, a discovery-time device identifier and HDHomeRun port 5004 alone SHALL NOT satisfy this
requirement.

#### Scenario: HDHomeRun identity is only discovered

- **WHEN** enrollment has a discovery-time DeviceID but no stream-time identity verifier
- **THEN** Core refuses to activate or open the plaintext port-5004 binding

