# Tasks

- [ ] Store: guest link and guest session tables, password hash, listing, stopping
- [ ] Access: guest scope, confinement to the shared item, expiry and finishing window, viewer limit
- [ ] Routes: admin create, list and stop; guest open, view, playback, artwork and heartbeat
- [ ] Media bytes: recheck the link on every request and cut streams when a link stops
- [ ] Web: Share with a guest, Console list, guest page with playback and casting
- [ ] Docs: glossary, route classes, relay guide
- [ ] Tests: every scenario in the spec, plus the route sweep
- [ ] Isolated preview tried by the owner
- [ ] Archive: `openspec archive core-5112-guest-links --yes`, then `openspec validate --all --strict`
- [ ] Gate: `make gate`
