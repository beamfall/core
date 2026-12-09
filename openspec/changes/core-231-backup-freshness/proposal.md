## Why

Core issue #231. BBK1 v4 authenticates its header, recipient, suite and immutable `backupID`, but a
storage attacker can overwrite the current object with an older, still-valid envelope under the
same `backupID` (including a v1-v3 envelope after a hybrid upgrade). The stateless
`Service.Restore` cannot tell that rollback from an intentional historical restore. Ciphertext plus
the Backup Key can prove content and identity, not which valid generation is newest, so freshness
needs trusted state outside the replaceable object.

## What Changes

- Add a **freshness receipt**: a small record the backing-up host persists locally, never in the
  bucket, binding `backupID`, a monotonic `generation`, the SHA-256 of the exact stored envelope and the
  minimum accepted envelope version.
- Authenticate each receipt with an HMAC under a key derived from the Backup Key, so a tampered
  receipt file is detected and no Beamfall service is involved.
- `Service.Backup*` advances the receipt only after the bucket confirms the write.
- `Service.Restore` takes a freshness mode. The default **checked** mode refuses an object whose
  digest is not the receipt's, or whose version is below the receipt's minimum. **Historical** mode
  restores any valid envelope but only when the operator asks for it explicitly, and is reported as such.
- Deleting or losing the receipt state is defined: restore refuses by default (`receipt missing`) and
  the operator picks historical mode or re-adopts the current object, which writes a new receipt at
  the next generation.
- Zero-knowledge hosting and disaster recovery without Beamfall services are unchanged: the receipt
  is local, and historical mode needs only the Backup Key and the ciphertext.

## Out of scope

- Receipts held by a Beamfall cloud service, and multi-writer generation coordination.
- Changing the BBK1 wire format; the generation lives in the receipt, not the envelope.

## Impact

`internal/backup` (service, a new receipt store), the restore/inspect CLI and the replication
writer. Tracked by issue #231; the CORE ticket is created with this change.
