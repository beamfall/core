# Listening playback preferences

[Fixtures](fixtures.json) publish the per-profile keys, values, defaults and rewind examples.
These keys use the existing client preference transport. A client that does not recognize a key
can ignore it.

Resolve the skip directions independently. A valid direction value wins. An explicit `default`
uses the Media default. An unset or invalid direction falls back to a valid legacy symmetric
value, then the Media default. A valid existing collection override takes precedence over both
directions. Each direction can return to the Media default without removing the legacy value
older clients use.

The player uses the resumable-audio defaults when the playback timeline advertises
`resumableAudio`. Core sets it for audio whose owning plugin declares resume support.

Smart rewind is enabled unless the profile value is `off`. Clients apply it only to resumable
audio, using elapsed time since pause. For a fresh resume from the advertised position, the
optional `pausedForMS` timeline field gives the elapsed milliseconds since the server received
the pause, clamped to zero. When that field is absent, the player uses the saved position.
`pausedAtMS` still carries the pausing client's Unix timestamp for compatibility.
An explicit start position takes precedence. For an already-open item, the player measures
elapsed time locally. Seek on the full item's timeline and clamp to zero.

## Playback speed

The `speed` section publishes the keys. A speed is a decimal from 0.5 to 3. Resolve the first
valid value in this order: the media key `playback.speed.media.<encodeURIComponent(mediaID)>`,
the container key `playback.speed.container.<encodeURIComponent(containerID)>`,
`playback.speed-default`, then 1. A malformed or out-of-range value counts as unset. A key past
200 characters is not written. Each `speed.cases` entry gives the stored preferences and the
resolved speed.

A player with a container switch moves the value between the two keys: on writes it to the
container key and clears the media key, off writes it to the media key and clears the container
key. With no switch on, a chosen speed goes to the media key.
