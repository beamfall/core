# Hybrid post-quantum backup envelopes

Ticket: CORE-3808 (`queue:core:main`).

Beamfall backup ciphertext can remain sensitive for years. The current BBK1 recipient wrap uses
X25519 alone, so an adversary that records an envelope today could recover its DEK if a future
cryptographically relevant quantum computer breaks that exchange. The payload encryption itself
is AES-256-GCM and does not need replacement.

Add a versioned BBK1 wrap suite using the Go 1.27 hybrid ML-KEM-768 + X25519 HPKE KEM. Freshly
provisioned Backup Keys install both the existing X25519 public key and a hybrid public recipient;
new context-bound off-site backups and local Backup Sets use the hybrid suite. Restore remains able
to read every existing BBK1 v1-v3 envelope. Existing installations that have only the legacy public
recipient keep writing the legacy suite until the owner supplies the Backup Key through an explicit
upgrade path; the server cannot derive a post-quantum private recipient from the public X25519 key.

The suite identifier, envelope version, recipient public key and fingerprint, and immutable backup
context are authenticated. Unknown suites, mixed recipient material, downgrade edits, key
substitution, malformed lengths and truncated hybrid ciphertext fail before plaintext is returned.

## Fixed-size and performance budget

- The serialized hybrid public recipient is 1,216 bytes (1,184-byte ML-KEM-768 key plus 32-byte
  X25519 key).
- A v4 wrapped DEK is exactly 1,168 bytes (1,120-byte hybrid encapsulation plus the 32-byte DEK and
  16-byte AES-GCM tag), 1,076 bytes more than the 92-byte v3 wrap. Payload framing is unchanged.
- On the single-core slower-NAS benchmark profile, DEK wrap and unwrap are each budgeted at no more
  than 50 ms/op and 256 KiB/op. The benchmark is fixed-size and excludes payload streaming.

Focused single-core evidence on 2026-12-05 (Go 1.27.4, AMD EPYC 9V74) measured recipient
derivation at 0.169 ms/op and 28,328 B/op, wrap at 0.181 ms/op and 22,808 B/op, and unwrap at
0.301 ms/op and 38,760 B/op. Each operation is comfortably below the slower-NAS acceptance budget;
payload size is absent from all three benchmark loops.

## Compatibility

- No existing ciphertext is rewritten or deleted.
- Legacy BBK1 v1-v3 restore remains supported.
- A successful hybrid recipient install fences the legacy public-key serialization, so binaries
  that predate hybrid support fail to load it instead of silently resuming classical-only writes.
  Historical v1-v3 ciphertext remains directly restorable with the human Backup Key.
- The human Backup Key format does not change.

## Out of scope

- Replacing AES-256-GCM payload encryption.
- Post-quantum signatures for release, plugin or entitlement statements.
- Requiring post-quantum public TLS certificates.
