# Signature agility container v1

This contract is an extension format, not a new acceptance policy. Current Core readers continue to
require their existing Ed25519 signatures. The container gives those protocols a canonical place to
carry an additional signature while post-quantum trust roots roll out.

The signing input is the ASCII string `beamfall-signature-agility-v1` followed by one NUL byte, then
five fields. Each field is prefixed by its unsigned 8-byte big-endian byte length:

1. one byte containing container version `1`;
2. the owning protocol's fixed ASCII domain;
3. the algorithm identifier (`Ed25519` or `ML-DSA-65`);
4. the key ID ASCII bytes; and
5. the owning protocol's existing canonical payload bytes.

The full framed input is signed; SHA-256 in the golden vector is only a reproduction checksum and
is not a signature prehash. Implementations must not replace the payload field with that digest.

Entries are ordered by algorithm and then key ID using ascending UTF-8 bytes. Readers reject rather
than reorder. Signature strings use unpadded base64url. Version 1 permits at most four entries and
four verification attempts; an ML-DSA-65 signature is 3,309 bytes. These bounds keep parsing and
verification predictable on slower NAS and mobile hardware.

Key IDs are 1–128 bytes from the ASCII set `A–Z a–z 0–9 - . _ : / @`. The container uses exactly the
JSON member order shown by `canonicalContainerJSON`, with no insignificant whitespace. Constraining
all string fields to non-escaping ASCII makes that canonical representation reproducible without
depending on a language's Unicode normalization or object-key sorting behavior.

Each owning protocol must govern and publish its fixed domain before emitting an extension. This
contract does not assign a domain to Offline Pack compact JWS: adding fields to that exact-header,
exact-claim format requires a separately versioned protocol. Existing Offline Pack Ed25519 tokens
and short-lived relay tokens are intentionally unchanged.

Core v1 registers only `beamfall.release-manifest.v1`, `beamfall.plugin-artifact.v1`, and
`beamfall.integration-worker-artifact.v1`; update manifests use the release domain. Core rejects an
unregistered domain. Other repositories must maintain their own closed domain registry while using
the same framing contract.

The extension is non-authoritative in this release, so removing it has no effect on the current
mandatory Ed25519 decision. A future post-quantum transition must receive an authenticated external
policy naming the exact required `(algorithm, key_id)` set and require both the legacy and PQ entries;
it must never accept merely any one valid entry. Key lookup is scoped by that tuple, unknown
algorithms never satisfy policy, and the container alone is not an anti-stripping policy.

Reference Go 1.27.4 benchmarks on an AMD EPYC 9V74 runner (December 2026) measured structural
validation at 7.5 µs, Ed25519 extension verification at 58 µs, and ML-DSA-65 extension verification
at 228 µs. These are observations, not device requirements; the enforceable work budget is four
bounded entries and at most four cryptographic verification attempts.
