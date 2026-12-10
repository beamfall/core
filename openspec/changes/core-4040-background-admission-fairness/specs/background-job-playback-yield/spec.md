## ADDED Requirements

### Requirement: Background admission is fair across waiting jobs

Governed background jobs SHALL be admitted in the order they were first refused. A job that releases
a background slot SHALL NOT take it again while an older job is waiting for it. A waiting job not
seen again within two minutes SHALL stop counting as waiting. When a background slot frees up while
jobs wait for it, the server SHALL retry those jobs promptly rather than at its next periodic poll;
a job refused only for a spent budget or another job's turn SHALL retry within seconds.

#### Scenario: Incumbent yields at a batch boundary

- **WHEN** a sweep holding the only background slot yields between batches while another job has
  been refused that slot
- **THEN** the waiting job is admitted next and the sweep is refused until its own turn

#### Scenario: Admission after playback ends

- **WHEN** jobs were refused while a live transcode was active and the transcode ends
- **THEN** the job refused first is admitted on its next attempt

### Requirement: Long sweep holds are reaped

A sweep lease held longer than the configured bound (one hour by default) SHALL be cancelled when
another job is waiting for background admission. The sweep SHALL yield with its checkpoint, and its
later release SHALL NOT free a second slot. Generation, conversion and scan leases SHALL NOT be
reaped.

#### Scenario: Sweep held past the bound

- **WHEN** a sweep has held its slot longer than the bound and another job is refused admission
- **THEN** the sweep's context is cancelled with a hold-expired cause and the waiting job is admitted

### Requirement: Yields are not attempts

A job yield SHALL be counted separately from attempts. Reported attempts SHALL exclude yields. A
yield caused by refused admission or preemption SHALL record why the job waits (playback, scan or
background) and the time its current wait started. A job preempted after it was admitted SHALL
start a new wait. A plain yield, an outcome or resuming after a restart SHALL clear the wait.

#### Scenario: Job refused admission repeatedly

- **WHEN** a job is refused admission 298 times while playback continues
- **THEN** it reports zero attempts, 298 yields, a playback wait reason and the time of its first
  refusal

### Requirement: Admission state is observable

The operations governor view SHALL list held leases (job, kind, since) and waiting jobs (job,
reason, since), oldest first. Refused admission SHALL be logged at most once per job every ten
minutes unless the reason changes. Console SHALL describe a waiting job by its wait reason and
waiting time rather than as running.

#### Scenario: Owner opens Console during playback

- **WHEN** a background job is waiting because playback is active
- **THEN** its row reads "Waiting: paused for playback since" followed by the time it started waiting
