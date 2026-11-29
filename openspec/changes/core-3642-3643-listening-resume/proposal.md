# Directional skips and smart resume

## Why

CORE-3642 adds a short rewind after pausing spoken audio so listeners can recover context.
CORE-3643 lets listeners configure backward and forward skips independently.

## What Changes

- Publish the profile preference keys, default and legacy resolution, and smart-rewind rule.
- Apply the preferences in the web settings, playback transport, keyboard and Media Session.
- Preserve the existing profile and collection skip choices for upgraded profiles.
