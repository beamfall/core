# CORE-3775: host-owned Live Source tune runtime

## Why

CORE-243 reserves `live-read-v1` but correctly leaves it unadvertised: the production binary can
read normalized Live Sources and their bounded schedule, but file-less live Media still has no
host-owned tune path. Advertising the feature before Core resolves the stored opaque locator,
proxies the origin behind a Stream Token, and proves non-disclosure would give clients a false
capability signal and invite a direct-origin fallback.

## What changes

- Add a provider-neutral playback fallback for visible file-less live Media. It resolves the
  source only after `LiveSourceLocator` applies the current playback filter, asks the active
  Library provider to resolve that opaque locator, validates the returned live origin, and
  registers it with Core's authenticated media proxy.
- Reuse `TargetMediaProxy` and the existing `/api/media/proxy/<token>` boundary, but mark live
  registrations non-archival: no live bytes, resolved origin URL or origin credential are
  persisted. The already-normalized opaque locator remains in its existing server-only catalog
  row as required by ADR-0244.
- Bound provider output, tune registration and concurrent origin streams. Unknown, hidden,
  locked, inactive, invalid, over-limit and otherwise unavailable sources fail closed with one
  provider-neutral playback reason.
- Keep provider/plugin identity, locator, origin URL and origin header values out of wire payloads,
  tokens, errors and logs. Origin fetches remain behind the hardened SSRF/redirect/DNS gate.
- Advertise `live-read-v1` only after the complete runtime and the named end-to-end
  proxy/non-disclosure test are present and passing.

## Scope

This is local authenticated playback only. It adds no Premium entitlement, Beamfall account,
cloud, relay, provider discovery/setup, DVR, archive or client work. Existing App Store dependency
closure and acquisition-adjacent plugin filters remain unchanged.

