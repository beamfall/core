# Permit store-safe normalized Live TV playback

Ticket: CORE-243 (`queue:core:main`).

## Why

The feature ledger currently says that Live TV applies to Apple and Android platforms without
distinguishing their store distributions. At the same time, the Live TV provider bundle is
correctly marked acquisition-adjacent and store clients correctly suppress plugin-owned surfaces.
Treating platform availability as provider-bundle admission creates a false contradiction and
invites either an accidental store-policy regression or an unnecessary loss of lawful Free TV.

## What changes

- Amend the implementation-facing ADR-0050/ADR-0244 policy for the owner's 2026-12-06 decision.
- Permit a host-owned store surface to consume only an already-configured, Core-normalized live
  lineup and schedule plus authenticated, server-proxied playback.
- Keep provider discovery, setup, credentials, playlists, source locators/URLs, acquisition copy,
  provider code and plugin-owned layouts structurally absent from App Store and Google Play clients.
- Define the generic `live-read-v1` server feature. It is a Core contract, never a plugin ID, and
  clients fail closed when it is absent or malformed.
- Require the lawful Free TV path to work without a Premium entitlement or cloud request.
- Record distribution channels separately from platforms in the feature ledger and add drift gates
  spanning the ledger, provider-bundle sensitivity, Core build constraints and client filtering.

## Non-goals

- No client filter is weakened and no provider bundle is admitted to a store binary.
- No provider/source setup UI, plugin layout, locator, source URL or credential reaches a store app.
- No client implementation is included; Apple and Android host-surface work remains separately
  reviewable after this contract lands.
- No DVR, provider discovery or cloud relay behavior is added.
