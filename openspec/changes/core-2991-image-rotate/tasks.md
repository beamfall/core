## 1. Store

- [x] 1.1 Catalog migration 0159 and encrypted-library migration 0025: `orientation_override`
- [x] 1.2 `SetMediaOrientationOverride` (visibility-checked, image only) and `MediaOrientationOverride`
- [x] 1.3 Store test: encrypted plane, hidden viewer refused, rescan keeps the override

## 2. Derivation

- [x] 2.1 FFmpeg `ScaleArtworkRotated`: rotation composed after EXIF orientation
- [x] 2.2 `DeriveImage` and the image poster apply the override; marker stamp suffix
- [x] 2.3 `RotateImage`; tests for regeneration, rescan, undo, original hash, privacy
