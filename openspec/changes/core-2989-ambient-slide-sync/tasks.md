## 1. Conductor

- [x] 1.1 `conductor.Slides`/`SlideAnchor` with an absolute schedule and validation
- [x] 1.2 `Registry.Slide` anchors one pre-buffer window ahead; `SlideTransition` normalizes to now
- [x] 1.3 Tests: schedule, joiner sync-in, refusal of outsiders and invalid timelines

## 2. Graph and SSE

- [x] 2.1 `transitionGroup` slide variables; `group.sync` slide fields
- [x] 2.2 `joinGroup` re-sends the current slide anchor
- [x] 2.3 Test: outbox payload, rejoin re-send, `invalid slide timeline`

## 3. Verify and close

- [x] 3.1 `go test ./internal/conductor/ ./internal/graph/ -run 'Slide|Group'`
- [ ] 3.2 Landing gate on the stack head
- [ ] 3.3 Run `openspec archive core-2989-ambient-slide-sync` after landing
