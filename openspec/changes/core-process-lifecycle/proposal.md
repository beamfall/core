# Deterministic core process lifecycle: stream key, heavy jobs, node sessions

Ticket: CORE-0699 (`queue:core:main`), COREAI-LIFECYCLE-1.

## Why

The 2026-07-28 release review found lifecycle gaps in the core server. Claim fencing and watcher
root removal have since landed (CORE-1280 and the claim-fence work). Three gaps remained:

- Two first boots against one data dir could each write a different Stream-Token key. The loser
  kept serving with a key the file no longer held, so tokens it issued failed after a restart.
- The governor's heavy-job cancellation (`StartJob`, `CancelClass`) had no production teardown
  path. A heavy job could outlive the store close.
- The node session listener already joined its handlers before the store closed, but no test
  proved that a handler inside its session admission is joined.

## What Changes

- The Stream-Token key is created exclusively and atomically. A boot writes its candidate to a
  synced temp file and hard-links it into place. If a key already exists the link fails, and the
  boot reads that key back. A filesystem without hard links falls back to an exclusive create.
- The governor gains `RetireJobs` (refuse new heavy jobs, cancel running ones) and `WaitJobs`
  (join every admitted job, including ones preemption already cancelled). The app's shutdown calls
  them in its cancel phase and inside its bounded worker join, before the checkpoint and store
  close.
- A race test proves node session shutdown waits for an in-flight admission before the store
  closes.

## Non-goals

- No wire, schema or migration change.
- No new heavy-job producers; inference still has none in production.
