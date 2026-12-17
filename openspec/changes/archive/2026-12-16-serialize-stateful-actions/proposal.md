## Why

CORE-4585. Two concurrent WASM guest instances can read the same plugin state and both create a record that should be unique. A guest-local mutex cannot coordinate separate instances.

## What Changes

Serialize operations per state-capable plugin on a single host. Queries, events and extension calls can also mutate state. Respect the existing invocation deadline, release global slots while waiting for a busy plugin and allow nested calls to use their parent slot.

## Impact

No wire or store changes. A slow operation can delay other calls for the same plugin. Separate hosts still require store-level coordination.
