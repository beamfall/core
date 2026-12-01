# A synchronous Offline Pack request returns the pack its own job built

Ticket: CORE-3117 (`queue:core:main`).

## Why

`createOfflinePack` without a `quality` builds the pack before it answers. It queued a job with no
pack ID, ran one interactive job, then returned the newest pack for the same Profile and target.
Two overlapping requests for one target could therefore both receive the same pack: one sealed to
the other Device's key, or one whose manifest shape the caller rejects. The job dedupe key also
left out the Device, so two Devices joined one job. A request whose own job failed could return a
pack another request had just sealed.

## What Changes

- The synchronous path assigns a result pack ID before it queues the job, carries it in the job
  payload (`resultPackID`), and returns the pack with that ID. A request that joins an active job
  reads the ID from that job's payload.
- The synchronous dedupe key adds the Device, the device public key and the selected versions to
  the Profile, target and manifest shape, and is kept apart from every background build's key.
- The request waits for its own job to finish. It no longer assumes that the one job the runner
  claimed was its own, and it reports a failed or cancelled job as a failure.
- A result pack ID has no pending build row, so a synchronous build is still never listed,
  retried or cancelled as a background build.

## Impact

- `internal/graph/graph_offline_packs.go`, `internal/offlinepack/offlinepack.go`.
- No GraphQL schema or wire contract change. The job payload gains an optional field; payloads
  queued before this change still run.
