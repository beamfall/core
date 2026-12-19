## ADDED Requirements

### Requirement: Queue entries carry an optional label

`script/gate-slot.py enqueue --label LABEL -- COMMAND` SHALL record LABEL in its queue entry, and
without `--label` it SHALL take the label from `BEAMFALL_GATE_SLOT_LABEL`. The label SHALL be one
line of at most 80 characters and SHALL appear after the pid and elapsed time wherever the entry is
described. `gate-slot.py enqueue` SHALL otherwise behave as `gate-slot.py -- COMMAND`.

#### Scenario: Labelled holder

- **WHEN** a caller enqueues with `--label core#336@6d1b8e59` and holds the slot
- **THEN** `status` and every waiter's notice name the holder's pid, elapsed time and that label

#### Scenario: Label from the environment

- **WHEN** a gate runs `gate-slot.py -- make gate` with `BEAMFALL_GATE_SLOT_LABEL` set
- **THEN** its queue entry carries that label with whitespace folded to single spaces

### Requirement: Status lists the holder and every waiter in order

`script/gate-slot.py status` (or `--status`) SHALL print the holder and then each waiter with its
queue position, each with how long it has held the slot or waited, after removing dead entries.

#### Scenario: Holder and two waiters

- **WHEN** one caller holds the slot and two wait
- **THEN** `status` prints three lines: the holder, then waiters 1 and 2 in arrival order

### Requirement: Callers that enqueue together each get one place

Callers that join the queue at the same moment SHALL each receive a distinct sequence number and
SHALL run one at a time in sequence order.

#### Scenario: Six callers at once

- **WHEN** six callers start together on a free slot
- **THEN** each command runs exactly once, no two overlap, and they run in sequence order
