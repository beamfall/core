# Discard plaintext upload staging when a Library turns Encrypted

Ticket: CORE-3813 (`queue:core:main`).

## Why

Upload sessions stage plaintext `.part` files under the data dir. Creating a session for an
Encrypted Library is already refused, but a Library can turn Encrypted while a session is open.
That session then kept accepting chunks and its plaintext bytes stayed on disk until the 24-hour
idle sweep, which breaks the Encrypted Library at-rest guarantee.

## What Changes

- Turning a Library Encrypted removes every staged upload session for it once the change commits.
- Status, append, commit and cancel treat a session whose Library is Encrypted as gone: they
  remove its staged files and answer not found, so no chunk is ever appended for it.
- The periodic upload sweep repeats the discard, so a removal that failed or was interrupted is
  retried without waiting out the idle timeout.
- Uploads into unencrypted Libraries are unchanged. No route, GraphQL, wire contract or migration
  change.

## Impact

- `internal/store/media_upload.go`, `internal/store/store.go` (`SetLibraryBacking`).
- Encrypted staging for resumable backup uploads (CORE-0087) is not reused: no media upload session
  can be created for an Encrypted Library, so there is never a session to stage encrypted. The
  bytes at risk were staged before the Library turned Encrypted, and the fix is to delete them.
