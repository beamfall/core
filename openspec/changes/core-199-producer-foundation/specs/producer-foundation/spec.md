## ADDED Requirements

### Requirement: Staged metadata is capability-scoped and path-free

Core SHALL bind every staged input and artifact to one schema version, plugin, action, producer job,
declared name, canonical media type, exact positive byte length, lower-case SHA-256 content digest,
creation time, expiry, and bearer-capability fingerprint. Durable metadata SHALL contain no usable
bearer, host path, URL, credential, Library identifier, byte payload, or executable instruction.
All fields and collections SHALL have fixed host ceilings.

#### Scenario: A bearer token is presented for another job

- **WHEN** a worker presents a valid capability whose fingerprint belongs to a different plugin,
  action, job, object name, kind, or expired staged object
- **THEN** Core rejects access without disclosing whether the other object exists

#### Scenario: Metadata tries to carry a path

- **WHEN** staged metadata contains an absolute path, separator, traversal component, URL-shaped
  locator or control character in a display filename or declared name
- **THEN** validation rejects the whole record without returning a partial value or bearer token

### Requirement: Input and publication authorities remain separate

An input capability MAY be read repeatedly only by its same live bound job until expiry or
cancellation. Artifact and publication-sink authorities are single-publication authorities. The
destination publication bearer SHALL remain server-side. A worker MAY receive a separate write-only
artifact-staging capability, but SHALL NOT receive or echo the destination bearer.

#### Scenario: Resumed job reads its input again

- **WHEN** an authorized unexpired job resumes from a checkpoint
- **THEN** its same bound input capability may be read again
- **AND** no publication authority follows from that input capability

### Requirement: Worker results are bound without publication authority

A worker result SHALL bind a non-secret job identifier, staging-object identifier,
publication-intent SHA-256 and Core-issued binding SHA-256. The binding SHALL commit the plugin,
action, job, ordered input metadata, generation plan, provider/runtime revision, resource budget,
causation, destination intent, and every capability expiry. These values grant no publication.

#### Scenario: Worker result is moved to another destination

- **WHEN** a result from one job or destination is returned with another job's identifier,
  publication-intent digest or binding digest
- **THEN** Core rejects it before artifact verification or publication

### Requirement: Publication intent digests are canonical

Core SHALL derive the publication-intent SHA-256 from the validated schema, job, artifact and stable
commit key. Callers SHALL NOT supply an alternate intent encoding or digest.

#### Scenario: Caller substitutes another intent digest

- **WHEN** invocation construction receives a publication intent owned by another job or an invalid intent
- **THEN** Core rejects it before issuing the worker binding

### Requirement: Producer jobs are durable and bounded

A producer job SHALL identify its schema, plugin, action, plugin-owned kind, causation fingerprint,
ordered input identifiers, publication-sink fingerprint, invocation binding, state, resource budget,
and creation/expiry times. CPU, memory, scratch disk, wall time, GPU posture and all collections
SHALL have fixed ceilings. A job grants no network, shell, credential, device, model, or filesystem authority.

#### Scenario: Resource request exceeds a ceiling

- **WHEN** a job asks for zero or excessive CPU, memory, scratch disk, wall time, or an unknown GPU posture
- **THEN** validation rejects it before it can acquire a worker or staged object

### Requirement: Checkpoints are invocation-bound sensitive data

A checkpoint SHALL carry a supported schema, positive producer format version, bound JobID, exact
invocation-binding digest, and bounded opaque bytes. Core SHALL never log it or expose it through
status/errors. It SHALL share the source's retention, at-rest encryption and backup-exclusion plane.
A checkpoint copied to another invocation SHALL fail validation.

#### Scenario: Interrupted work checkpoints

- **WHEN** a running producer atomically records a valid checkpoint and yields
- **THEN** reconciliation may return that job to queued state with the exact checkpoint
- **AND** cannot reinterpret, enlarge, or move it to another invocation

### Requirement: Job lifecycle transitions fail closed

Jobs SHALL use only `queued`, `running`, `yielded`, `completed`, `failed`, `cancelled`, and `expired`.
Only declared forward transitions SHALL succeed. Terminal jobs SHALL never become runnable. A
running job without a live lease may resume from its last committed checkpoint only while its
authority, binding, inputs and expiry remain valid.

#### Scenario: Crash leaves a running job

- **WHEN** reconciliation observes a running job without a live lease
- **THEN** it may yield the job with its last atomically committed checkpoint if every bound value remains valid
- **AND** otherwise moves the job terminal and schedules only uncommitted staged data for cleanup

### Requirement: Input and artifact lifecycles differ

