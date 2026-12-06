# Trusted backup freshness design

## Trust boundary

The bucket and everything stored in it are replaceable and replayable. A signed receipt beside an
envelope authenticates fields but does not create freshness: an attacker can replay the old receipt
with the old envelope. The restore decision therefore needs two independently obtained objects:

1. the candidate envelope and its signed receipt; and
2. a trusted high-water receipt held by an account authority or owner-controlled local store that
   is outside both the bucket and the restored data directory.

The high-water store provides serialized compare-and-advance semantics. A missing expected receipt
is valid only for authenticated first creation of an admitted backup ID; it is never inferred from
a bucket listing and never authorizes restore. Storage is bounded by the authority's admitted IDs,
not attacker-supplied bucket listings. Deleting it is an explicit security reset, not cleanup.
Recovery exports carry the latest verified receipt and trust roots; imports authenticate those
roots before accepting the receipt.

## Receipt and proof

`BFR1` is a strict length-prefixed binary record. Its signed claim binds the format version,
authority ID, authority key epoch, key ID, backup ID, positive generation, minimum accepted BBK1
version, and the SHA-256 of the complete stored envelope. Variable fields and the proof have fixed
caps and the parser rejects trailing bytes, non-ASCII identifiers, controls, unknown versions and
non-canonical encodings before cryptographic work.

The proof algorithm is deliberately owned by the trust policy. A verifier receives the complete
claim, key ID and key epoch and must apply a closed algorithm/key policy, bind the key to the exact
authority and epoch, and enforce revocation/rotation. Accepting any cryptographically valid key is
not sufficient. This keeps account authority out of AGPL Core while preserving one canonical claim
across online and offline implementations.

## Restore decision

Normal restore requires both receipts to verify under the configured trust policy. It then:

- matches the candidate receipt to the requested backup ID and derives both the complete envelope
  digest and BBK1 version from the exact stored bytes rather than caller metadata;
- requires the same authority as the trusted high-water receipt;
- rejects a lower generation, authority key epoch or minimum BBK1 version;
- rejects different claims at the same generation; and
- enforces the maximum minimum-version floor from the candidate and high-water receipts.

The integration stages an envelope once, hashes and parses that exact staged stream here, then
passes the same immutable staged object to keyed BBK1 restore. It never authorizes one fetch and
then refetches by bucket key: doing so would create a storage substitution TOCTOU window. Stream
hashing observes request cancellation between reads; concrete bucket readers must make a blocked
read cancellable as part of their transport contract.

A higher generation is admissible only after proof verification. The consumer records it with
compare-and-advance after the restore is durably usable; equality of the canonical authenticated
claim permits a safe retry even when an authority refreshes a nondeterministic opaque proof.
Same-generation different claims are permanent equivocation and never normalized.

Historical recovery is a separate explicit operator mode. When receipts survive, it may admit a
lower generation or historical BBK1 version after all receipt, digest, backup-ID and authority
checks succeed, but it never lowers or replaces trusted high-water state. When neither a trusted
anchor nor receipt/trust root survives, ADR-0115's continuity promise permits an explicitly
unanchored historical restore using BBK1 authentication and the Backup Key alone. That path has no
freshness claim and must say that replay detection is unavailable. The UI/CLI must identify both
paths as rollback and require deliberate operator intent; a missing flag or unavailable account is
not implicit consent.

## Failure, rotation and denial of service

Wall clocks are diagnostic only and never decide freshness. Offline normal restore works with an
exported trusted high-water receipt and trust roots; without them it fails closed. Disaster recovery
can use explicit historical mode, including the unanchored BBK1-only continuity path, and must
explain both the loss of replay detection and that later normal operation needs a new trusted anchor.

Generation remains monotonic across authority key rotation. Key epoch also increases, and the trust
policy must reject a receipt whose key is not authorized for its claimed epoch. A compromised old
key therefore cannot mint a higher accepted epoch. Changing authority is a separately authenticated
ownership transfer, outside this slice; ordinary restore rejects cross-authority substitution.

Receipt parsing is constant-space with small fixed caps. The trusted store admits IDs only through
authenticated backup publication and caps per-account/server entries and update rate. Bucket list
contents never allocate high-water rows. The envelope hash itself remains streaming and linear in
the bytes that must already be fetched.

