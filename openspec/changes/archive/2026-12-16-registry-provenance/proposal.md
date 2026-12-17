# Publish verifiable plugin metadata (CORE-4669)

The registry builder currently presents a package digest as a source revision,
notice digest and provenance. Require per-artifact evidence for publication.
Keep fixtures explicit and pin separate registry and author public keys in
release builds. Bootstrap with an empty signed catalog until reviewed artifacts
exist. This change grants no new plugin IDs and publishes no Core release.

Reject missing or mismatched evidence before publication. Check distinct
digests in a verified catalog and confirm release-only registry discovery.
Roll back by withholding the release and publishing a higher-sequence corrected
catalog with the same trusted registry key.