Staged objects SHALL use only `available`, `consumed`, `expired`, and `cancelled`. An input remains
`available` for repeat reads by its live bound job and never becomes `consumed`; terminal cleanup
moves it to `expired` or `cancelled`. Only an artifact may move from `available` to `consumed`, after
the sink confirms its stable commit key. Terminal objects SHALL never be revived.

#### Scenario: Completed artifact is replayed

- **WHEN** new publication is requested for an artifact already consumed by successful publication
- **THEN** Core rejects the new commit and does not create another visible output

### Requirement: Publication identity binds immutable content

A stable commit key SHALL bind protocol version, plugin, action, job, artifact identifier, content
digest, byte length, media type and destination fingerprint. Before a new commit Core SHALL require
an available, unexpired artifact and running job, validate both domain-separated bearers, and record
an intent audit. The success path SHALL stream the artifact once into private sink staging.

#### Scenario: Artifact bytes differ

- **WHEN** the staged stream is shorter, longer, or has a different SHA-256 digest than its metadata
- **THEN** the sink discards its private stage, Core rejects publication, and no commit key or visible output exists

### Requirement: Authorization is fenced at atomic publication

Core SHALL pass a current authorization fence and bounded streaming verifier to the atomic sink.
The sink SHALL verify exact size/digest and consume the fence at the same linearization point that
makes the commit key and output visible. Failed authorization, verification, intent audit or
precommit sink work SHALL expose no partial publication and SHALL NOT consume the artifact.

#### Scenario: Grant is revoked during generation or commit

- **WHEN** authority is revoked after generation or verification begins but before the atomic commit
- **THEN** the sink refuses the stale fence at its commit linearization point
- **AND** no visible output or commit key is created

### Requirement: Lost publication responses reconcile idempotently

The sink SHALL support status lookup by commit key. Current authority and structural ownership SHALL
gate lookup. An existing commit SHALL always return the same receipt, including after the local job
or artifact completes, is consumed, or expires. Core SHALL audit distinct `intent`, `committed`,
`failed`, and `reconciled` outcomes and SHALL never publish an existing key twice.

#### Scenario: Sink commits but the response is lost

- **WHEN** the sink durably commits but Core does not receive success
- **THEN** retry returns the existing receipt, records reconciliation, persists local consumed state,
  and never creates a second output

### Requirement: Quota reservations are multidimensional and fenced

Core SHALL reserve bytes, staged-object count, active-job count and per-job object count before
accepting staged bytes. It SHALL retain configured free-space headroom. Reservation commit and
release SHALL be idempotent, revision-fenced, capability-scoped and namespaced to one plugin/job.
Aggregate server policy MAY impose lower limits than the fixed record ceilings.

#### Scenario: Stale cleanup releases a newer reservation

- **WHEN** cleanup presents an old revision or another capability for a reservation
- **THEN** Core rejects it without changing quota state

### Requirement: Cleanup never removes committed output

Core SHALL idempotently reconcile orphan partials and expired uncommitted objects, checkpoints and
reservations after interruption. It SHALL release quota only through the fenced reservation. A
committed publication is not regenerable staging/cache and SHALL NOT be deleted through this
lifecycle, including when local publication state is repaired from sink status.

#### Scenario: Crash occurs before publication commit

- **WHEN** a crash leaves an uncommitted artifact or partial whose job is terminal or expired
- **THEN** reconciliation may remove staged data and release its reservation idempotently
- **AND** does not remove output the atomic sink reports as committed

### Requirement: Worker confinement remains mandatory

The foundation SHALL grant no network, shell, host credential, unrestricted filesystem, device, or
model access. A future worker adapter SHALL provide only admitted read capabilities, a private
bounded work root, digest-pinned read-only resources, and one staged-artifact sink under platform
CPU, memory, GPU, scratch-disk and wall-clock governance.

#### Scenario: No worker adapter is configured

- **WHEN** Core has no confined worker adapter and publication implementation
- **THEN** producer execution stays unavailable rather than falling back to an in-process parser,
  host path, broad Integration Host mutation seam, or direct network access

### Requirement: Capabilities have entropy and domain separation

Every bearer SHALL contain at least 256 CSPRNG bits. A durable fingerprint SHALL hash a closed
protocol/domain prefix and exact token, and comparisons SHALL be constant-time. Input, artifact,
sink and quota-reservation capabilities SHALL use distinct domains so authority from one kind
cannot substitute for another.

#### Scenario: Artifact token is substituted as a sink token

- **WHEN** an otherwise valid artifact bearer is presented to a publication-sink check
- **THEN** domain-separated verification returns the same denial as an unknown token
