# Store-normalized Live TV playback

Status: accepted implementation policy, 2026-12-06
Owner decision: CORE-243
Amends: ADR-0050 §2.2/§2.3 and ADR-0244 D6

## Decision

App Store and Google Play clients may expose a generic, host-owned Live TV surface. That surface is
not a plugin surface. It may consume only:

- a visible, already-configured Core-normalized Live Library;
- the authenticated `liveSources` lineup and bounded `liveSchedule` reads; and
- the normal authenticated playback decision for a Live Source, with media fetched or proxied by
  the server.

`live-read-v1` is the reserved feature name for this complete contract. Core MUST advertise it in
`/health.features` only after the production binary supports the normalized lineup and bounded
schedule reads, a Live Source tune resolved through Core, and server-proxied delivery, with an
end-to-end test proving that the client receives no provider locator or origin URL. Core
advertises it from the composed live-source provider and live tuner (CORE-4128), and the
authenticated `liveLibraries` read (wire 3.27.0) is the provider-neutral visible live Library
discovery. A client must require both that feature and a visible live Library. Absence, an unknown version, a malformed response or a
missing live Library closes the surface; none is an invitation to infer support from a plugin ID.
Clients fail closed rather than falling back to provider identity or setup.

This is the narrow-suppression interpretation of ADR-0050 and ADR-0244. The store firewall remains
binary-scoped and acquisition material remains structurally absent, while lawful playback of media
the server owner already configured is not suppressed merely because a provider supplied the
server-side lineup.

## Binary boundary

The following remain absent from App Store and Google Play clients and their store metadata:

- provider/source discovery and setup;
- credentials and credential prompts;
- playlist import, playlist bodies and source configuration;
- provider locators, origin/source URLs and provider transport details;
- provider code and provider-specific acquisition copy; and
- plugin-owned navigation, Libraries, layouts and settings.

The `plugin-livetv` bundle therefore remains `StoreSensitivity: "acquisition-adjacent"`. Existing
Apple plugin allowlists, Android sensitivity/ID filters and Core App Store dependency-closure tests
must continue to reject the bundle. A client implementation must not add a `livetv` exception. The
generic surface binds only to the Core feature and normalized wire shapes.

The normalized wire shapes intentionally omit provider and locator identities. A Live Source tune
uses the same authenticated server playback route as other media. The server resolves the opaque
locator internally and returns a server-owned playback decision; the client never follows an origin
URL supplied by a provider.

## Access and failure semantics

The eventual feature is part of local authenticated playback. It requires no Premium entitlement,
Beamfall account lookup, cloud request or relay. Profile Library visibility, certification limits,
session authentication, authorization, concurrency and server resource limits still apply.

The eventual feature advertisement proves the complete protocol implementation, not content
availability or authorization. The client renders the surface only after its authenticated
normalized read reveals a visible live Library. Empty, unauthorized and unavailable states do not
fall back to provider discovery or setup. Existing provider-filtered manifest entries are not this
generic discovery projection; client work must define a host-owned, provider-neutral way to discover
an authorized live Library without weakening those filters.

## Platform and distribution ledger

`testing/features.yaml` records platform applicability in `applies` and distribution availability
in `distributions`. The concepts are deliberately separate:

| Platform | Distribution claim for Live TV | Meaning |
| --- | --- | --- |
| iPhone, iPad, tvOS | `app-store` | Generic normalized read/playback only |
| Android mobile, Android TV | `google-play`, `direct` | Store lane is generic only; direct may add separately governed UI |
| macOS | `app-store`, `direct` | Store lane is generic only |
| Windows | `direct` | Direct distribution |
| Web | `web` | Server-hosted web distribution |

A platform row cannot be cited as proof of store availability unless the corresponding store
channel is present. Conversely, a store channel never admits the provider bundle.

## Conformance

`tools/gate/live-tv-store-policy.py` checks this decision across repositories. It jointly verifies:

- the Live TV ledger row and its distribution channels;
- the generic Core feature advertisement and normalized wire-field denylist;
- the Core App Store dependency closure/build-tag boundary;
- the provider bundle's acquisition-adjacent sensitivity; and
- Apple and Android provider/sensitivity filters without weakening them.

Ordinary Core gates check every present sibling and report missing repositories. The store release
gate invokes the blocking target with `--require-repos`, where a missing policy input fails closed;
local and ordinary merge-gate runs explicitly allow and report missing siblings.

## Follow-up implementation

Before any client consumes the feature, Core must implement Live Source tune resolution and
server-proxied delivery and land end-to-end proof covering authentication, Library visibility,
locator/origin non-disclosure and the advertised feature. Apple and Android changes must then add a
new host-owned destination driven by `live-read-v1` and a provider-neutral visible-library
projection. They must preserve existing provider filters unchanged and add tests that prove an
acquisition-adjacent `livetv` plugin Library remains filtered while generic normalized fixtures are
readable. Runtime and client work are intentionally separate from this policy change.
