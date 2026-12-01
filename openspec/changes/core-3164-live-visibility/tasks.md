## 1. Build

- [x] 1.1 Resolve live write scope, Library visibility and the cluster inside the `MergeApply` write transaction
- [x] 1.2 Skip members hidden from either policy; refuse a hidden keep target
- [x] 1.3 Bind `mergeMedia` (Manager) and both Health merges (admin) to the live write filter
- [x] 1.4 Check `RestoreMedia` visibility inside its write transaction; bind `restoreMedia` (Manager)

## 2. Prove

- [x] 2.1 Store tests: Reveal exit, Library revoke, ceiling, device revoke, session expiry, disabled
      Profile and Manager demotion between authentication and the write each refuse with no commit
- [x] 2.2 Store test: a scoped caller merges the visible duplicates and leaves a hidden member live
- [x] 2.4 Store test: the same live changes refuse a trash restore; an unchanged caller restores
- [x] 2.3 `openspec validate --all --strict` passes

## 3. Close

- [ ] 3.1 Archive this change after landing, before completing the ticket
