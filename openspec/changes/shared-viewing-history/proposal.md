## Why
CORE-4726. Choosing a different stream for the same title should preserve the Viewer Profile's details and resume point.

## What Changes
- Reuse the regular detail view and watch history for an authorized matching local content ID in a compatible library. Never match by title.
- Expose additional authorized catalog metadata and timeline through the preview owner. Bind peer-only progress to the active playback grant.
- Keep unrelated copies, Profiles and inaccessible libraries separate.

## Impact
Preview Circle Viewer, owner and guest adapters. No changes to production schemas or migration.
- CORE-4726 also compares server-specific stream facts through a read-only owner projection.
- Support explicit cross-server selection for every compatible plugin, preserving container context and playback policy.
- CORE-4726. Compute automatic groups from the authorized directory and preserve manual groups.
- CORE-4726. Let the Profile customize a derived group and restore automatic matching.
