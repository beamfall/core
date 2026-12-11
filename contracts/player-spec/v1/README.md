# Player Spec v1

A plugin declares how the player looks for its media (ADR-0246). Core validates the
declaration and resolves it into a `ResolvedPlayerSpec` for every play. Clients render
that spec and keep ownership of focus, accessibility, safety and system integration.
This folder holds the shared truth. Core, every client and the plugin SDK must agree
with it byte for byte.

| File | What it is |
|---|---|
| `schema.json` | JSON Schema (2020-12) for a declared spec: the closed vocabularies, the §3.3 bounds and the `playerspec-*` capability IDs. It is generated from `internal/playerspec`. |
| `presets.json` | The four host presets (`video`, `audio-track`, `audio-long-form`, `live`) with `presetsVersion`. It is byte-identical to the copy core embeds. Clients compile it in for servers that send no `playerSpec`. |
| `vectors-resolution.json` | Validation vectors (accepted IDs plus diagnostics, including every §4.4 negative case), resolution vectors (`Input` → `Result`, including the fault-injection fallbacks), RFC 8785 canonicalization vectors, and digest vectors. |
| `vectors-render.json` | Render vectors: a resolver `input`, the resolved `spec`, `clientFacts`, and the `expect` render model (rows, folding, tabs, focus, input map, invariants). |

## Regenerating

The schema and presets come from core. The vector inputs are written by hand. The
`expect` blocks are core output.

```sh
GOWORK=off go test ./internal/playerspec -run Contract -update            # schema.json, presets.json
GOWORK=off go test ./internal/conformance -run PlayerSpec -update-player-spec  # expect blocks
```

A rewritten expect block is a changed contract. Review its diff line by line before
you commit it. `internal/conformance/player_spec_vectors_test.go` runs every vector
without the flag. It also requires the named §4.4 negative vectors to be present,
and it checks a hand-written TV long-form golden that `-update` cannot rewrite.

## Validation (ADR-0246 §3)

A spec is either accepted whole or rejected with diagnostics. Rejection is fail-closed:
any of these rejects the spec:

- an unknown field or value;
- a value out of bounds;
- speed steps without 1;
- a control whose option is not offered;
- an empty primary row, or a primary row with no room for `play-pause`;
- `horizontal: none` together with `vertical: none`;
- a `more` entry that impersonates a host action, or an undeclared action, or more than 4 actions;
- an `appliesTo` outside the plugin's declared kinds or classes;
- an unknown `extends`;
- an invalid or duplicate `id`;
- two specs with the same selector and specificity;
- a `requiredCapabilities` entry that the spec does not use under every base it can resolve over.

A spec whose `schemaVersion` is newer than 1 is ignored with a warning, and the
plugin's other specs still load.

## Resolution (ADR-0246 §4.2)

1. **Select.** Only `Bundled` and `Trusted` plugins shape the player. Pick the most
   specific spec whose `appliesTo` matches: kind plus class beats kind alone, which
   beats a spec with no selector. If the plugin has no matching spec, use the
   stream-shape preset: `video` when the stream has video, else `audio-track`.
2. **Library layer.** A preset pin replaces the plugin layer. A `specId` pin selects
   that spec, and a missing one is ignored with `pinned-spec-missing`. The library's
   skip, speed and autoplay overrides apply.
3. **User layer.** The user's skip, speed, autoplay-next and auto-skip-intro settings
   apply. The legacy skip interval applies only on the `video` stage. Offline packs
   leave this layer out.
4. **Clamp** to the §3.3 bounds. Out-of-range overrides are clamped, never rejected.
   Speed steps always include 1, and the step farthest from 1 is dropped first. With
   audio description selected, the speed default is 1.
5. **Policy.** A managed Profile without autoplay turns autoplay off and raises the
   countdown to its floor (10 seconds by default). `auto-skip` becomes `offer-skip`
   unless the user consented, and that consent covers the intro only. The
   still-watching prompt is on when autoplay is on and either the stage is `video`
   or the plugin or library chose autoplay.
