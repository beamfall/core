## ADDED Requirements

### Requirement: Acquisition-adjacent live providers are distribution-policy gated

Core SHALL compile and register the first-party Live TV bundle and provider hook only in a direct
distribution that permits acquisition-adjacent integrations. App Store builds SHALL exclude the
module from their dependency closure and SHALL expose no bundle, hook, Library, navigation or
configuration surface for it.

#### Scenario: Direct server build

- **WHEN** the direct executable composes first-party bundles and hooks
- **THEN** the Live TV bundle and one matching live-source builder are present

#### Scenario: App Store build

- **WHEN** the executable is built with the App Store firewall tag
- **THEN** the Live TV module, bundle and builder are absent rather than merely hidden at runtime

### Requirement: Live provider configuration is opaque secret-store data

Core SHALL derive a bounded deterministic secret ref from the Library ID and read the live-source
configuration from the platform secret store only when constructing that Library's provider. Core
SHALL NOT persist or project the configuration bytes in the catalog, plugin config, API, logs,
errors, activity, diagnostics or stream locators. A missing, malformed or unreadable secret SHALL
fail closed without returning its contents.

#### Scenario: Configuration exists

- **WHEN** an active live Library has a valid opaque secret configuration
- **THEN** Core supplies its bytes to the executable-owned builder without interpreting domain
  fields

#### Scenario: Configuration is unavailable

- **WHEN** its secret is missing, over-permissive, malformed or removed during use
- **THEN** provider construction fails without falling back to plaintext state or a bundled source

### Requirement: Live documents retain the public-egress security boundary

The provider builder SHALL receive Core's existing bounded document fetcher. Playlist and guide
requests, redirects and resolved addresses SHALL retain its scheme, public-routability, DNS
rebinding, response-size, cancellation and admission checks. This foundation SHALL NOT add a LAN
exception.

#### Scenario: Synthetic authorized source

- **WHEN** a synthetic M3U playlist and XMLTV guide are fetched through the admitted document seam
- **THEN** the real provider produces bounded sources and Schedule Slots through Core's generic
  adapter

#### Scenario: Private destination

- **WHEN** opaque configuration names a private, loopback, link-local or metadata destination
- **THEN** the existing fetch boundary refuses it unless a later, separately approved device-bound
  LAN connector contract applies
