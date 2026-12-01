## 1. Store

- [x] 1.1 Catalog migration 0159 and encrypted-library migration 0025: `media_hidden`
- [x] 1.2 Hidden rule in the shared visibility predicate used by every Media read
- [x] 1.3 `SetMediaHidden`, `MediaHidden`, the `hidden` Source kind; leak test across read paths

## 2. GraphQL

- [x] 2.1 `setMediaHidden` mutation and `MediaInfo.hidden`, owner-revealed only
- [x] 2.2 Graph test: locked owner and other Profile get unknown media
- [x] 2.3 Regenerate wire goldens (no contract publish)

## 3. Web viewer

- [x] 3.1 Hide toggle in the photo viewer while unlocked
- [x] 3.2 Hidden pivot, unlock-only and never remembered
- [x] 3.3 Strings in every locale, focused tests and type check
