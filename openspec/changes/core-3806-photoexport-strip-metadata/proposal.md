# Strip photo metadata from the bulk photo export

Ticket: CORE-3806 (`queue:core:main`), retargeted by the owner from offline packs to the bulk photo
export. Builds on CORE-3805 (`core-3805-strip-photo-metadata`), which adds the
`privacy.strip_photo_metadata` setting and the `photometa` stripper.

## Why

The CORE-3805 spike listed the photo export job (ADR-0045 §2.9 mode 2) as the one remaining path
that hands out photo originals with their GPS position and device details: it writes byte-exact
originals and a manifest that repeats the scan's location fields and location memberships. Offline
packs refuse image-class Media before reading bytes, so they need no change. The owner wants the
server setting to cover the export as well.

## What Changes

- While `privacy.strip_photo_metadata` is on (the default), the export writes each image-class
  Media file through `photometa.Strip`, the same stripper the direct byte route uses. Formats
  `photometa` does not rewrite (a Live Photo's motion part, GIF, unknown bytes) are written as-is.
- Every manifest `contentFingerprint` is the SHA-256 of the bytes actually written, so a third
  party can still verify each file.
- The manifest leaves out an image item's location fields (`place`, `location`, latitude,
  longitude, altitude and `gps*` / `geo*` names) and its location memberships (`location` Entity
  kind or `located-in` relation). Other fields and memberships, albums included, are kept.
- The manifest gains `metadataStripped: true` (omitted when false). The change is additive, so
  `ManifestVersion` stays 1.
- A recognised photo that does not parse fails the export, as the byte route refuses it, rather than
  being written with its metadata. A failed read of the setting strips.
- With the setting off the export is unchanged: byte-exact originals and every field.
- `photoexport` gains an allowed import of the `photometa` leaf.

## Impact

- `internal/photoexport`, `internal/conformance/arch_test.go`, `docs/architecture/ARCHITECTURE.md`.
- No wire, schema or migration change. The console help text already says the setting applies when
  photos are downloaded.
