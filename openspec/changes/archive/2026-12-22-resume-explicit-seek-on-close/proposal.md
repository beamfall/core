## Why
CORE-4726. Closing during a deliberate seek can lose the selected resume point across library sources.

## What Changes
Preserve a committed viewer seek when closing before decoding catches up. Keep ordinary progress, completion, profile isolation and automatic recovery rules intact.

## Impact
Web playback controls and progress reporting for local, linked and merged libraries. No protocol or storage changes.
