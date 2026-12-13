# Design: two-layer playback session (CORE-2233)

## Model (built in this change)

A playback session has two layers, `picture` and `sound`. Each layer holds its own ordered queue of
entries, a current entry (or none), a position, pause, volume (0 to 100), mute and repeat mode
(`off`, `all`, `one`, the Play Queue's values). Rules, as implemented by `internal/playbacklayers`:

1. Starting a layer never asks and never stops the other layer, and it takes focus.
2. Starting the picture layer while the sound layer is heard starts the picture muted. Starting the
   sound layer while the picture layer plays mutes the picture layer's own sound.
3. Swap mutes the heard layer and unmutes the other; from a mix or with both muted, the focused
   layer becomes the heard one. Unmuting both mixes them.
4. Next and previous act on the named layer; un-layered next and previous act on the focused one.
   Next past the end wraps under repeat all and otherwise ends the layer. Previous on the first
   entry wraps under repeat all and otherwise restarts it. Repeat one only affects a natural end.
5. A layer that ends leaves the other playing, untouched, and gives it focus. When the ended layer
   was the heard one, the survivor is unmuted; a survivor the person muted while the ended layer
   was also muted stays muted.
6. The picture surface renders the picture layer's entry, else the Visual while the sound layer
   plays, else nothing.
7. Existing un-layered verbs: `pause`, `resume`, `stop`, `mute`, `unmute` act on the whole session
   (session mute keeps each layer's own mute for unmute to restore); `skip-media`, `seek`,
   `set-volume` act on the focused layer; other verbs are outside the layer model.

## Proposed wire (not built; needs an ADR and a contract version)

All additions are optional, so today's clients keep working and an absent layer means today's
behaviour.

- Enum `PlaybackLayer { PICTURE, SOUND }`.
- `controlSession` and `controlRendererSession`: optional `layer: PlaybackLayer` on `pause`,
  `resume`, `stop`, `skip-media`, `seek`, `set-volume`, `mute` and `unmute`; refused on other
  verbs as a misplaced argument. New verbs `focus-layer` (takes `layer`) and `swap-audible` (no
  arguments). `store.SessionControlArgs` gains `Layer string`; `SessionControlPayload` gains
  `layer` (`omitempty`); `/v1` playback control body gains the same optional `layer`.
- Play Queue: `playQueue(layer: PlaybackLayer = SOUND)` and an optional `layer` argument on every
  `queue*` mutation. The existing per-Profile queue is the `SOUND` layer. The `PICTURE` layer gets
  its own per-Profile queue, stored with a `layer` column on the queue tables (new migration,
  default `sound` for existing rows) and the same entry identity, shuffle and repeat rules.
- Reported playback: the Renderer Session observation gains `layers: [{ layer, mediaID,
  entryID, positionMs, paused, muted, volume }]` and `focusedLayer`. `playingMediaIDs` already
  carries both Media for reveal filtering.
- Picture-only transcode: a playback request flag `pictureOnly: Boolean` makes the server drop the
  audio track from the rendition (no audio decode or encode) when the picture layer is muted for a
  whole entry; unmuting reopens the stream with audio at the current position.

## Client behaviour (for the ADR)

The expanded player gets a next and previous control per layer plus a swap control; the compact
player's next and previous act on the focused layer. A picture entry ending with no next entry
returns the surface to the Visual without interrupting sound.
