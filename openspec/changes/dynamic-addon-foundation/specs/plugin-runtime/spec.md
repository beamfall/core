## ADDED Requirements

### Requirement: Unified declarative registry isolated from compiled hooks

Purely declarative plugin consumers in `internal/app` SHALL read from the unified `plugins`
registry (comprising compiled bundles and verified inventory bundles), while all compiled Go hook
dispatchers SHALL remain restricted to `executablePlugins`.

#### Scenario: Declarative consumers and hook dispatchers use different sets

- **WHEN** `internal/app` resolves plugins for a declarative consumer and for a compiled Go hook dispatcher
- **THEN** the declarative consumer reads the unified `plugins` registry of compiled bundles and verified inventory bundles
- **AND** the hook dispatcher remains restricted to `executablePlugins`

### Requirement: Publish-artifact permission and Integration Worker lifecycle completeness

`internal/integrationhost` SHALL gate `PermPublishArtifact` (`methodPublishArtifact`) identically to
the closed permission vocabulary in `plugin-sdk`.

#### Scenario: Integration Workers load and expose lifecycle actions

- **WHEN** Integration Workers are loaded and managed
- **THEN** they load independently of Domain Bundles and support bounded HTTPS downloads for `url` update sources
- **AND** expose operator-approved `outboundOrigins`
- **AND** support all seven lifecycle actions (`check-update`, `stage-update`, `apply-update`, `restart-worker`, `disable`, `test-connection`, `run-action`)

#### Scenario: Plugin background jobs execute through registered handlers

- **WHEN** a `plugin.file_mutation` or `plugin:<id>:*` background job runs
- **THEN** it executes through its registered handler

### Requirement: Complete fail-closed plugin data uninstall and library validation

`createLibrary` SHALL reject unknown or suppressed `pluginID` values even when `familyScope` is
empty.

#### Scenario: Purge resolves planes and fails closed

- **WHEN** `PurgePluginData` runs
- **THEN** it resolves target planes via `catalogPlaneForLibraryLocked` and fails closed if any bound encrypted library is sealed
- **AND** deletes both entities and `media_field_*` / `media_field_provenance` rows

#### Scenario: Uninstall pairs purge with operational cleanup

- **WHEN** `uninstallPluginData` runs
- **THEN** it pairs `PurgePluginData` with `PurgePluginOperationalState`, credential cleanup, and dynamic inventory removal

### Requirement: Client store sensitivity and dynamic addon management

`manifest.LibrarySummary` SHALL expose `storeSensitivity`.

#### Scenario: Addon management surfaces

- **WHEN** clients manage dynamic addons
- **THEN** `internal/plugin.AddonManager`, CLI subcommands (`beamfall plugin ...`), App-Store-firewalled GraphQL endpoints, and Web Console views support global catalog browsing (strictly zero HTTP requests in offline mode), third-party opt-in verification, confirmed sideloading, removal, and bounded rollback
- **AND** `schema_version: 1` inventory files are not mutated
