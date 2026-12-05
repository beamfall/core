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
- Keep destination publication authority entirely inside Core. A worker receives a distinct
  write-only artifact-staging capability and non-secret job/publication/binding digests; it never
  receives or echoes the destination sink bearer.
- Define a closed staged-object and producer-job lifecycle with fail-closed transitions, explicit
  cancellation/expiry, and reconciliation rules for interrupted work.
- Define narrow authorization, artifact-reading, atomic-publication, status-lookup, and audit seams.
  Publication uses a stable commit key, verifies bytes, and carries a revocation fence that the
  sink consumes at its publication linearization point.
- Keep the foundation dormant: no public endpoint, worker transport, parser, inference provider,
  Store migration, or Integration Host file/ingest capability is activated in this slice.

## Security and failure posture

- Bearer capabilities contain at least 256 bits from a CSPRNG, use domain-separated SHA-256
  fingerprints and constant-time comparison, never appear in errors, and are never accepted as
  paths or URLs.
- Expired, consumed, cancelled, cross-plugin, cross-job, or digest-mismatched objects fail closed.
- Authorization is fenced: the sink validates and consumes a current revision at its atomic commit
  point, so a revoked grant cannot be rescued by an older staged object or job lease.
- Publication is idempotent and atomic by a stable plugin/action/job/artifact/destination commit key.
  A lost response is resolved through sink status lookup rather than a second publication. Audits
  distinguish intent, committed and failed/reconciliation outcomes.
- Reconciliation may remove expired/uncommitted inputs, artifacts and sensitive checkpoints after
  their job is terminal, but never removes a committed publication.

## Non-goals

- No wire or SDK pin, schema migration, Graph operation, Console surface, worker launch, parser,
  text normalization, synthesis, media assembly, or filesystem implementation.
- No activation of the dormant broad `Jobs`, `Ingest`, or `FileMut` Integration Host seams.
- No producer-specific retry policy or automated invocation.

## Compatibility

This is an additive internal package and OpenSpec capability. Existing jobs, plugin actions, scans,
ingest, and media publication are unchanged.

