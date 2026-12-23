## Why

CORE-4723 found mixed folders importing streams outside a library's declared classes. CORE-1150 found that the local audio parser and metadata mapper shipped by the Podcasts bundle are disconnected.

## What Changes

Use verified stream facts before parsing, grouping and importing files. Leave prior rows intact when skipping a path. Register the local parser and metadata mapper through existing bundle hooks. Preserve the existing job ownership contract in CORE-4722.

## Impact

Core scanner and server composition. No schema change or destructive cleanup.
