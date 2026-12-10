# Signing published contract artifacts

Producer-owned conformance artifacts in `contracts/registry.json` (today the offline-pack W-series
wrap vectors, `offline-pack-wrap-vectors`) are pinned by sha256. The pin proves the bytes match
the row next to it, but anyone who can edit the tree can replace a corpus and its pin together.
A release signature closes that gap: an Ed25519 key that the source tree never holds signs the
exact published bytes, and consumers check the signature against a key they pinned when they
onboarded.

## The envelope

The signature is a detached `beamfall.contract-artifact-signature/v1` envelope at
`<artifact>.sig.json`, parsed strictly by `tools/wire-contract/artifactsign`:

```json
{
  "schema": "beamfall.contract-artifact-signature/v1",
  "boundary": "offline-pack-wrap-vectors",
  "artifact": "internal/conformance/testdata/offlinepack-wrap/v1.0.0/vectors.json",
  "version": "1.0.0",
  "artifactSHA256": "<registry pin>",
  "algorithm": "ed25519",
  "keyId": "ed25519:<first 16 hex digits of sha256(public key)>",
  "signature": "<base64 Ed25519 signature>"
}
```

The key signs a statement, not the raw file: the label `beamfall-contract-artifact-signature-v1`,
the boundary, the artifact path and the version, each followed by a NUL byte, then the 32-byte
SHA-256 of the artifact. Binding the boundary and version stops a signature being replayed onto
another boundary or release.

The registry row records the public half under `releaseSigning`:

```json
"releaseSigning": {"algorithm": "ed25519", "keyId": "ed25519:…", "publicKey": "<base64 32 bytes>"}
```

The key id is derived from the public key, so a row cannot pair a key with another key's id.

## Merge gate policy

`internal/conformance/contract_artifact_signature_test.go` checks every registry row with the
public key only, so the gate never needs a secret:

| Row records `releaseSigning` | Envelope present | Gate |
|---|---|---|
| no | no | skipped: not yet published |
| no | yes | fails: an envelope nobody can verify |
| yes | no | fails: signing is required once published |
| yes | yes | must verify against the pinned bytes |

Publication is the commit that adds both the key and the first envelope. After it, regenerating
the corpus keeps the gate red until the operator signs the new bytes.

## Release key

The key is an Ed25519 seed (32 bytes, standard base64) held as a generic password in the operator's
login keychain. It is separate from every other release key, including the app-update key. The
operator creates it once; agents and the gate never do. Suggested item: service
`beamfall-contract-release`, account `release`.

## Signing at release

Run from the core checkout at the release head, after the corpus and its pin are final:

```sh
go run ./tools/wire-contract/cmd/sign-artifact \
  -key keychain:beamfall-contract-release:release \
  -boundary offline-pack-wrap-vectors
```

The step refuses bytes that do not match the registry pin and a key other than the one the row
records. It reads the seed with `security find-generic-password -w` and changes nothing in the
keychain. On first publication, copy the printed `releaseSigning` block into each signed row, then
commit the rows and envelopes together. `-print-key` prints that block without signing.

Consumers vendor the key id and public key once, out of band, and pass them to
`artifactsign.VerifyPublication` as the trusted key, which rejects a registry whose key changed.
Record each run (command, head, key id, exit code, UTC) under `docs/release/evidence/`.

The in-tree gate cannot stop a writer who removes the row's key and the envelope together: the
tree is its own trust root. The consumer constants are the anti-downgrade. `beamfall-apple`
(`OfflinePackWrapSignatureTests`) and `beamfall-android` (`OfflinePackWrapSignatureTest`) carry a
`RELEASE_SIGNING_KEY` constant, empty until first publication. While it is empty they fail if a
vendored or live-core envelope appears; once it is set they require the vendored envelope and
verify it with that key, so a later core tree without a signature, or signed by another key, no
longer passes. Both verify `testdata/crosslang/offline-pack-wrap-vectors.rfc8032-test1.sig.json`
(the published RFC 8032 TEST 1 key, public test data) to prove they agree with this verifier.

After first publication, in each consumer: set the constant to the row's `releaseSigning` block and
vendor `vectors.json.sig.json` beside the vendored corpus, byte-identically.

New producer artifacts, such as the ADR-0157 V-series grant vectors once Core publishes them as a
single-file registry artifact, join by the same steps.
