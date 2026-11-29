# Play multi-Part audio on one web player timeline

Ticket CORE-3011.

## Why

The web player opens the primary stream of a Version. When Core publishes a playable Part timeline, the web player can use it to play and navigate the full Media.

## What Changes

- Use the selected Version's Part timings and selectors from the [CORE-3636 contract](../core-3636-part-streaming/specs/media-versions/spec.md).
- Keep the transport, chapter navigation, sleep timer, resume, and progress reports on the Media timeline.
- Preload the next Part and carry the listener's speed and pitch preservation across handoffs. Complete playback at the final Part's end.
