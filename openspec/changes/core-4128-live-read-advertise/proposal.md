# CORE-4128: advertise `live-read-v1` and project visible live Libraries

## Why

CORE-3775 landed the production Live Source tune path: playback resolves a visible Live Source
through Core and serves it from the shared live HLS session at `/api/media/live/<token>/`, and
`TestLiveReadV1EndToEndProxiesOrigin` proves the client never sees the provider, locator or origin.
Core still omits `live-read-v1` from `/health.features`, so store clients cannot open the generic
Live TV surface. The CORE-243 policy also requires a provider-neutral way to discover an authorized
live Library: the existing `libraries` read carries `pluginID`, and store clients filter
acquisition-adjacent plugins by it, so they cannot use it to find live Libraries without weakening
that filter.

## What changes

- `/health.features` lists `live-read-v1` only when the running composition wired the live surface:
  at least one live-source provider, the live tuner behind playback, the live HLS route, and FFmpeg
  resolving on PATH. An App Store build (no live provider) and any partial composition omit it.
- A new authenticated Graph read, `liveLibraries`, lists the Libraries the caller may use for the
  generic surface. Each entry carries only the Library ID and title. A Library is listed only when
  all of these hold:
  - the session's Library filter shows it (restricted and reveal state, Profile grants, sealing);
  - it is bound to an active, unsuppressed bundle that declares the live-source feature, and the
    server has a provider for that bundle in the tune path;
  - its lineup has at least one Live Source the session's certification ceiling does not hide;
  - for an App Store-distribution session or build, the bound plugin's store sensitivity is empty
    or `acquisition-adjacent`, the one category the CORE-243 policy admits to this surface. Any
    other or unknown sensitivity removes the Library.
  When the live surface is not wired, the read returns an empty list.
- The live store-policy gate checks for the production composition that is actually used: the
  live tuner, the live HLS route and the feature wiring. It no longer looks for the unused
  passthrough registrar, and it requires the new feature and projection tests.
- The wire contract moves to `client-core-wire` 3.27.0 to add `liveLibraries`.

## Scope

The change covers Core only. Clients still consume the feature behind their own tickets (CORE-3782
Android, plus the Apple tickets). The existing `libraries` read, the manifest, plugin surfaces and
every client-side provider filter stay as they are. No Premium entitlement, account, cloud or relay
is involved, and no migration is added. The `plugin-livetv` bundle stays acquisition-adjacent and
outside the App Store dependency closure.
