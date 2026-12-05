# CORE-204: Preserve plugin configuration field types

## Why

`ConfigFieldSpec` uses the plugin SDK's closed field vocabulary (`text`,
`number`, `date`, `flag`, and `url`), but Console currently treats `flag` as
text and submits every non-enumerated control as a string. The Graph mutation
correctly requires JSON booleans and numbers, so valid flag and number fields
cannot be saved.

## What changes

- Render every closed `ConfigFieldSpec` type with a host-owned accessible
  control.
- Convert drafts to the JSON scalar type the Graph boundary validates before
  calling `setPluginConfig`.
- Keep plugin values as data only: plugins do not provide markup, scripts, or
  secret controls.
- Report invalid required/number values beside the host-rendered editor and do
  not send them.

## Scope

This is the typed configuration slice of CORE-204. Multi-step plugin action
inputs require a separate runner/wire/idempotency contract and are not implied
by this change.

