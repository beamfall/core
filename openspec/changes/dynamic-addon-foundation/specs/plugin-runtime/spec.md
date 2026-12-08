# dynamic-addon-foundation Specification

## Requirements

### Requirement: Unified declarative registry isolated from compiled hooks

Purely declarative plugin consumers in `internal/app` SHALL read from the unified `plugins`
registry (comprising compiled bundles and verified inventory bundles), while all compiled Go hook
dispatchers SHALL remain restricted to `executablePlugins`.

### Requirement: Publish-artifact permission and Integration Worker lifecycle completeness

`internal/integrationhost` SHALL gate `PermPublishArtifact` (`methodPublishArtifact`) identically to
the closed permission vocabulary in `plugin-sdk`. Integration Workers SHALL load independently of
Domain Bundles, support bounded HTTPS downloads for `url` update sources, expose operator-approved
`outboundOrigins`, support all seven lifecycle actions (`check-update`, `stage-update`,
`apply-update`, `restart-worker`, `disable`, `test-connection`, `run-action`), and execute
`plugin.file_mutation` and `plugin:<id>:*` background jobs through registered handlers.

### Requirement: Complete fail-closed plugin data uninstall and library validation

`createLibrary` SHALL reject unknown or suppressed `pluginID` values even when `familyScope` is
empty. `PurgePluginData` SHALL resolve target planes via `catalogPlaneForLibraryLocked`, fail closed
if any bound encrypted library is sealed, delete both entities and `media_field_*` /
`media_field_provenance` rows, and pair with `PurgePluginOperationalState`, credential cleanup, and
dynamic inventory removal during `uninstallPluginData`.

### Requirement: Client store sensitivity and dynamic addon management

`manifest.LibrarySummary` SHALL expose `storeSensitivity`. `internal/plugin.AddonManager`, CLI
subcommands (`beamfall plugin ...`), App-Store-firewalled GraphQL endpoints, and Web Console views
SHALL support global catalog browsing (strictly zero HTTP requests in offline mode), third-party
opt-in verification, confirmed sideloading, removal, and bounded rollback without mutating
`schema_version: 1` inventory files.
