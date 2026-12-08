## ADDED Requirements

### Requirement: Package manifests validate bounded depth-1 extension declarations

`internal/plugin.ValidatePackageManifest` and `internal/plugin.ValidatePackageExtensions` SHALL
enforce depth-1 composition (`ExtensionPoints` and `Extends` are mutually exclusive and disallowed
on the `workflow` tier), semver compatibility between `APIFloor`, `InterfaceVersion`, and
`APICeiling`, closed permission vocabularies and subset checks against `PermissionCeiling`,
non-negative resource and runtime limits within host bounds, and rejection of self-extension or
cycles.

#### Scenario: Child binding outside parent permission ceiling is rejected

- **WHEN** a child `PackageManifest` requests a permission not included in the target
  `ExtensionPointSpec.PermissionCeiling`
- **THEN** `ValidatePackageExtensions` fails closed with an error naming the unpermitted kind

### Requirement: Core brokers extension calls over UDS with grant and Reveal attenuation

`internal/integrationhost` SHALL advertise `"extensions-v1"` during handshake negotiation only when
`Deps.Extensions` is wired, and SHALL broker parent `extension-list` and `extension-invoke` calls
through Core to bound child supervisors (`handle-extension` / `extension-result`).

#### Scenario: Broker enforces limits, causation and audit before dispatch

- **WHEN** a parent invokes an extension through the Core broker
- **THEN** Core enforces depth-1, payload, timeout, and concurrency limits
- **AND** admits the invocation through `CausationCap`
- **AND** appends `ActivityPluginExtensionInvoke` before dispatch

#### Scenario: Child execution is attenuated

- **WHEN** a child supervisor executes an extension call
- **THEN** `AttenuatedGrantSource` restricts it to the intersection of parent and child permissions and `store.LibraryFilter`

#### Scenario: Nested extension call from an active extension handler fails closed

- **WHEN** a plugin running inside an active `InvokeExtension` call attempts to invoke another
  extension slot
- **THEN** the Core broker rejects the nested call before dispatching to any child worker
