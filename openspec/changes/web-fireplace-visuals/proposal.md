# Offer the Oscillux fireplaces in the web Visualizer

Ticket: CORE-5030

## Why

Oscillux v0.2.31 adds two calm visuals, Fireplace and Festive Fireplace. The web player offers a
curated list, so they stay out of reach until the release is vendored and the list names them.

## What Changes

- Repin the vendored Oscillux web release from v0.2.30 to v0.2.31.
- Add Fireplace and Festive Fireplace to the curated Visualizer list, before Photo Veil. Neither
  needs artwork, so both also join the automatic picks.
- Offer Festive Fireplace only in the Christmas season, December 1 to January 6 inclusive by the
  viewer's local date (owner decision 2026-12-23: "only have festive appear around Christmas"; the
  dates are our default). Out of season it leaves the list, stepping, Rotate and One per album, and
  a saved choice shows Fireplace until the next season. Fireplace stays all year.
- Fix an existing defect that left any visual black: disposing a superseded renderer of the same
  canvas removed the vertex data the current one draws from. This restores existing behaviour, so
  the spec does not change.
- Oscillux HDR output is opt-in and stays off. It has not been reviewed on an HDR display.

## Impact

- Spec: `web-audio-visualizer`
- Code: `internal/web/app/vendor/oscillux/`, `visualizer/visuals.ts`,
  `visualizer/visualChoice.ts`, `visualizer/renderer.ts`, `NOTICE`
