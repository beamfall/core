## Why
CORE-4725 lets administrators retire forgotten devices after 30, 90 or 180 days without affecting active playback.
## What Changes
Add an optional consoleConfig setting on Devices. Enforce it on Core during authentication and a periodic sweep. No migration or changes to existing session lifetimes.
