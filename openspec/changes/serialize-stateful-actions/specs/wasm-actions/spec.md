## ADDED Requirements

### Requirement: Stateful action ordering
A WASM host SHALL admit at most one surface or direct action at a time for each plugin declaring state access. Waiting SHALL respect cancellation and the existing invocation timeout without occupying a global execution slot.

#### Scenario: Two guest instances share plugin state
- **WHEN** a second action arrives while the same stateful plugin is handling an action
- **THEN** its guest starts only after the first action has returned or failed

#### Scenario: Independent plugin
- **WHEN** another plugin submits an action and a global execution slot is available
- **THEN** the other plugin can execute without waiting for the busy plugin

#### Scenario: Cancellation
- **WHEN** the caller cancels while waiting
- **THEN** the waiting action exits without executing or blocking future actions
