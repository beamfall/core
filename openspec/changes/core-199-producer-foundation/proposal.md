# Capability-safe producer foundation

Ticket: CORE-199 (`queue:core:main`).

## Why

Core's durable job substrate can resume bounded background work, but it has no generic contract for
an operator-authorized file staged for a plugin producer or for a generated artifact awaiting
publication. Reusing host paths, the broad ingest/file-mutation seams, or raw bearer capabilities in
durable rows would turn document conversion and later producer workflows into a filesystem and
authorization bypass.

CORE-199 needs a small platform-owned boundary before any parser or inference worker is connected:
opaque capabilities, exact byte/digest declarations, expiring ownership, versioned checkpoints,
authorization rechecks, and atomic publication. The boundary is generic and contains no document,
speech, book, model, or Library-domain vocabulary.

## What Changes

- Add a store-neutral producer foundation that validates staged-input, job, checkpoint, generated
  artifact, resource-budget, and publication-intent records against fixed host ceilings.
- Bind every staged object to one plugin, action, producer job, declared name, exact size/digest,
  expiry, and hashed bearer capability. Durable metadata never contains a usable bearer token or a
  host path.
- Define a closed staged-object and producer-job lifecycle with fail-closed transitions, explicit
  cancellation/expiry, and reconciliation rules for interrupted work.
- Define narrow authorization, artifact-reading, atomic-publication, and audit seams. Publication
  requires a fresh authorization decision and byte-for-byte size/digest verification before the
  atomic sink is called.
- Keep the foundation dormant: no public endpoint, worker transport, parser, inference provider,
  Store migration, or Integration Host file/ingest capability is activated in this slice.

## Security and failure posture

- Bearer capabilities are random, bounded, compared through SHA-256 fingerprints, never embedded in
  errors, and never accepted as paths or URLs.
- Expired, consumed, cancelled, cross-plugin, cross-job, or digest-mismatched objects fail closed.
- Authorization is rechecked immediately before publication; a revoked grant cannot be rescued by
  an older staged object or job lease.
- Publication is audit-first and atomic. A failed audit or verification performs no publication;
  an interrupted atomic sink remains the sink owner's reconciliation responsibility and cannot
  turn a partial artifact into visible Media.
- Reconciliation may remove expired/uncommitted inputs, artifacts and checkpoints after their job
  is terminal, but never removes a committed publication.

## Non-goals

- No wire or SDK pin, schema migration, Graph operation, Console surface, worker launch, parser,
  text normalization, synthesis, media assembly, or filesystem implementation.
- No activation of the dormant broad `Jobs`, `Ingest`, or `FileMut` Integration Host seams.
- No producer-specific retry policy or automated invocation.

## Compatibility

This is an additive internal package and OpenSpec capability. Existing jobs, plugin actions, scans,
ingest, and media publication are unchanged.

