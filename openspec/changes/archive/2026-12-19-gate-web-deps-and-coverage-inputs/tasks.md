## 1. Web dependencies

- [x] 1.1 `script/web-deps.sh` and `make web-deps` before `web-ui-e2e-runner-test`
- [x] 1.2 `script/web-deps_test.sh`: clean, warm, stale, missing, concurrent, shared symlink,
      native binaries, lockfile drift

## 2. Coverage inputs

- [x] 2.1 Ratchet runs before the web smoke; `gate_scope_test.sh` asserts the order
- [x] 2.2 `featurecheck` names absent scan roots on a ratchet failure, with tests
