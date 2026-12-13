# Two-layer playback session: a picture queue over a sound queue

Ticket: CORE-2233 (`queue:core:main`).

## Why

The owner wants to play a queue of picture Media (clips, one after another) over a running sound
queue, mute either one, and skip each one on its own. Today a client plays one queue at a time and
the session-control verbs (`skip-media`, `mute`, `seek`, `set-volume`) address a single stream.

## What changes

- Add `internal/playbacklayers`, a pure core model of a playback session with two layers. Each
  layer has its own queue, current entry, position, pause, volume, mute and repeat mode. It is the
  reference semantics for clients and for the layered wire described in `design.md`.
- Map the existing un-layered session-control verbs onto the model (`ApplyControl`) so the
  semantics are defined before any wire change: transport and mute act on the whole session;
  `skip-media`, `seek` and `set-volume` act on the focused layer.

## Non-goals

- No wire, GraphQL, `/v1` or contract change in this step. The layered wire in `design.md` needs
  an ADR (session and queue model, client-core contract, picture-only transcode) and a contract
  version before it is built.
- No store migration: the picture-layer queue is not persisted yet.
- No client player change yet; the web player slice follows the ADR.

## Failure modes

- A layer the person muted stays muted when the other layer ends; only the layer that was heard
  hands its audio to the survivor.
- Commands on an idle layer, an unknown layer, an empty queue, an out-of-range entry, a negative
  position or a volume outside 0 to 100 are refused without changing state.

## Acceptance evidence

`GOWORK=off go test ./internal/playbacklayers/` covers starting a picture layer over an audible
sound layer, independent next and previous, swap and mix, repeat modes, either queue ending with
the other still playing and heard, the Visual fallback, and the un-layered verb mapping.

## Rollback

Delete the package and this change. Nothing imports it and no data is written.
