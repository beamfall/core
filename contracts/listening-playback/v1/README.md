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
