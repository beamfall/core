## 1. Core model

- [x] 1.1 Add `internal/playbacklayers` with per-layer queue, transport, volume, mute and repeat.
- [x] 1.2 Map the existing un-layered session-control verbs onto the model.
- [x] 1.3 Focused tests for the layer rules and the verb mapping.

## 2. Follow-up (needs the ADR in `design.md` first)

- [ ] 2.1 Record the ADR: session and queue model, wire changes, client behaviour, picture-only transcode.
- [ ] 2.2 Publish the layered wire and contract version; repin consumers first.
- [ ] 2.3 Web player: picture queue over the sound queue with per-layer mute and next/previous.

## 3. Landing

- [ ] 3.1 Run `openspec validate --all --strict` and the gate (`make gate`).
- [ ] 3.2 Archive this change after landing (`openspec archive core-2233-layered-playback-session`).
