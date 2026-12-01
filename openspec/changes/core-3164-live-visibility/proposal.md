# Duplicate merges and trash restore recheck live Library visibility at write time

Tickets: CORE-3164 (`queue:core:main`), closing its residual gap CORE-3768.

## Why

CORE-3164 found that scoped mutations trusted the Library filter resolved when the request
authenticated. Slices CORE-3745 and CORE-3753 moved field locks, trash, operator relations, bulk
edit, entity merge and every undo onto a live write scope that re-reads the session, Profile,
grants, ceilings, device role and Reveal inside the write transaction. The duplicate merge
(`MergeApply`, reached from `mergeMedia`, `bulkMergeDuplicates` and
`bulkMergeDuplicatesSelected`) was left on the request-time snapshot, and it read Library
visibility and the duplicate cluster from the catalog reader before the write transaction began.
A session that exited Reveal or a Profile that lost its Library grant mid-request could still
trash duplicates in a Library it no longer sees.

## What Changes

- `MergeApply` opens the catalog write transaction first, resolves the live write scope inside
  it, and reads Library visibility and the duplicate cluster from that transaction. The Library
  must be visible to both the request filter and the live policy.
- Each cluster member is checked against both policies. The keep target must be visible; a
  member the caller cannot see (for example, above its certification ceiling) is not trashed or
  journaled.
- The write commits through the shared deadline check, so a session that expires or loses admin
  elevation before commit refuses the merge.
- `RestoreMedia` (`restoreMedia`, Manager) reads the trashed Media's Library and checks it
  against both policies inside the write transaction, then commits through the same deadline
  check. It previously read the trash listing from the catalog reader before the transaction.
- The GraphQL resolvers pass a bound write filter: `mergeMedia` and `restoreMedia` require
  Manager, the two Health merges require admin.

## Non-goals

- No GraphQL or wire contract change; refusals use the existing errors.
- Personal-state writes (favorite, watched, rating, markers, collections) and managed-path file
  operations still use the request filter; they are outside CORE-3164's listed families.

## Failure modes

- Reveal exited or Library grant revoked before the write: `unknown library`, nothing written.
- Ceiling tightened so the keep target is hidden: the not-a-duplicate-cluster refusal, nothing
  written.
- Device revoked, session expired, Profile disabled, Manager demoted: the live-scope error,
  nothing written.

## Rollback

Revert the commit. No stored data or schema depends on it.
