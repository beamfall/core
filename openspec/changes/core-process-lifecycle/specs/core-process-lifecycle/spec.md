## ADDED Requirements

### Requirement: One durable Stream-Token key across concurrent first boots

The server SHALL create the Stream-Token key file exclusively and atomically, exposing only
complete key content. A boot that finds a key already published SHALL use that key rather than
its own candidate.

#### Scenario: Two first boots race

- **WHEN** two server processes start against an empty data dir at the same time
- **THEN** both serve with the same key, and that key is the one stored in the key file

#### Scenario: Restart after the race

- **WHEN** the server restarts after a concurrent first boot
- **THEN** it reads the same key back

### Requirement: Heavy governor jobs end before the store closes

The server's shutdown SHALL refuse new heavy governor jobs and cancel running ones in the phase
that cancels its runtime workers. It SHALL wait for every admitted heavy job to release inside the
bounded worker join, before the runtime checkpoint and the store close.

#### Scenario: Job running at shutdown

- **WHEN** a heavy job is running and shutdown reaches its cancel phase
- **THEN** the job is cancelled, and the worker join returns only after the job releases

#### Scenario: Job already preempted

- **WHEN** a transcode preempted a heavy job that has not yet released
- **THEN** shutdown still waits for that job to release

#### Scenario: Job started during shutdown

- **WHEN** a heavy job is started after the cancel phase
- **THEN** it is cancelled at once and never registered

### Requirement: Node session handlers finish before the store closes

Node session shutdown SHALL close every live node connection and SHALL return only after every
connection handler, including one inside its session admission, has returned.

#### Scenario: Admission in flight at shutdown

- **WHEN** shutdown starts while a handler is inside its session admission
- **THEN** shutdown returns only after the admission returns, so the store close that follows
  never races it
