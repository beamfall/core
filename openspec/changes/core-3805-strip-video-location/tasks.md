## 1. Stripper

- [x] 1.1 `photometa` recognises QuickTime / MP4 and blanks udta, meta keys/ilst and mebx location in place
- [x] 1.2 Malformed, compressed and fragmented-with-location movies fail closed
- [x] 1.3 The stripped view streams pieces over the source (binary search per read)

## 2. Wiring

- [x] 2.1 mediahttp strips video-class Media in photo Libraries via `SetPhotoLibrary`
- [x] 2.2 photoexport streams files and strips video items in photo Libraries; a lookup error strips
- [x] 2.3 app wires the photo-Library predicate from the plugin bundle's media classes

## 3. Tests

- [x] 3.1 Synthesized fixtures: udta ©xyz, mdta keys/ilst, mdir ilst, mebx with stco and co64, moov before and after mdat
- [x] 3.2 Unchanged and refused movies; CR3 untouched
- [x] 3.3 Byte route and export: Live Photo motion part, photo-library video, other-library video
