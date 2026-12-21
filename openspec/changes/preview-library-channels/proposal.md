## Why

CORE-4968 needs a working Beamfall trial against existing libraries before enabling a permanent host integration.

## What Changes

Provide a development-only web route using the Virtual Channels provider compiled locally for the browser. Use authenticated source reads and Beamfall playback. Keep previews transient and suppress engagement reports. Persist no channel configuration or media. No shared server change.

Extend CORE-4968 to manage repeating channels through existing authenticated channel mutations and show a multi-row programme grid. Only explicit saves persist a definition. The preview keeps programme data and playback transient.

CORE-4968 also makes scheduled video selection respect profile progress, with a per-container option for independent viewing.
CORE-4968 also applies local plugin recommendations when the profile has no explicit choice.
