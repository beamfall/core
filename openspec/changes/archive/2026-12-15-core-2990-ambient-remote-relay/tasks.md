## 1. Conductor

- [x] 1.1 `ControlSlides` with next, previous, pause, resume, hide and current, Profile-scoped
- [x] 1.2 `SlideSequence` with named items; hidden set kept across restarts; tests

## 2. Graph

- [x] 2.1 `slideAction`, `item` and `slideItems` on `transitionGroup`; `hidden` on `group.sync`
- [x] 2.2 Graph seam test using the web remote's mutation

## 3. Web

- [x] 3.1 `/ambient-remote` page, strings in every shipped locale, unit and page tests

## 4. Relay

- [x] 4.1 The real-binary `ambient_remote_over_relay` test passed alongside direct-byte delivery without skips in [Relay PR #35](https://github.com/beamfall/relay/pull/35) at `e19ea29` (CORE-3818).
