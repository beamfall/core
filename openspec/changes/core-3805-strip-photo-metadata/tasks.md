## 1. Setting

- [ ] 1.1 Store key `privacy.strip_photo_metadata`, default on; `ConsoleConfig.StripPhotoMetadata` and its patch field
- [ ] 1.2 `stripPhotoMetadata` on `consoleConfig` / `setConsoleConfig`; regenerate the wire goldens
- [ ] 1.3 Tests: default on, round-trip, unrelated writes preserve it

## 2. Stripping

- [ ] 2.1 Stripper for JPEG, PNG, WebP, HEIF/AVIF and TIFF/RAW GPS, stdlib only
- [ ] 2.2 `/api/media/direct` serves image-class Media through it when the setting is on (plain and Encrypted Library)
- [ ] 2.3 Tests: per-format table tests and a handler test with the setting on and off, with a Range request

## 3. Console

- [ ] 3.1 "Strip photo metadata" switch in Server settings, strings in every locale
- [ ] 3.2 Vitest: GraphQL client operation and the switch

## 4. Close

- [ ] 4.1 `make gate`
- [ ] 4.2 `openspec archive core-3805-strip-photo-metadata`
