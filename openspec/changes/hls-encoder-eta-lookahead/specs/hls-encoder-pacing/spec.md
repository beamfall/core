## ADDED Requirements

### Requirement: Per-run encoder frontier

The server SHALL take a live HLS encoder's produced frontier as the last segment of the unbroken
run of segments starting at that encoder run's base segment. Segments past a gap SHALL NOT count
toward the frontier.

#### Scenario: Segments left by an earlier generation

- **WHEN** an encoder restarts at segment 10 after a backward seek and segments 50 to 55 remain on
  disk from the earlier run
- **THEN** the frontier is the last segment the new run has written contiguously from 10, not 55

### Requirement: Encode-ahead pacing

The server SHALL pause a live HLS encoder whose frontier is at least 16 segments past the highest
segment the viewer requested while no request waits on it, and SHALL resume the same process, without
a restart, when a request comes within 6 segments of the frontier or any request waits on it. A
paused encoder SHALL stay admitted and SHALL be torn down within the normal reap bound.

#### Scenario: Viewer stops at segment 2

- **WHEN** the viewer stops requesting at segment 2 and the encoder has produced segment 19
- **THEN** the encoder is paused, and a later request for segment 13 resumes the same process

### Requirement: Rate-aware forward-seek lookahead

The server SHALL measure each encoder run's segment production rate from frontier advances,
excluding time the run spent paused. A request past the frontier SHALL wait for the running encoder
when it is within 3 segments of the frontier, or when the run has a rate sample and the request's
ETA at that rate is below the post-seek latency budget; otherwise the encoder SHALL restart at the
request. A run with no rate sample SHALL keep the fixed lookahead.

#### Scenario: Fast encoder

- **WHEN** the encoder produces 4 segments per second and a request lands 10 segments past the
  frontier
- **THEN** the request waits and is served by the running process

#### Scenario: Slow encoder

- **WHEN** the encoder produces 0.5 segments per second and a request lands 10 segments past the
  frontier
- **THEN** the encoder restarts at the requested segment
