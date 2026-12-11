## 1. Implementation

- [x] 1.1 Catalog migration 0173 and encrypted-library migration 0032 add `media_motion_part`
- [x] 1.2 `Store.PairMotionParts` pairs by basename after each scan walk
- [x] 1.3 `Store.MediaParts` returns primary and motion Parts under the viewer's filter
- [x] 1.4 Discovery Sources hide a clip whose still is untrashed
- [x] 1.5 Store and scan tests cover pairing, recovery on delete, ambiguity and the encrypted plane
- [x] 1.6 GraphQL `Media.motionPart` under the viewer's LibraryFilter, with graph tests for a
  visible pair, a hidden still and non-image or unpaired Media; wire goldens regenerate with stack 8's 3.28.0
- [x] 1.7 Web image viewer: LIVE badge and press-and-hold play the clip muted inline; strings
  in en, fr, de, es and pt; vitest for the hold recognizer and part reader
