## Why
CORE-4563 and CORE-4564 cover playlist continuity, accessible controls and missing queue context on direct audio links.

## What Changes
Keep the open list steady across advances, distinguish the two queue controls, improve target sizes and reuse the container track order when a direct link has no queue.

## Impact
Web audio player only. Explicit playback contexts retain precedence. No wire changes.
