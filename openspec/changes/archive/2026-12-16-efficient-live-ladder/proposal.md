## Why

CORE-4580. Under a streaming ceiling, capable hardware and clients can lose a full resolution tier because the HD ladder only budgets H.264.

## What Changes

Add bounded 720p and 1080p alternatives for declared and verified HEVC or AV1, preserving existing variants. Carry the selected alternatives through the signed playback grant. Keep the Console codec restriction and active session policy snapshot.

## Impact

Live HLS playback planning, session launch and private grant serialization. Legacy grants retain their ladder. The additive streamToken fields require updated Core wire artifacts and consumer pins. No storage migration.
