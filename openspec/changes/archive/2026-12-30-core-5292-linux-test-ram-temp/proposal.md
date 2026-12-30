# RAM temp folder for Go tests on Linux

Ticket: CORE-5292, `queue:core:main`.

## Why

SQLite flushes to disk on every commit (the store's `PRAGMA synchronous = FULL`). On the WSL test
host those flushes are most of the store, graph, app and server test time (CORE-5258). Tests throw
their data away, so the flushes buy nothing there.

## What Changes

- `script/ram-tmp.sh COMMAND...` runs a command with its temp folder on a private tmpfs. It goes
  around the whole `go` command: a `go test -exec` wrapper would turn Go's test cache off, which
  `make test` and the coverage step rely on.
- On Linux the full gate's App Store, coverage, Live TV Dev and `race-short` steps and `make test`
  use it. Other runs can opt in with the same prefix.
- Tests fall back to the disk when the mount is not possible or memory is low.

## Impact

- The store and its durability setting do not change. macOS runs do not change.
- Test binaries are still built and linked on disk.
