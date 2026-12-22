# Require approval for new LAN Viewers by default

CORE-4938

## Why

Sharing a local network with a server does not establish permission to use the owner Profile.

## What changes

Default LAN Viewer auto-join to off on fresh installs and upgrades without a saved choice.
Keep explicit settings, enrolled devices, one-time pairing codes and remote enrollment rules intact.
