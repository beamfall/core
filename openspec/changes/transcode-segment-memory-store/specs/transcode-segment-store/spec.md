## ADDED Requirements

### Requirement: Live transcode segments can be held in memory

The server SHALL offer a transcode segment store setting with the values `auto`, `memory` and
`disk`. With `memory`, or `auto` when enough memory is available at startup, media segments of
plaintext live HLS sessions SHALL be held in a bounded in-process store and served from it instead
of being written to the transcode scratch directory. With `disk` the server SHALL write segments to
the scratch directory as before. Encrypted sessions SHALL keep using the scratch directory.

#### Scenario: Memory mode writes no segments to disk

- **WHEN** the store is `memory` and a plaintext live session transcodes segments within its caps
- **THEN** the segments are served from memory
- **AND** no media segment file is created in the session's scratch directory

#### Scenario: Disk mode is unchanged

- **WHEN** the store is `disk`
- **THEN** every segment is written to and served from the scratch directory as before

#### Scenario: Auto picks disk on a small host

- **WHEN** the store is `auto` and available memory at startup is below the memory threshold
- **THEN** the server uses disk and logs that it chose disk and why

### Requirement: Memory use is capped with a disk fallback

The memory store SHALL enforce a per-session cap and a global cap. A segment upload that would pass
either cap SHALL be written to the scratch directory under the normal disk admission instead, and
the server SHALL count and log the fallback. Memory held by the store SHALL never exceed the global
cap.

#### Scenario: A full store spills to disk

- **WHEN** a segment upload would pass the global or per-session cap
- **THEN** the segment is published on disk and served from there
- **AND** the fallback counter increases and a log line names the session and cap

### Requirement: Memory segments behind the playhead are evicted

The memory store SHALL drop a session's memory-held segments that are more than a rewind window
behind the newest segment requested on that rung, unless the session shares its encoder with other
sessions. A request for a dropped segment SHALL restart the encoder at that segment rather than
wait for it. Session teardown SHALL drop all of the session's memory-held segments.

#### Scenario: Playback releases memory behind the playhead

- **WHEN** a viewer requests segment N on a rung
- **THEN** memory-held segments of that rung older than N minus the rewind window are released

#### Scenario: Seeking back past the window

- **WHEN** a viewer requests a segment that was released from memory
- **THEN** the encoder restarts at that segment and the request is served once it is produced

#### Scenario: Session end releases memory

- **WHEN** a live session ends
- **THEN** all its memory-held segments are released and no encoder process or goroutine of the session remains
