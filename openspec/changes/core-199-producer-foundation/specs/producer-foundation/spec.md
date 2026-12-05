## ADDED Requirements

### Requirement: Staged objects are capability-scoped and path-free

Core SHALL represent every staged producer input and generated artifact with versioned metadata
bound to one plugin, action, producer job, declared object name, canonical media type, exact positive
byte length, lower-case SHA-256 content digest, creation time, expiry, and SHA-256 fingerprint of an
opaque bearer capability. Durable metadata SHALL NOT contain a usable bearer capability, host path,
URL, credential, Library identifier, byte payload, or executable instruction. All strings and
collections SHALL have fixed host ceilings.

Input capabilities MAY be read repeatedly only by their same live bound job until expiry or
cancellation so resumable work does not copy sources into checkpoints. Generated artifact and
publication-sink capabilities are single-publication authorities: their stable commit key may
resolve an already committed result but can never create a second visible output.

The destination publication bearer SHALL remain server-side and SHALL NOT be sent to or echoed by
an untrusted worker. A worker MAY receive a separate write-only artifact-staging capability. Its
result SHALL bind a non-secret job identifier, staging-object identifier, publication-intent
SHA-256 and Core-issued binding SHA-256; none of those values grants publication. The binding SHALL
commit the plugin, action, job, ordered input metadata, generation plan, provider/runtime revision,
destination intent, and every capability expiry.

#### Scenario: A bearer token is presented for another job

- **WHEN** a worker presents a valid capability whose fingerprint belongs to a different plugin,
  action, job, object name, kind, or expired staged object
- **THEN** Core rejects access without disclosing whether the other object exists

#### Scenario: Worker result is moved to another destination

- **WHEN** a worker result from one job or destination is returned with another job's identifier,
  publication-intent digest or binding digest
- **THEN** Core rejects the result before artifact verification or publication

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

Checkpoints SHALL be treated as source-sensitive data: never logged or returned through status or
error surfaces, retained no longer than the bound source/job, encrypted under the same at-rest plane
where durable source material is encrypted, and excluded from backups that exclude staged source.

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
An input remains `available` for repeat reads by only its live bound job and never transitions to
`consumed`; terminal job cleanup moves it to `expired` or `cancelled`. Only artifacts may transition
from `available` to `consumed`, after the sink confirms the stable commit key.

#### Scenario: Crash leaves a running job

- **WHEN** reconciliation observes a running job without a live lease
- **THEN** it may yield the job with its last atomically committed checkpoint if the job and inputs
  remain authorized and unexpired
- **AND** otherwise moves the job to a terminal state and schedules only uncommitted staged data for cleanup

#### Scenario: Completed artifact is replayed

- **WHEN** publication is requested for an artifact already consumed by a successful publication
- **THEN** Core rejects the replay and does not call the atomic sink

### Requirement: Publication rechecks authority and verifies bytes

Core SHALL publish through narrow consumer-owned seams. A stable idempotency key SHALL bind the
plugin, action, job, artifact identifier, immutable content digest, size, media type, destination
fingerprint and protocol version. Before publication Core SHALL verify that the artifact is available
and unexpired. It SHALL record an intent audit, then pass a current authorization revision/fence and
a bounded streaming verifier to an atomic sink. The sink SHALL privately stage at most the declared
maximum, require the exact byte length and SHA-256 digest, and validate and consume the fence at the
same linearization point that makes the idempotency key visible. The success path SHALL read the
artifact once; multi-gigabyte output is not reread merely to hash it. A failed
authorization, verification, intent audit, or precommit sink call SHALL expose no partial
publication and SHALL NOT mark the artifact consumed.

The sink SHALL provide status lookup by commit key. A retry after a lost/failed response SHALL query
that status: an existing commit returns the same receipt and is never published twice. Core SHALL
record distinct `intent`, `committed`, and `failed`/`reconciliation-required` audit outcomes. If a
commit succeeds but the committed audit or caller response fails, reconciliation uses sink status
to persist the receipt and consume the artifact; it does not repeat publication. Current authority
and structural ownership are still required for status lookup, but a known committed result remains
reconcilable after the local job/object expires or is marked completed/consumed.

#### Scenario: Grant is revoked after generation

- **WHEN** generation completes but the operator revokes the plugin's publication authority before
  publication
- **THEN** the fresh authorization check rejects publication even though the artifact capability remains valid

#### Scenario: Grant is revoked during verification

- **WHEN** authority is revoked after artifact verification begins but before the atomic sink commit
- **THEN** the sink refuses the stale authorization fence at its commit linearization point
- **AND** no visible output or commit key is created

#### Scenario: Artifact bytes differ

- **WHEN** the staged artifact stream is shorter, longer, or has a different SHA-256 digest than its
  authenticated metadata
- **THEN** the sink discards its private stage, Core rejects publication, and no commit key or
  visible output is created

#### Scenario: Sink commits but the response is lost

- **WHEN** the sink durably commits a publication but Core does not receive the success response
- **THEN** retry looks up the same stable commit key, returns the existing receipt, records the
  reconciled committed outcome, and never creates a second visible output

### Requirement: Cleanup is quota-aware and never removes committed output

Core SHALL reserve byte, staged-object-count, active-job-count and per-job-object quotas before
accepting input or artifact bytes, retain configured free-space headroom, release reservations on
terminal cleanup, and reconcile orphaned partials and expired uncommitted objects after interruption.
Reservation commit and release SHALL be idempotent, fenced to their plugin/job/lease revision and
namespaced by plugin and producer job. Cleanup SHALL be idempotent. It SHALL NOT treat a committed
publication as regenerable cache or delete it through this lifecycle.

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

### Requirement: Capabilities have cryptographic entropy and domain separation

Every bearer capability SHALL contain at least 256 bits generated by a cryptographically secure
random source. Durable fingerprints SHALL hash a closed protocol/domain prefix and the exact token,
and comparisons SHALL be constant-time. Input, artifact, sink and quota-reservation capabilities
SHALL use distinct domains or types so a valid token from one authority cannot be substituted for
another.

#### Scenario: Artifact token is substituted as a sink token

- **WHEN** an otherwise valid artifact bearer is presented to a publication-sink check
- **THEN** domain-separated verification rejects it with the same denial returned for an unknown token

