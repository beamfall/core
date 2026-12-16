## Why

CORE-4585. Two concurrent WASM guest instances can read the same plugin state and both create a record that should be unique. A guest-local mutex cannot coordinate separate instances.

## What Changes

Serialize stateful surface and direct actions per plugin on a single host. Use the existing invocation deadline while waiting, before taking a global execution slot. Preserve concurrency for other plugins and nested extension calls.

## Impact

No wire or store changes. A slow action can delay another action for the same plugin. This does not make unrelated queries, other operations or separate servers transactional.
