# Keep test channels across development upgrades

## Why

CORE-4769. The shared test server currently needs a private source patch on every upgrade. A new build can leave the existing guide visible but unable to tune.

## What Changes

- Give development builds a reproducible Live TV fixture with the same three clock-based stations, owner library and private playout socket.
- Keep the provider, external addresses and helper out of standard and App Store binaries.
- Exercise a rebuild with existing state, a fresh development catalog and a removed library.

## Impact

This uses the existing live-source seam (ADR-0244), guide scheduler and access controls. No new wire types, schema migration or release service.
