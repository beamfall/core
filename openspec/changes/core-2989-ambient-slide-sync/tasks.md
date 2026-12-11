## 1. Conductor

- [x] 1.1 `conductor.Slides`/`SlideAnchor` with an absolute schedule and validation
- [x] 1.2 `Registry.Slide` anchors one pre-buffer window ahead; `SlideTransition` normalizes to now
- [x] 1.3 Tests: schedule, joiner sync-in, refusal of outsiders and invalid timelines

## 2. Graph and SSE

- [x] 2.1 `transitionGroup` slide variables; `group.sync` slide fields
- [x] 2.2 `joinGroup` re-sends the current slide anchor
- [x] 2.3 Test: outbox payload, rejoin re-send, `invalid slide timeline`

## 3. Remote join and leave

- [x] 3.1 `join-group`/`leave-group` in the closed vocabulary with a `groupID` argument
- [x] 3.2 `controlSession` gate: same Profile, live device session, existing group, no anchor
- [x] 3.3 Tests: graph outbox payload and refusals; `/v1` refuses both verbs

## 4. Verify and close

- [x] 4.1 `go test ./internal/conductor/ ./internal/graph/ -run 'Slide|Group'`
- [ ] 4.2 Landing gate on the stack head
- [ ] 4.3 Run `openspec archive core-2989-ambient-slide-sync` after landing
