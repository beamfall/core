# Release signatures for published contract artifacts

Ticket: CORE-0496 (`queue:core:main`), XCONTRACT-WRAPVEC-SIGN-1.

## Why

Producer-owned conformance artifacts (the ADR-0208 W-series wrap vectors today) are authenticated
only by the sha256 pin in `contracts/registry.json` and git provenance. Anyone who can edit the tree
can replace a corpus and its pin together, and consumers cannot tell that from an authorized Core
publication. Only a key the source tree does not hold can close that gap.

## What Changes

- New package `tools/wire-contract/artifactsign`: a detached
  `beamfall.contract-artifact-signature/v1` envelope, an Ed25519 signature over a domain-separated
  statement (boundary, artifact path, version, artifact sha256), a key id derived from the public
  key, the reference verifier, and the merge-gate policy.
- New operator command `tools/wire-contract/cmd/sign-artifact`: reads the release seed from the
  login keychain (read only), refuses unpinned bytes or an unrecorded key, writes
  `<artifact>.sig.json`, and prints the `releaseSigning` registry block.
- New conformance test checks every registry row key-free: skipped until a row records a key and
  an envelope; required and verified from then on.
- Release runbook `docs/release/contract-artifact-signing.md`.

## Non-goals

- Provisioning the release key or the first signature: that is the operator's release step.
- Publishing the ADR-0157 V-series grant vectors; they join the same mechanism once published.
