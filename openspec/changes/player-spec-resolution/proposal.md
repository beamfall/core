# Core resolves one Player Spec per play

Ticket: CORE-3870 (`queue:core:main`), PLAYERSPEC-2 of ADR-0246.

## Why

Clients hard-code per-type player branches (control rows, skip intervals, remote mappings, sheet
tabs). ADR-0246 moves that shape into a plugin-declared, core-resolved Player Spec, so a new plugin
gets its player on every client with no client change and clients stop guessing the media domain.

## What Changes

- New versioned contract artifact `contracts/player-spec/v1/`: JSON Schema, versioned host presets
  (`video`, `audio-track`, `audio-long-form`, `live`), resolution vectors (including negative
  validation vectors) and render-model vectors. Core runs every vector in a conformance test.
- New package `internal/playerspec`: fail-closed validation of declared specs, trust gating, the
  eight-step resolver with the preset ← plugin ← library ← user merge rules, host bounds, the
  managed-Profile policy clamp, the rendering-capability filter with per-spec required capabilities,
  static predicates and host guarantees. The resolver never fails a play: any error falls back to
  the stream-shape preset. Each resolution carries a `ref` whose digest is SHA-256 over the RFC 8785
  canonical JSON of the resolved spec without `ref`.
- `POST /api/playback-info` gains a non-null `playerSpec` on every response, and the request gains
  an optional `renderingCapabilities` list the filter uses. The `next` block carries no spec.
  `client-core-wire` takes a minor bump.
- Rendering-capability vocabulary 1.1.0 adds the mechanically generated `playerspec-<field>-<value>`
  IDs. Host-guaranteed surfaces are not capabilities.
- Offline pack manifests carry the spec resolved without the user layer, with its `schemaVersion`
  and `presetsVersion`, on each Media's first item. A kit asks for it with `manifestPlayerSpec` on
  `createOfflinePack`, because older kits reject unknown manifest item keys.
- A controller re-resolves a target's spec against its own rendering capabilities through
  `POST /api/player-spec/resolve`, without opening a playback session.

## Impact

- Additive wire fields only; older clients ignore `playerSpec` and send no capability list.
- Plugin-declared specs are read once `plugin-sdk` ships `Bundle.PlayerSpecs` (CORE-3869). Until
  then every play resolves to a host preset (library pin or stream shape).
- Per-Profile and per-Library override storage and their settings UI are later ADR-0246 steps; the
  resolver accepts both layers and core passes empty layers today.
