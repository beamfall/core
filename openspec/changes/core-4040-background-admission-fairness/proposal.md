# Fair background admission, yield accounting and honest waiting state

Tickets: CORE-4040 (`queue:core:main`)

## Why

On a live server an asset catch-up job showed "Running · attempt 299" for 14 hours. Five governed
background jobs compete for one background-CPU slot. The holder yielded at each batch with no retry
delay and was claimed again within milliseconds, while every refused job backed off 30 s, so the
first job to win the slot after a playback preemption kept it indefinitely. Every refusal and batch
yield also counted as an attempt, and Console could not say why a job was waiting.

## What changes

- Governor admission for generation, sweep and scan leases is keyed by job ID. A job refused
  admission is recorded as a waiter with its first refusal time and reason (playback, scan, budget,
  turn). A free slot goes to the oldest waiter first; a job that just released its slot cannot take
  it back ahead of an older waiter. Waiters not seen for two minutes are dropped. Unkeyed callers
  keep the old behaviour.
- A sweep lease held longer than a bound (default 1 hour) is reaped when another job is waiting:
  its context is cancelled with a hold-expired cause, the job yields with its checkpoint, and its
  later release is a no-op. Generation, conversion and scan leases are not reaped.
- Refused admission is logged per job at most once every 10 minutes, or when the reason changes,
  with the reason and the time the job started waiting.
- Events migration 0038 adds `job.yield_count`, `job.wait_reason` and `job.waiting_since_ms`. A
  yield increments `yield_count`; a refused or preempted yield records why the job waits and keeps
  the earliest waiting time; a plain batch yield or an outcome clears it. `attempt_count` stays the
  lease fencing generation.
- GraphQL `JobInfo.attempts` excludes yields; `yields`, `waitReason` and `waitingSince` are added.
  `operationsGovernor` adds `activeScans`, `reaped`, `leases` and `waiters` as a read-only view.
  Wire contract 3.27.0 (additive).
- Console shows a waiting job as "Waiting: paused for playback since …", "paused for a library
  scan" or "queued behind other background work", in every shipped locale.
