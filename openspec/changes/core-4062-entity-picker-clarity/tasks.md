## 1. Picker

- [x] 1.1 Placeholder names title search; helper text names the ID kind and is tied with `aria-describedby`
- [x] 1.2 EN and fr-CA copy (plus de, es, pt) in `strings/entity-picker.ts`; rerecord string baselines

## 2. Callers

- [x] 2.1 Drop the Load button from Manage Artwork, Item details and Markers
- [x] 2.2 Tags shows Load only for the Marker target
- [x] 2.3 Remove the orphaned `fieldLocksLoad` and `markersLoad` strings

## 3. Verify

- [x] 3.1 Unit tests: live search, load on pick, Enter on a pasted ID, helper text
- [x] 3.2 Typecheck, biome, caller tests, affected Playwright specs
- [x] 3.3 Before and after screenshots at 390 and 1280 wide
