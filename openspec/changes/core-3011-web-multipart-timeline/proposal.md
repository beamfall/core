# Play multi-Part audio on one web player timeline

Ticket CORE-3011.

## Why

The web player opens the primary stream of a Version. When Core publishes a playable Part timeline, the web player can use it to play and navigate the full Media.

## What Changes

- Use the selected Version's Part timings and selectors from the [CORE-3636 contract](../core-3636-part-streaming/specs/media-versions/spec.md).
- Keep the transport, chapter navigation, sleep timer, resume, and progress reports on the Media timeline.
- Preload the next Part and carry the listener's speed and pitch preservation across handoffs.
- Report completion at final-Part EOF or when the player pauses or closes with 30 seconds or less remaining in that Part. The server preserves resumable multipart audio on ordinary progress reports because catalog and playback Part boundaries can differ.
- A Version with missing audio Parts uses the existing untimed `parts` descriptors in the [published client-core wire artifact](../../../internal/conformance/wire-contract-v3.7.0.json), listed in the [contract registry](../../../contracts/registry.json).
