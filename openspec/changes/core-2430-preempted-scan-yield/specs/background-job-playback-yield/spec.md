## ADDED Requirements

### Requirement: A preempted scan stops at the next walk entry

A library scan whose context is cancelled SHALL stop walking at the next directory entry, whether
that entry would be scanned or skipped, in the count pass and in the walk. It SHALL NOT make
folder decisions from probes the cancellation prevented, and SHALL NOT run the end-of-scan passes.

#### Scenario: Cancellation among skipped entries

- **WHEN** a scan is cancelled while walking entries it skips
- **THEN** it reads no further entries and returns its latest checkpoint

#### Scenario: Cancellation during folder preflight

- **WHEN** a scan is cancelled while probing a folder's files
- **THEN** no plugin is asked to parse that folder on missing probes

### Requirement: A stopped scan keeps its artwork decisions

A scan stopped by cancellation SHALL write the local-artwork decisions of the Media it completed
on a context that outlives the cancellation, for at most 3 seconds, and SHALL leave the rest for
the next scan without logging a cancellation warning.

#### Scenario: Preempted scan with pending artwork releases

- **WHEN** a scan is preempted after completing Media whose local artwork was removed
- **THEN** those releases are written and no `context canceled` warning is logged

#### Scenario: Slow artwork store

- **WHEN** the artwork store blocks during the flush of a stopped scan
- **THEN** the scan returns within the 3 second bound

### Requirement: Slow yields are logged

The server SHALL log one Warn line naming the job id, kind and seconds taken when a preempted
background job takes 5 seconds or more to return.

#### Scenario: Job slow to yield

- **WHEN** a preempted job returns 5 seconds or more after the transcode started
- **THEN** the server logs `background job was slow to yield`
