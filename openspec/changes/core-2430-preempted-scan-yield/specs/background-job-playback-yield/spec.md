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

A scan stopped by cancellation SHALL write the local-artwork releases of the Media whose
completion it committed, and its container artwork releases, on a context that outlives the
cancellation for at most 3 seconds. The bound covers these store and local-cache writes. Releases
of Media whose completion is still pending SHALL be left to the resumed scan, which walks those
files again. A write the bound cuts off SHALL NOT be logged as a failure.

#### Scenario: Preempted scan with pending artwork releases

- **WHEN** a scan is preempted after completing Media whose local artwork was removed
- **THEN** those releases are written and no `context canceled` warning is logged
- **AND** no release is written for a Media whose completion is still pending

#### Scenario: Slow artwork store

- **WHEN** the artwork store blocks during the flush of a stopped scan
- **THEN** the scan returns within the 3 second bound and logs no warning for the cut-off write

### Requirement: A stopping scan does not read the share for artwork

A stopping scan's artwork flush SHALL NOT refresh embedded posters or import container sidecars,
since that share I/O cannot be cancelled once started. Those decisions, and any write the 3 second
bound cuts off, are dropped rather than carried, and only the next fresh full scan makes them again.

#### Scenario: Container sidecar pending at preemption

- **WHEN** a scan is preempted with a container sidecar import pending
- **THEN** the import does not run and the share is not read

### Requirement: Slow yields are logged

The server SHALL log one Warn line naming the job id, kind and seconds taken when a preempted
background job takes 5 seconds or more to return.

#### Scenario: Job slow to yield

- **WHEN** a preempted job returns 5 seconds or more after the transcode started
- **THEN** the server logs `background job was slow to yield`
