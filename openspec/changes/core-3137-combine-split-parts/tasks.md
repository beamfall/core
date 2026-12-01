# Tasks (CORE-3137)

- [x] 1. Store: catalog 0164 / encrypted_library 0028 `part_pinned`; `CombineMedia`, `SplitMedia`,
      `ReorderParts` as pinned, undoable batches; trash restore refusal; Go tests
- [x] 2. Scan: pinned files refresh in place on rescan; Go test for fast and full rescans
- [x] 3. Graph: `combineMedia`, `splitMedia`, `reorderParts`; `media.parts_edit` activity; registry
      and destructive-audit baselines
- [x] 4. Wire contract and schema goldens regenerated
- [ ] 5. Publish the wire version and repin consumers; web console (CORE-3138); `make gate`;
      archive after landing
