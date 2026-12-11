# BUGREV0926-FU-CORE-BACKUP-STAGING-PREMIGRATION-1 (CORE-0595) evidence

Base: `origin/claude/stack-11` (`30c5d5bdc`), plus this change. Run 2026-12-11, go1.27.5
darwin/arm64, `GOWORK=off`.

## What was open on the base

Every pre-migration session snapshot went to `<data-dir>/backups/pre-migration/session-<id>/`:
plaintext `catalog.db` and `events.db` copies, beside the Backup Sets operators copy off-host.
When no session snapshot applies, the per-database `VACUUM INTO` fallback (`backupDatabase`)
wrote plaintext copies to the same directory. The encrypted-library writers
(`backupEncryptedLibraryCiphertext` and the session's `encrypted-library/` entries) copy sealed
ciphertext only, so they were not the plaintext source.

## Change

- New snapshot location `<data-dir>/.pre-migration` (`preMigrationSnapshotDir`), created 0700 and
  re-chmodded 0700 before each session, outside `<data-dir>/backups`. `Open` passes it to both
  migration sets, and `canonicalMigrationLayout` accepts only it. So both the session snapshot and
  the `VACUUM INTO` fallback now write outside `backups/`.
- The legacy directory (`legacyPreMigrationSnapshotDir`) is still read and never written:
  - Resume: a migration interrupted before the upgrade reuses its matching legacy session
    instead of writing a second plaintext copy.
  - Retention (`recordSuccessfulMigrationBoot`): lists both locations oldest-first and keeps the
    two newest after the soak. Older legacy sessions therefore age out under the existing rule.
    Soak state lives in the new location.
  - Restore hints: `newestLocalBackup` (degraded-boot restore hint) and
    `EncryptedLibraryBackupRotationArtifacts` list sessions from both locations.
- Snapshots already on disk are not moved. Data-dir backup destinations are not refused.
- Encrypted-library per-library ciphertext backups stay in
  `backups/pre-migration/encrypted-library/<lib>` (ciphertext by design).
- Runbooks: `docs/security/runbooks/backup-restore.md` names both locations and says to exclude
  `backups/pre-migration/**` from off-host copies. `docs/operations/restore.md` points rollback at
  the new path and names the legacy one.

## Checks

| Check | Result |
|---|---|
| `go test -count=1 -run 'PreMigration' ./internal/store/` | ok (the 3 new tests and the 2 existing `TestMigrate*PreMigration*` tests) |
| `TestPreMigrationSnapshotsStayOutOfBackupStaging`: Open a fresh data dir, then scan `backups/` for files with the SQLite header; the new dir is 0700, holds one session and verifies | ok |
| `TestPreMigrationLegacySnapshotsStayReadableAndRetained`: restore hint finds the legacy session, then a newer one; three soak boots prune the legacy session, keep the two newest, write no state under `backups/` | ok |
| `TestPreMigrationResumeReusesLegacySessionSnapshot`: catalog migrated with its session moved to the legacy dir, then Open resumes events without a new session | ok |
| Existing snapshot, soak, resume, rollback, health, degraded-boot and fixture-drill tests in `internal/store`, repointed at the new dir | ok |
| `cmd/beamfall` `TestRollbackMigrationCommandVerifiesBeforeCreatingMissingTarget`, `TestRestoreCommandRollsBackMigrationSnapshotWithoutKey` | ok |
| `internal/app` `TestRunRecordsMigrationBootOnlyAfterListenerBinds` | ok |
| `internal/graph` `TestRewrapEncryptedLibraryRotatesFilesAndRecoveryKey` (lists rotation artifacts) | ok |
| `gofmt -l`; `golangci-lint run --new-from-rev=origin/claude/stack-11` on store, cmd/beamfall, app | clean, 0 issues |

Red proofs:
- On the base, the first two new tests failed: plaintext `catalog.db` and `events.db` were found
  under `backups/pre-migration/session-*`, and the newest-backup hint ignored `.pre-migration`.
- With the legacy lookup removed from `ensureMigrationSessionSnapshot`, the resume test failed: it
  found a second plaintext session in `.pre-migration`.

Not run: whole-package runs, `-race`, the gate (batch rule).

## Scope notes

Files beyond the ticket's Allowed Paths, each needed for the move:
- `internal/store/sqlite_migration.go` (canonical layout and legacy resume lookup).
- `internal/store/sqlite_health.go` (restore hint reads both locations).
- Tests that named the old path: `snapshot_restore_test.go`, `sqlite_test.go`,
  `sqlite_degraded_boot_test.go`, `backup_fixture_test.go`, `cmd/beamfall/{backup,main}_test.go`,
  `internal/app/shutdown_test.go`.
- `docs/operations/restore.md` (rollback path).

`internal/store/migrate/**` and `internal/store/media_upload.go` were not touched.
