## ADDED Requirements

### Requirement: Staged objects are capability-scoped and path-free

Core SHALL represent every staged producer input and generated artifact with versioned metadata
bound to one plugin, action, producer job, declared object name, canonical media type, exact positive
byte length, lower-case SHA-256 content digest, creation time, expiry, and SHA-256 fingerprint of an
opaque bearer capability. Durable metadata SHALL NOT contain a usable bearer capability, host path,
URL, credential, Library identifier, byte payload, or executable instruction. All strings and
collections SHALL have fixed host ceilings.

#### Scenario: A bearer token is presented for another job

- **WHEN** a worker presents a valid capability whose fingerprint belongs to a different plugin,
  action, job, object name, kind, or expired staged object
- **THEN** Core rejects access without disclosing whether the other object exists

#### Scenario: Metadata tries to carry a path

- **WHEN** staged metadata contains an absolute path, separator, traversal component, URL-shaped
  locator or control character in a display filename or declared name
- **THEN** validation rejects the whole record without returning a partial value or bearer token

### Requirement: Producer jobs and checkpoints are durable and bounded

A producer job record SHALL identify its schema version, plugin, action, plugin-owned job kind,
opaque causation fingerprint, input object identifiers, publication-sink fingerprint, state,
resource ceiling, creation/expiry timestamps, and optional versioned opaque checkpoint. Checkpoint
bytes and every resource dimension SHALL be bounded by fixed host ceilings. The job SHALL never
grant network, shell, credential, device, model, or filesystem authority.

#### Scenario: Interrupted work checkpoints

- **WHEN** a running producer yields after atomically recording a valid checkpoint
- **THEN** reconciliation may return the job to queued state with that exact checkpoint
- **AND** cannot reinterpret, enlarge, or move the checkpoint to another job

#### Scenario: Resource request exceeds a ceiling

- **WHEN** a job asks for zero or excessive CPU, memory, scratch disk, wall time, or an unknown GPU
  posture
- **THEN** validation rejects the job before it can acquire a worker or staged object

### Requirement: Lifecycle transitions fail closed

Staged objects SHALL use the closed states `available`, `consumed`, `expired`, and `cancelled`.
Producer jobs SHALL use the closed states `queued`, `running`, `yielded`, `completed`, `failed`,
`cancelled`, and `expired`. Only explicitly allowed forward transitions SHALL succeed. Terminal
states SHALL never return to a runnable state, and a consumed artifact SHALL never be republished.

#### Scenario: Crash leaves a running job

- **WHEN** reconciliation observes a running job without a live lease
- **THEN** it may yield the job with its last atomically committed checkpoint if the job and inputs
  remain authorized and unexpired
- **AND** otherwise moves the job to a terminal state and schedules only uncommitted staged data for cleanup

#### Scenario: Completed artifact is replayed

- **WHEN** publication is requested for an artifact already consumed by a successful publication
- **THEN** Core rejects the replay and does not call the atomic sink

### Requirement: Publication rechecks authority and verifies bytes

Core SHALL publish through narrow consumer-owned seams. Immediately before publication it SHALL
recheck current plugin/action/destination authority, verify that the artifact is available and
unexpired, stream no more than its declared maximum, and require the exact declared byte length and
SHA-256 digest. It SHALL write an audit record before calling an atomic publication sink. A failed
authorization, verification, audit, or sink call SHALL expose no partial publication and SHALL NOT
mark the artifact consumed.

#### Scenario: Grant is revoked after generation

- **WHEN** generation completes but the operator revokes the plugin's publication authority before
  publication
- **THEN** the fresh authorization check rejects publication even though the artifact capability remains valid

#### Scenario: Artifact bytes differ

- **WHEN** the staged artifact stream is shorter, longer, or has a different SHA-256 digest than its
  authenticated metadata
- **THEN** Core closes the stream, rejects publication, and does not call the atomic sink

### Requirement: Cleanup is quota-aware and never removes committed output

Core SHALL reserve staged byte quotas before accepting input or artifact bytes, retain configured
free-space headroom, release reservations on terminal cleanup, and reconcile orphaned partials and
expired uncommitted objects after interruption. Cleanup SHALL be idempotent and namespaced by plugin
and producer job. It SHALL NOT treat a committed publication as regenerable cache or delete it
through this lifecycle.

#### Scenario: Crash occurs before publication commit

- **WHEN** a crash leaves an uncommitted artifact or partial staging object whose job is terminal or expired
- **THEN** reconciliation may remove the staged data and release its reservation idempotently
- **AND** does not remove any artifact the atomic sink reports as committed

### Requirement: Worker confinement remains mandatory

The foundation SHALL grant no network, shell, host credential, unrestricted filesystem, device, or
model access. A future worker adapter SHALL supply only admitted read capabilities, a private bounded
work root, digest-pinned read-only resources, and a single staged-artifact sink under platform CPU,
memory, GPU, scratch-disk and wall-clock governance.

#### Scenario: No worker adapter is configured

- **WHEN** a producer declaration exists but Core has no confined worker adapter and publication implementation
- **THEN** producer execution remains unavailable rather than falling back to an in-process parser,
  host path, broad Integration Host mutation seam, or direct network access

