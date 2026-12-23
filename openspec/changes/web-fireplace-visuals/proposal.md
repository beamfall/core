# Offer the Oscillux fireplaces in the web Visualizer

Ticket: CORE-5030

## Why

Oscillux v0.2.31 adds two calm visuals, Fireplace and Festive Fireplace. The web player offers a
curated list, so they stay out of reach until the release is vendored and the list names them.

## What Changes

- Repin the vendored Oscillux web release from v0.2.30 to v0.2.31.
- Add Fireplace and Festive Fireplace to the curated Visualizer list, before Photo Veil. Neither
  needs artwork, so both also join the automatic picks.
- Oscillux HDR output is opt-in and stays off. It has not been reviewed on an HDR display.

## Impact

- Spec: `web-audio-visualizer`
- Code: `internal/web/app/vendor/oscillux/`, `visualizer/visuals.ts`, `NOTICE`