6. **Capability filter** against the client's `renderingCapabilities`. Omitting the
   list skips this step. An empty list keeps only the guarantees. If a declared
   spec's `requiredCapabilities` are missing, the result carries a `refusal`
   (`missing-rendering-capability`, with the IDs sorted). Unsupported options are set
   to `offered: false`, and their controls drop with them. An unsupported scalar
   falls back to the stream preset's value if the client supports it, then to
   `none`.
7. **Static predicates.** A `when` with a static value is either kept or dropped.
   Without chapters, the chapter surfaces drop. Quality needs video, and version
   needs multiple versions.
8. **Finish.** Apply the guarantees: `play-pause` is centred in the primary row;
   `audio-subtitles` and the `audio`/`subtitles` tabs appear whenever there are
   subtitles, audio description or multiple audio tracks; the tabs are never empty.
   Then set `schemaVersion`, `ref` and `ref.digest`.

The resolver never fails. If any error or panic happens in steps 1 to 7, it returns
the stream-shape preset after steps 4, 5 and 8, with `fallback: true` and a
`resolver-fallback` warning. The `faultStep` vectors pin this behaviour.

Merging: objects deep-merge and arrays replace. The order is preset ← plugin ← library ← user.

## Digest (ADR-0246 §4.3)

`ref` is `{pluginId, specId, pluginVersion, presetsVersion, digest}`. `digest` is the
lowercase hex SHA-256 of the RFC 8785 (JCS) canonical JSON of the resolved spec with
the `ref` member removed. Keys are sorted by UTF-16 code unit. Numbers use the
ECMAScript shortest form. Strings escape only `"`, `\` and control characters. Two
specs that render the same have the same digest, whichever plugin or version
produced them.

## Rendering (ADR-0246 §6)

`Render(spec, clientFacts)` is the reference renderer. Clients must match its output.
It enforces these invariants:

- `play-pause` is in the primary row and has initial focus;
- the position is always shown;
- exit is never rebindable;
- the visualizer never auto-starts, and it hides under reduce motion;
- lyrics hide when there are no lyrics, and chapters hide when there are no chapters;
- a secondary row longer than 8 folds into `more`;
- on a stream that is not seekable, horizontal input falls back to revealing the chrome;
- a seekable stream is seekable through the focused scrubber. The scrubber scrubs on
  Left/Right whatever `horizontal` says, except under `skip-interval-scrubber`: there
  Left/Right on the focused scrubber skip by `skip`, and Select on it enters scrub
  mode, where Left/Right scrub. Rewind and fast-forward skip too.

`vertical: default` sends Down (chrome hidden) to `open-sheet`, the info sheet.
`vertical: queue` sends it to `open-queue`, the queue / Up Next. Both send Up to
`focus-controls`.

## Presets

Each preset reproduces the behaviour clients shipped before Player Spec, so a server
that sends no `playerSpec` changes nothing (ADR-0246 §4.3). Where clients differed,
the preset takes the majority and offers an option rather than drop it; a client that
does not declare the option's capability filters it out.

- `video`: on-screen ±10 s skip around play/pause, speed, and a sleep timer with
  end-of-item and end-of-chapter. Android and the web viewer had no video sleep timer.
- `audio-track`: previous, play/pause and next on screen, Left/Right scrubs, and
  speed, sleep timer, chapters and a playback tab. tvOS had no on-screen
  previous/next for audio.
- `audio-long-form` (presets 1.2.0): Left/Right skip 15/30 s with the chrome hidden,
  and Down opens the queue, as the tvOS audio stage did for podcasts and audiobooks.
  The podcasts plugin's own spec sets `horizontal: skip-interval-scrubber`, so its
  Left/Right also skip while the scrubber is focused (owner decision 2026-12-09).
  Audiobooks keep `skip-interval`, so their focused scrubber scrubs.
- An audiobook with no spec gets `audio-track`, because stream-shape selection looks
  only at video. Its 15/30 s skips need a server that sends `audio-long-form`.
- Trim silence stays off: only the web viewer's listening stage and a tvOS
  preference had it.

`key-tempo.offered` means the option is permitted, not that it shows. A client shows
Key & Tempo only when the server sends adjustment ranges for the item, as every
client did before Player Spec.

## Versioning

Presets 1.2.0 and rendering-capability vocabulary 1.2.0 add `inputs.horizontal:
skip-interval-scrubber` and `inputs.vertical: queue` (capability IDs
`playerspec-horizontal-skip-interval-scrubber` and `playerspec-vertical-queue`), the
render action `open-queue`, and set `audio-long-form` to `vertical: queue`. A client
that does not know a new value takes its compiled preset's value for that field
(§3.4): an older client keeps `skip-interval` and Down opens the sheet.


- **Additive changes** bump `presetsVersion`, or the rendering-capability vocabulary
  minor version. Examples: a new preset value, or a new capability ID that old
  clients can ignore. Old clients filter out what they do not declare.
- **Breaking changes** bump `schemaVersion`. Examples: a removed or renamed field or
  value, or changed resolution semantics. Old servers then ignore new specs (§3.4)
  rather than misrender them.
- Every change regenerates these files in the same commit as the Go change. It also
  bumps the client-core wire if `playbackInfo.playerSpec` changes shape, and it
  refreshes each consumer's vendored copy before core pins the new version.

## Contract decisions (CORE-3897)

Clients building against ADR-0246 found three gaps. Core decided each one as follows.

### 1. Telling whether a server sends `playerSpec`

`serverInfo` does not advertise a wire version or a Player Spec schema version. The
gate is the presence of `playerSpec` in the playback info response:

- Playback info is a JSON endpoint (`POST /api/playback-info`), not a GraphQL
  selection. A client sends one request shape to every server. A server older than
  client-core-wire 3.24.0 leaves the key out, and nothing is rejected.
- Every server from 3.24.0 sends `playerSpec`, never null, on every response. The
  resolver falls back to the stream-shape preset rather than fail.
  `internal/playback/player_spec_test.go` (`TestInfoAlwaysCarriesAPlayerSpec`) pins
  this, an unknown item included.
- So a missing `playerSpec` means a pre-spec server, and the client renders its
  compiled stream-shape preset (`video` if the stream has video, else
  `audio-track`). `schemaVersion` and `ref.presetsVersion` inside the spec say
  which spec and presets the server speaks. A client does not need anything else.

A version advert would not help. A pre-spec server sends no plugin spec under any
gate, so the client would still use the stream-shape preset. On such a server, an
audiobook or podcast loses the speed and sleep controls of `audio-long-form`, as
ADR-0246 §4.3 accepts. Do not guess a preset from `mediaClass` to win them back:
that is the client-side guess the ADR removes.

### 2. `stillWatchingPrompt` is a resolution output

`queue.stillWatchingPrompt` exists only in `ResolvedPlayerSpec`. It is a step 5
policy result, not a declared field, so `presets.json` and plugin specs never carry
it. The validator rejects it in a declared spec as an unknown field.

A client that renders a compiled preset because the server sent no `playerSpec`
sets it with the same rule core uses for a preset:

```
stillWatchingPrompt = queue.autoplayNext && stage == "video"
```

Audio is exempt here because the autoplay came from the host preset, not from a
plugin or library. The client then re-checks its managed Profile policy, as it does
for a server-sent spec. `TestStillWatchingPromptIsAResolutionOutput` in
`internal/playerspec` pins the rule against the resolver.

### 3. The next block carries the next item's spec

From client-core-wire 3.29.0, `next.playerSpec` holds the next item's own
`ResolvedPlayerSpec`. Core resolves it from the next decision's facts, under the same
request's rendering capabilities and Profile, just as `playerSpec` is resolved for the
main item. This amends the ADR-0246 §4.3 bullet that gave the next block no spec. The
next item still gets a fresh resolution when its play starts. What changes is the
handoff: a gapless or auto-advanced switch to an item of another shape, such as a
podcast after a music track, renders the next item's transport at once.

- At the handoff, render `next.playerSpec`. When the next item's own playback info
  arrives, switch to its `playerSpec` if `ref.digest` differs. The facts are the same,
  so the digest usually matches.
- A 3.24.0 to 3.28.x server sends `playerSpec` but no `next.playerSpec`. Before the
  handoff there, the client calls `POST /api/player-spec/resolve` with
  `next.mediaID`. That call opens no session and uses catalog facts. If it fails, the
  client keeps the current spec until the next item's playback info arrives.
- `TestInfoResolvesTheNextItemsOwnPlayerSpec` in `internal/playback` pins this.
