## ADDED Requirements

### Requirement: Every play carries one resolved Player Spec

Core SHALL return a non-null `playerSpec` on every `playbackInfo` response, resolved from the
owning plugin's spec, the Library and Profile layers, host bounds, managed-Profile policy and the
client's declared rendering capabilities, with host guarantees applied last.

#### Scenario: No plugin spec

- **WHEN** a Media's plugin declares no Player Spec
- **THEN** `playerSpec` is the host preset for the stream's shape: `video` when the stream has
  video, otherwise `audio-track`

#### Scenario: Resolver error

- **WHEN** any resolution step before the host guarantees fails
- **THEN** the play still succeeds and `playerSpec` is the stream-shape preset with bounds, policy
  and guarantees applied

### Requirement: Only trusted plugins shape the player

Core SHALL ignore the Player Specs of a plugin whose trust state is not Bundled or Trusted.

#### Scenario: Revoked plugin

- **WHEN** the owning plugin is Revoked
- **THEN** its plays resolve to the stream-shape preset and a diagnostic names the reason

### Requirement: Declared specs fail closed

Core SHALL reject a declared Player Spec of a supported `schemaVersion` that has an unknown field,
an unknown value, an out-of-bounds value or a contradictory control and option, and SHALL ignore a
spec with a newer `schemaVersion` with a warning.

#### Scenario: Newer schema

- **WHEN** a spec declares a `schemaVersion` newer than core supports
- **THEN** the spec is ignored, its plays get the preset and the diagnostic says it needs a newer
  Beamfall

### Requirement: Per-spec required capabilities refuse only that spec's plays

Core SHALL refuse a play whose resolved plugin spec requires a rendering capability the client did
not declare, naming the missing capabilities, without affecting other specs or browse surfaces.

#### Scenario: Missing required capability

- **WHEN** a client lacking `playerspec-option-key-tempo` plays an item whose spec requires it
- **THEN** `playerSpec.refusal` names the missing capability and the plugin's catalogue still lists
