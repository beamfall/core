## ADDED Requirements

### Requirement: Store Live TV is a generic Core read-and-proxied-tune capability

Core SHALL reserve the versioned `live-read-v1` server feature and SHALL advertise it only when the
production binary supports reading an already-configured Core-normalized lineup and bounded
schedule, resolving a Live Source tune, and delivering that tune through a server proxy. An
end-to-end test SHALL prove the advertised path and that neither provider locators nor origin URLs
reach the client.

#### Scenario: Read seam exists before tune support

- **WHEN** Core can read a normalized lineup and schedule but has no production Live Source tune
  and proxy path with end-to-end proof
- **THEN** `/health.features` does not advertise `live-read-v1`

#### Scenario: Server has no normalized live capability

- **WHEN** a store client connects to a server that does not advertise `live-read-v1`
- **THEN** the client does not render or route to the generic Live TV surface

### Requirement: Store client activation is provider-neutral and fail-closed

The feature SHALL be host-owned and SHALL NOT be keyed to, derived from, or expose a provider or
plugin identifier. A store client SHALL render the surface only when `live-read-v1` and a
provider-neutral visible live Library are both present. It SHALL fail closed when either is absent,
malformed or unsupported.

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

- **WHEN** the local server advertises `live-read-v1` and the client is authorized locally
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
Core store-build exclusion and client provider filters. The check SHALL reject feature advertisement
unless production Live Source tune/proxy code and end-to-end non-disclosure proof are present.

#### Scenario: A client admits the Live TV provider by ID

- **WHEN** a store-client filter is changed to special-case a denied Live TV plugin
- **THEN** the cross-repository conformance check fails before release

### Requirement: Store release conformance is repository-complete

Missing required repositories or unrecognizable policy evidence SHALL fail in blocking mode. The
store release gate SHALL invoke that blocking mode, while local Core-only validation MAY explicitly
allow and report missing sibling repositories.

#### Scenario: A required sibling is absent at store release

- **WHEN** blocking store-release conformance cannot read the provider or a client policy repository
- **THEN** the store release fails rather than treating the missing policy input as safe
