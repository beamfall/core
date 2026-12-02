## 1. Backup staging

- [x] 1.1 Stage the plaintext snapshot under `<data dir>/.backup-staging/` and seal into the destination
- [x] 1.2 Sweep leftover staging at backup, prune and startup; never follow symlinks
- [x] 1.3 Tests: crash-injection sealer sees no plaintext on the destination; leftovers swept; symlinks unlinked

## 2. Startup scratch

- [x] 2.1 Startup refuses with an operator error when import scratch or backup staging cannot be erased
- [x] 2.2 Test: undeletable scratch refuses startup; repaired scratch is erased on the next start
