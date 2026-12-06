## ADDED Requirements

### Requirement: Store Live TV is a generic Core read capability

Core SHALL advertise the versioned `live-read-v1` server feature when the binary supports reading
an already-configured Core-normalized lineup and bounded schedule and requesting server-proxied live
playback. The feature is host-owned and SHALL NOT be keyed to, derived from, or expose a provider or
plugin identifier. A store client SHALL render the surface only when this feature and a visible live
Library are both present, and SHALL fail closed when either is absent, malformed or unsupported.

#### Scenario: Server has no normalized live capability

- **WHEN** a store client connects to a server that does not advertise `live-read-v1`
- **THEN** the client does not render or route to the generic Live TV surface

#### Scenario: A provider bundle is denied

- **WHEN** the server's configured lineup happens to originate from a store-sensitive provider
- **THEN** the generic surface depends only on the Core capability and normalized responses, while
  the provider bundle remains denied from store navigation, layout and setup registries

### Requirement: Store responses do not reveal acquisition material

The normalized lineup, schedule and tune contracts consumed by store clients SHALL NOT expose
provider discovery, provider setup, credentials, playlist bodies, locator/source URLs, acquisition
copy, provider code or plugin-owned layouts. Playback SHALL be returned only as an authenticated,
server-proxied opaque decision; clients SHALL NOT receive or follow an origin URL supplied by a
provider.

#### Scenario: A tune origin contains a remote URL

- **WHEN** provider code resolves a channel to a remote origin
- **THEN** Core performs the fetch/proxy decision and the store client receives no provider locator
  or origin URL

### Requirement: Lawful Free TV is locally available without Premium

Reading the normalized lineup and schedule and requesting server-proxied playback SHALL require the
same authenticated local-server authority as other local library playback. It SHALL NOT require a
Premium entitlement, Beamfall account lookup, cloud request or relay. Ordinary authentication,
authorization and server resource limits still apply.

#### Scenario: An authenticated free user is offline from Beamfall cloud

- **WHEN** the local server advertises `core.live.read.v1` and the client is authorized locally
- **THEN** lineup, schedule and proxied playback remain available without a cloud request

### Requirement: Store binaries retain the acquisition firewall

App Store and Google Play builds SHALL continue to exclude acquisition-adjacent provider bundles and
their plugin-owned navigation, layouts and setup surfaces. A generic host-owned Live TV surface is a
separate Core consumer and SHALL NOT relax identifier, sensitivity or build-tag filters.

#### Scenario: Generic surface is added to a store client

- **WHEN** a later client change implements the host-owned surface
- **THEN** existing provider-ID and store-sensitivity denial tests remain green without exceptions
  for a Live TV plugin ID

### Requirement: Platform and distribution claims are distinct

The feature ledger SHALL record distribution channels separately from target platforms for any
feature whose availability differs by distribution. A store distribution claim SHALL therefore
mean only the store-safe capability described here, not direct-build provider admission.

#### Scenario: Live TV applies to iPhone

- **WHEN** conformance reads the Live TV feature row
- **THEN** it can distinguish iPhone App Store availability from any direct distribution and verify
  the narrower store contract

### Requirement: Cross-repository policy drift fails conformance

Core SHALL provide a deterministic conformance check that jointly verifies the Live TV ledger's
distribution claims, the generic capability contract, acquisition-adjacent provider sensitivity,
Core store-build exclusion and client provider filters. Missing required repositories or
unrecognizable policy evidence SHALL fail in blocking mode.

#### Scenario: A client admits the Live TV provider by ID

- **WHEN** a store-client filter is changed to special-case a denied Live TV plugin
- **THEN** the cross-repository conformance check fails before release
