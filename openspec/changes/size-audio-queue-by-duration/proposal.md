# Size the album bar by track length

## Why

The web player gives a short interlude and a long track the same amount of space. CORE-5229 asks for a visible sense of duration without losing the ability to select short tracks.

## What changes

- Carry known track lengths from the album listing through the existing web playback queue.
- Give longer tracks more space while keeping a minimum width for each button.
- Keep the current single slider when the row cannot fit every button.

## Impact

This changes the web audio stage only. It needs no new requests, server fields or stored settings. Playback order and the controls for seeking within a track stay the same.
