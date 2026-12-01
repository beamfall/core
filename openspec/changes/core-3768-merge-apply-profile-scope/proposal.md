# Duplicate merges stay inside the caller's Profile scope

Ticket: CORE-3768 (`queue:core:main`, from the CORE-3753 review).

## Why

`mergeMedia`, `bulkMergeDuplicates` and `bulkMergeDuplicatesSelected` passed the unbound request
Library filter to `MergeApply`, and `MergeApply` checked only that the Library was visible. A
Profile could therefore trash a byte-identical duplicate hidden from it by Reveal, a certification
ceiling or a missing grant, and could keep a hidden Media as the survivor. The sibling Library
writes (CORE-3745, CORE-3753) already bind the request to the Profile and recheck live policy under
the catalog writer.

## What Changes

- The three resolvers pass the request-bound Manager write filter.
- `MergeApply` resolves live Library write policy inside its catalog write transaction, refuses a
  survivor the caller cannot see as not found, trashes only the duplicates the caller can see, and
  commits through the session-deadline check.

## Impact

- `internal/graph/graph_fileops.go`, `internal/graph/graph_health.go`, `internal/store/file_operations.go`.
- No wire or schema change.
