# Add the optional Live TV provider foundation

## Ticket

CORE-239

## Why

Core already has a generic live-source seam, but no executable build composes the first-party Live
TV provider. The plugin's M3U/XMLTV implementation therefore cannot be instantiated, and putting
its endpoint/header configuration in ordinary plugin config would expose credentials.

## What changes

- Compile the acquisition-adjacent Live TV bundle and hook into direct distributions only. The App
  Store build keeps the module, bundle, hooks and surfaces outside its dependency closure.
- Add a generic opaque-secret live-source builder seam. Core derives one fixed secret-store ref per
  Library, reads the opaque configuration at provider construction, and passes only bytes plus the
  existing SSRF-gated document fetcher to the executable-owned plugin hook.
- The executable hook alone knows the M3U/XMLTV configuration schema and constructs the plugin
  provider. Core remains domain-agnostic and entitlement-free.
- Add a synthetic end-to-end fixture proving an authorized configuration produces a lineup and
  Schedule Slots through the real provider and Core adapter.

## What does not change

- No channel catalogue, provider endpoint, credential, entitlement, LAN exception or DRM behavior
  is bundled.
- This slice has no owner mutation/UI. CORE-239's later slice will write the opaque secret through
  an owner-only API after connection validation.
- The plugin stays optional/lightweight: builds excluded by distribution policy do not compile or
  register it.

## Dependency

Core needs a tagged plugin-livetv release containing its current M3U/XMLTV provider. The draft may
use the reviewed exact commit while that release is prepared, but it must not merge with an
unpublished module dependency.
