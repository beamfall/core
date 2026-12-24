## ADDED Requirements

### Requirement: Large hosts overlap the coverage and race steps

The full gate SHALL run the coverage ratchet at the same time as `race-prove` followed by
`race-short` when the host has at least 24 usable CPUs and 20 GiB of available memory and the diff
cannot promote a heavy package's full race suite. Otherwise, including when CPU count or available
memory cannot be read, it SHALL run them in the serial order. It SHALL print the layout and reason.

#### Scenario: Large host

- **WHEN** the host has 32 usable CPUs and 28 GiB available and no heavy package changed
- **THEN** coverage overlaps `race-prove` and `race-short`, and the latency budgets start after both

#### Scenario: Small or unreadable host

- **WHEN** the host has 12 CPUs, or its available memory cannot be read
- **THEN** the gate keeps the serial order and prints why

### Requirement: Overlapped steps keep their verdicts

Both overlapped lanes SHALL finish and be reported, a failure in either SHALL fail the gate, and
`race-short` SHALL start only after `race-prove` passes. Interrupting the gate SHALL retire both.

#### Scenario: One lane fails

- **WHEN** coverage fails while `race-short` passes
- **THEN** the gate prints both results, exits non-zero and does not start the latency budgets
