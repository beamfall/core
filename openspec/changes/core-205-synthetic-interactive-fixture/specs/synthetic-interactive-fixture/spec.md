## ADDED Requirements

### Requirement: The synthetic fixture is offline and non-authoritative

The fixture SHALL expose no server route, listener, transport, filesystem access, process launch,
credential, grant parser, or authorization decision. It SHALL accept only bounded synthetic input
that a test harness labels as already authorized, and that label SHALL confer no production
authority.

#### Scenario: Caller asks the fixture to authorize input

- **WHEN** a caller needs a grant or authorization decision
- **THEN** it must use Core's production security boundary because the fixture provides no such API

### Requirement: Frames are fixed and deterministic

The fixture SHALL render 1280x720 RGBA frames into a caller-owned exact-size buffer. Given identical
accepted inputs and monotonic times, it SHALL produce byte-identical frames and traces without wall
clock, random, network, file, process, or device input.

#### Scenario: The same sequence is replayed in two producers

- **WHEN** two fresh producers receive identical valid input and capture timestamps
- **THEN** their frame bytes, decoded markers, and traces are identical

### Requirement: A visual marker correlates input to presentation

Every frame SHALL contain a versioned threshold-decodable visual marker with a magic value, frame
number, latest accepted input sequence, and checksum. The marker SHALL contain no Session, Profile,
Device, target, content, grant, or controller identifier.

#### Scenario: One marker cell is corrupted

- **WHEN** a decoder observes a marker whose checksum no longer matches
- **THEN** it rejects the marker instead of correlating it to an input

### Requirement: Input and trace ordering is causal

Accepted input sequences SHALL start above zero and increase strictly. Synthetic input capture,
Core receive, guest apply, and frame capture times SHALL use one injected monotonic origin and obey
that causal order. A rejected event SHALL change neither frame state nor trace capacity.

#### Scenario: An older sequence arrives

- **WHEN** an input sequence is duplicated or lower than the last accepted sequence
- **THEN** the fixture rejects it without changing the next frame marker or trace

### Requirement: Fixture resources are bounded

A producer SHALL require a positive trace capacity no greater than 36,000 frames, equivalent to ten
minutes at 60 fps. It SHALL retain no more traces than that capacity, allocate no frame internally,
and refuse another frame when full. Input slots and marker payloads SHALL have fixed sizes.

#### Scenario: Trace capacity is exhausted

- **WHEN** a caller requests one more frame than the declared capacity
- **THEN** rendering fails before changing the destination buffer or producer state
