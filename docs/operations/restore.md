# Restore or roll back Beamfall offline

Restore is an offline host operation. The complete backup, verification, and retention runbook is
[Backup and restore](../security/runbooks/backup-restore.md).

## Choose the recovery path

- Use a verified Backup Set when recovering the server or moving back to a known-good full backup.
- Use a Rollback Snapshot only to return the databases to the state immediately before one upgrade
  session. It is a plaintext, database-only artifact under
  `<data-dir>/.pre-migration/<session-id>/manifest.json` (releases before CORE-0595 wrote it under
  `<data-dir>/backups/pre-migration/<session-id>/`); it is not a backup and does not contain
  secrets, TLS identity, or configuration.
- Never downgrade in place. Do not install or start an older Beamfall binary against a data
  directory that a newer binary may have migrated. Restore the pre-migration database tree while
  Beamfall is stopped, then start the selected prior binary.

## Roll back a migration

1. Select the exact Beamfall version that ran before the upgrade. Keep it stopped. Confirm the
   candidate manifest's `fromVersions` and `toVersions` tuple belongs to that upgrade session; the
   release manifest does not describe migrations, so do not infer a match from a release number or
   filename. If the prior binary version or session cannot be proved, stop and preserve the data
   directory for recovery.
2. Stop Beamfall and confirm the process has exited. A running server holds an exclusive lock on
   `<data-dir>/server.lock`, and the restore command refuses to proceed while that lock is held. The
   operating system drops the lock when the server exits or crashes, so a leftover file does not
   block a restore and need not be removed.
3. Select a trusted pre-migration manifest from
   `<data-dir>/.pre-migration/<session-id>/manifest.json`, or for a session written before
   CORE-0595, `<data-dir>/backups/pre-migration/<session-id>/manifest.json`. It must identify
   `type: "pre-migration"` and `restoreInstructionsVersion: 2`. Keep the whole session directory
   intact so its recorded database snapshots can be verified.
4. Run the guarded rollback command with the server still stopped:

   ```sh
   beamfall restore \
     --rollback-manifest /var/lib/beamfall/.pre-migration/<session-id>/manifest.json \
     --data-dir /var/lib/beamfall
   ```

   The command rejects a live server lock, a non-pre-migration or unsupported manifest, and any
   snapshot whose size or hash does not match the manifest. It stages and verifies the replacement
   before atomically replacing the database tree. The prior tree is retained as
   `db.pre-rollback-<timestamp>`.
5. Start the selected prior Beamfall binary. Verify liveness (`beamfall_up 1`), make an
   authenticated read, and compare expected library/media counts with the pre-upgrade record.
6. Keep the pre-rollback database tree and the trusted manifest until those checks succeed. If
   verification fails, stop Beamfall again and preserve both trees for recovery; do not attempt an
   in-place downgrade or hand-edit schema versions.

## Restore a verified Backup Set

For disaster recovery rather than migration rollback, follow the
[full restore runbook](../security/runbooks/backup-restore.md#restore). A v2 Backup Set contains
databases plus operational state and requires the separately held BackupKey. A legacy v1 backup is
database-only and requires secrets, TLS identity, and configuration to be re-provisioned. BackupKey
and Library Recovery Key material are never inside either artifact.

## Stage a restore from the console

An admin can also restore an encrypted Backup Set without a shell. On the console Backup page,
load the destination's history, select the set, and enter its BackupKey to see what it holds: its
databases and schema versions against the versions this server supports, its operational files,
and whether this server can restore it. The key is only used to open the set; it is never stored,
logged or shown again.

Staging decrypts the set into `<data-dir>/restore-staged`. A set newer than the running binary is
refused, as is one whose secrets or TLS identity differ from the server's unless the admin chooses
to replace them. The restore runs the next time `beamfall serve` starts, before the store opens,
through the same path as the offline restore: the data directory is kept as
`<data-dir>.pre-restore-<time>`, and a failed restore puts it back and is not retried. The console
reports the outcome and the rollback copy. If the original data cannot be put back, the server
refuses to start, leaving both directories for the operator. A staged restore can be canceled from
the console until the restart.

## Rollback detection for bucket backups (freshness receipts)

A bucket holder can swap in an older, still-valid backup object. When a freshness
receipt store is configured (`backup.FreshnessConfig`, or `ReplicationOptions.Receipts`
for replication sets), each confirmed backup write records a locally stored, authenticated
receipt (generation, ciphertext SHA-256, minimum envelope version). A checked restore
compares the stored object with the receipt before any plaintext is produced and fails with
`ErrFreshnessMismatch` for a rolled-back or replaced object.

- Restoring an older generation on purpose, or after the receipt directory was lost, uses
  `RestoreHistorical`, which reports the restore as `unchecked`. It needs only the Backup Key.
- `AdoptCurrent` re-records the current object as trusted after receipt loss. It cannot prove
  the object is the newest one.
- Receipts live outside the bucket and are not a secret. Keep them on the backing-up host.
  Receipt integrity uses a key derived from the public wrap key, so it detects damage and
  edits, not an attacker who can already rewrite local state.
- The server does not yet construct receipt stores and there is no CLI flag; this is the
  library contract only.
