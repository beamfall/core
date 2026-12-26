## 1. Record

- [x] 1.1 Record the owner-chosen BFKW v1 issuance retirement point (1.0 + two releases)
- [x] 1.2 Run strict OpenSpec validation

## 2. Enforcement (before the retirement release, separate change)

- [ ] 2.1 Refuse v1 issuance from the retirement release on, keeping v1 reads and serving
- [ ] 2.2 Cover the refusal and the unchanged v1 read path with focused tests
- [ ] 2.3 Bind the retirement point to a concrete Core version number (state whether patch releases count) before enforcing it
- [ ] 2.4 MODIFY core-3809's "absent capability writes BFKW v1" requirement and its legacy-client scenario so the archived spec stays consistent after retirement

## 3. Close

- [ ] 3.1 Run `make gate` on the exact head
- [ ] 3.2 `openspec archive core-4781-retire-v1-offline-pack-wrap` after landing, before completing CORE-4781
