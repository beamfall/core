# Run coverage beside the race steps on a large gate host

Ticket: CORE-0980 (queue:core:main). Related: CORE-4955.

## Why

A passing gate on the 32-core Linux host on 2026-12-23 took 3472 s. The coverage ratchet took 1430 s
and `race-short` 1064 s, one after the other, while the whole gate peaked at 6.7 GB of memory with
30.7 GB available at the start.

## What Changes

- **Overlap on a large host.** With at least 24 usable CPUs and 20 GiB of available memory, the gate
  runs coverage at the same time as `race-prove` followed by `race-short`.
- **Serial everywhere else.** A smaller host, a host whose capacity cannot be read, and a diff that
  can make `race-short` run a heavy package's full suite keep the existing order.
- **Both results reported.** Each lane finishes and is reported, and a failure in either fails the
  gate. The latency budgets still run with nothing alongside.
- **One owner for every step.** Parallel steps, the earlier lint, build and fuzz wave included, now
  share `run_step`'s launch and verdict code in the gate's own shell. That shell alone writes the
  output, and an interrupted parallel step is an abort (75) as it is in the serial order.

## Ticket status

This change does not meet CORE-0980's own acceptance criteria, and the ticket stays open. Still
missing:

- wall time and peak memory for at least two overlap layouts against the serial one on the same host;
- five consecutive runs of the adopted layout with no new false reds;
- the causes of the slow secret-scan and support script test steps.

## Non-goals

- Changing what any step runs, its floors, deadlines or test selection.
- An environment variable to force a layout. The gate's environment allowlist would drop it.
