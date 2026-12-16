# wasm-actions Specification

## Purpose

The WASM host serializes calls that share plugin state so concurrent guests cannot overwrite each other’s updates. Independent plugins can still run in parallel.

## Requirements

### Requirement: Stateful action ordering
A WASM host SHALL admit at most one invocation across all operations at a time for each plugin declaring state access. Top-level calls waiting for a busy plugin SHALL respect cancellation and the existing invocation timeout without occupying a global execution slot.

#### Scenario: Two guest instances share plugin state
- **WHEN** a second invocation arrives while the same stateful plugin is handling an action
- **THEN** its guest starts only after the first action has returned or failed

#### Scenario: Independent plugin
- **WHEN** another plugin submits an action and a global execution slot is available
- **THEN** the other plugin can execute without waiting for the busy plugin

#### Scenario: Cancellation
- **WHEN** the caller cancels while waiting
- **THEN** the waiting action exits without executing or blocking future actions

#### Scenario: Shared state outside actions
- **WHEN** a query, event or extension can access the same state as an action
- **THEN** the host serializes those operations for that plugin and permits nested calls to other plugins within the parent slot
