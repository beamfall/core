## 1. Core and web

- [x] 1.1 Store test: per-Media speed pref is Profile-scoped and clears on an empty value
- [x] 1.2 `mediaSpeedKey` and Media-first `resolveSpeed`, with vitest
- [x] 1.3 Player writes the Media key on resumable audio; container toggle moves the speed
- [x] 1.4 Focused Go and web checks

## 2. Follow-ups (not in this change)

- [ ] 2.1 Publish the speed keys and resolution order in `contracts/listening-playback` (version bump)
- [ ] 2.2 Apple and Android read and write the Media key

## 3. Gate and archive

- [ ] 3.1 `make gate`
- [ ] 3.2 Archive the change
