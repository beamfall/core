# Tasks

- [x] Store: guest link and guest session tables, password hash, listing, stopping
- [x] Access: guest scope, confinement to the shared item, expiry and finishing window, viewer limit
- [x] Routes: admin create, list and stop; guest open, view, playback, artwork and heartbeat
- [x] Media bytes: recheck the link on every request and cut streams when a link stops
- [x] Web: Share with a guest, Console list, guest page with playback and casting
- [x] Docs: glossary, route classes, relay guide
- [x] Tests: every scenario in the spec, plus the route sweep
- [x] Relay: verify the link before answering a visitor without an approved device. `AdmitGuestLink` is the check; the
  CORE-5116 admission rule calls it, in whichever of the two changes lands second
- [ ] Isolated preview tried by the owner
- [ ] Archive: `openspec archive core-5112-guest-links --yes`, then `openspec validate --all --strict`
- [ ] Gate: `make gate`
