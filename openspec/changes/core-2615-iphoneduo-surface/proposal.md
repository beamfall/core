# Surface ledger: add iPhone Duo as its own surface (iphoneduo)

Ticket: CORE-2615 (`queue:core:main`).

## Why

Beamfall must support iPhone Duo (outer ~5.4in and inner ~7.6in displays), and its feature set and
release decisions can differ from slab iPhone (for example, the inner display can carry iPad-class
adaptive shell features). With only a single `iphone` target in `testing/features.yaml`, a feature
can appear supported on iPhone without any proof that it works on iPhone Duo's two displays or
across fold and unfold.

## What Changes

- Add `iphoneduo` as its own surface in `testing/features.yaml` (amending ADR-0237 D2), seeded from
  `iphone`'s `applies`, `unsupported`, and `distributions` entries as a starting proposal for the
  owner pass (without copying `iphone`'s `release` entries, which the owner settles in CORE-2612),
  and linking existing Duo tickets (`CORE-1032`, `CORE-1035`, `CORE-1036`, `CORE-1037`,
  `CORE-1038`) on their planned cells.
- Add `iphoneduo` scan attribution in `cmd/featurecheck`: `iphoneduo` MUST NOT inherit repo-level
  or `BeamfallMobile` credit from `beamfall-apple`. It is credited only by an explicit
  `feature:<id>@iphoneduo` marker, a Duo-only test directory (`BeamfallDuo*` /
  `BeamfallMobileDuo*`), or a test file targeting `com.apple.CoreSimulator.SimDeviceType.iPhone-Duo`.
- Add `iphoneduo` to `testing/feature-coverage-ratchet.json` (`minProven: 0`, `maxUndecided`,
  `maxUnticketed`, and `release.surfaces.iphoneduo`) so the gate's feature-coverage step stays
  green with its command line unchanged.
- Update or document every other target enumeration in Core (`cmd/scenariocheck`,
  `testing/scenarios.yaml`, `tools/ui-catalog/native_evidence_check.py`,
  `tools/ui-catalog/apple_a11y_check.py`, `script/parity-gap-tickets.py`,
  `tools/gate/live-tv-store-policy.py`).

## Non-goals

- Settling the 1.0 release scope for `iphoneduo` (handled by the owner in CORE-2612).
- Adding Duo simulator tests or UI-catalog captures in `beamfall-apple` (tracked in CORE-1037 and
  CORE-1038).
