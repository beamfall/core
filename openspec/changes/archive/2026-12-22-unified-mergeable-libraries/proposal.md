## Why
CORE-4726. Music, Film/TV and Audiobooks should have one viewer implementation each regardless of which authorized server holds a copy. A linked library currently loses actions, personal state and playback continuity.

## What Changes
Share plugin presentation, browse controls, queue, personal actions and copy selection across local, linked and merged libraries. Keep authorization and media transport with the selected owner. Preserve current merge eligibility for other plugins.

## Impact
Core web viewer and the preview Circle bridge. Limit each peer read to an authorized library and each playback request to one playable copy. No grant expansion or remote owner account mutation.
