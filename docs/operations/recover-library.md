# Recover a quarantined encrypted library

Use `beamfall recover-library` after an interrupted shutdown or failed
checkpoint leaves a working database. This command needs the stopped
server's data directory, the local administrator password and the selected
library's **recovery key**. A backup key unlocks a backup and cannot replace
either credential.

1. Stop Beamfall and any other writers. Keep a protected, independent copy
   of the source including its databases, WAL files, secrets and encrypted
   originals. Leave the working directory intact. Run recovery on a
   [supported server platform](../../README.md#clients-and-platforms)
   (Linux or macOS).
2. Choose a new output name under a trusted, private directory on encrypted
   storage with room for the entire data directory and temporary databases.
   Use real paths without symbolic links or parent (`..`) components. Run under the server account.
3. Connect a trusted credential provider to standard input. It must write
   the administrator password on line one and recovery key on line two,
   then close the pipe. Never put either value in arguments or shell history.
   The command rejects interactive terminal input.

```sh
beamfall recover-library --data-dir /srv/beamfall \
  --library-id LIBRARY_ID --output /srv/recovery/attempt-01
```

The example shows the receiving end of the pipe. Check the exit status and
retain the redacted result in your operator log. Recovery takes the server
lock, checks credentials in a private staging copy, checkpoints committed
transactions, checks SQLite integrity and ownership, then decrypts the new
seal to compare its digest. Recovery needs one unambiguous quarantined
catalog containing media rows. It refuses empty, mixed or multiple affected
catalogs, pending key rotations and unsupported working files. It also
refuses a staged Console restore, even an incomplete one. On startup a
pending restore could replace the repaired catalog. Preserve the staged
set and resolve the restore separately before retrying recovery. Resolve a
pending rotation on the original installation before taking a new copy. Recovery also refuses a nonempty WAL
when it cannot account for the entire file. SQLite reuses the log, so older
frames after the committed data are normal and accepted. A damaged, partial
or uncommitted tail causes this refusal even when some data is readable.
A stop during the first write after SQLite restarts the log also causes it.
Preserve the log for inspection. Do not truncate it. Ordinary unlock never
runs repair.

A successful run publishes `/srv/recovery/attempt-01/data`. Treat the copy
as sensitive. It includes credentials and shares the server identity. Keep
the original offline. Start the copy in isolation, unlock the library and
compare every expected original, caption, membership and access grant before
cutover. Temporary privileges expire. Managed encrypted paths rebind on
unlock. External files outside the data directory still need their own
backup and mounts. A valid catalog does not prove those files exist.

If interrupted, keep the original as the rollback source. Protect any
remaining `.incomplete` directory as plaintext evidence. Never start it.
If a result exists after a filesystem error, keep it isolated until checked.
Resolve the failure and retry from the original with a fresh output name.
