## 1. Export

- [x] 1.1 `photoexport.Store` reads `StripPhotoMetadata`; a read error strips
- [x] 1.2 Image-class files go through `photometa.Strip`; digests describe the written bytes
- [x] 1.3 Location fields and memberships left out of the manifest; `metadataStripped` recorded
- [x] 1.4 Allow `photoexport` → `photometa` in the arch test and ARCHITECTURE.md

## 2. Tests

- [x] 2.1 GPS JPEG with the setting on: stripped bytes, matching digest, no location in the manifest
- [x] 2.2 Setting off: byte-exact and every field kept; non-image Media unchanged
- [x] 2.3 Malformed photo refused with no manifest published

## 3. Close

- [ ] 3.1 Land after CORE-3805; `make gate` on the stack head
- [ ] 3.2 `openspec archive core-3806-photoexport-strip-metadata` (after the CORE-3805 change is archived)
