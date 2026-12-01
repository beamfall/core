## 1. Store

- [x] 1.1 Catalog migration 0159 and encrypted-library migration 0025: `orientation_override`
- [x] 1.2 `SetMediaOrientationOverride` (visibility-checked, image only) and `MediaOrientationOverride`
- [x] 1.3 Store test: encrypted plane, hidden viewer refused, rescan keeps the override

## 2. Derivation

- [x] 2.1 FFmpeg `ScaleArtworkRotated`: rotation composed after EXIF orientation
- [x] 2.2 `DeriveImage` and the image poster apply the override; marker stamp suffix
- [x] 2.3 `RotateImage`; tests for regeneration, rescan, undo, original hash, privacy

## 3. GraphQL

- [x] 3.1 `rotateMedia` mutation (adult editor role gate, absolute angle, filter-checked) and `Media.rotation`
- [x] 3.2 Graph tests: role refusal, hidden media not found, invalid angle, non-image; goldens regenerated

## 4. Web

- [x] 4.1 Viewer R key and toolbar button store the rotation and reload the derivative by artwork version
- [x] 4.2 Localised failure toast (en, fr, de, es, pt); helper unit tests
