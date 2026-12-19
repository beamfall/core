## ADDED Requirements

### Requirement: iPhone Duo is its own ledger surface without repo-level inheritance

`testing/features.yaml` SHALL list `iphoneduo` as a distinct surface target, and `featurecheck`
SHALL report it in `PER-TARGET` and `PER-SURFACE DECISIONS`. Apple repo-level and slab-iPhone
markers SHALL NOT credit `iphoneduo`; only `@iphoneduo` markers, Duo test paths, or tests targeting
`com.apple.CoreSimulator.SimDeviceType.iPhone-Duo` SHALL prove `iphoneduo`.

#### Scenario: Plain Apple test marker does not credit iphoneduo

- **WHEN** an Apple test under `BeamfallKitTests` or `BeamfallMobileE2E` contains a plain
  `feature:<id>` marker without `@iphoneduo` or Duo simulator attribution
- **THEN** `featurecheck` does not mark `iphoneduo` proven for `<id>`

#### Scenario: Scoped marker or Duo simulator test credits iphoneduo

- **WHEN** an Apple test contains `feature:<id>@iphoneduo`, lives under a `BeamfallDuo*` or
  `BeamfallMobileDuo*` test path, or targets `com.apple.CoreSimulator.SimDeviceType.iPhone-Duo`
- **THEN** `featurecheck` marks `iphoneduo` proven for `<id>`
