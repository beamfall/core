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

### Requirement: Parallel steps share the serial verdicts

A signal from outside the gate to a parallel step's processes SHALL have the serial outcome: exit 75,
an abort row, the abort receipt and the sender note. When another step fails, the gate SHALL exit 1
and leave no abort receipt. A step whose verdict cannot be recorded SHALL fail the gate in either
layout. Only the gate's own shell SHALL write to the gate's output.

#### Scenario: One lane is interrupted

- **WHEN** a TERM from outside the gate reaches coverage's processes while `race-short` passes
- **THEN** the gate reports coverage as aborted, writes the abort receipt and exits 75

#### Scenario: One lane is interrupted and the other fails

- **WHEN** coverage is interrupted and `race-short` fails
- **THEN** the gate exits 1, records an abort row and a fail row, and leaves no abort receipt

#### Scenario: Lanes end together

- **WHEN** both lanes end at the same moment and the gate's output is a regular file
- **THEN** every line of both lanes appears once

#### Scenario: A release evidence row cannot be written

- **WHEN** a parallel step passes in release mode but its evidence row cannot be written
- **THEN** the step fails and the gate exits non-zero
