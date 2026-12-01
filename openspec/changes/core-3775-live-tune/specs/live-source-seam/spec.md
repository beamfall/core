## ADDED Requirements

### Requirement: Live tune

Core SHALL tune a live Media the session can see by resolving its locator through the Library's
live-source plugin at tune time, opening the origin through the egress gate, and packaging it with
FFmpeg read from stdin into a server-proxied live HLS stream authorized by a live stream token.
Core SHALL NOT store the resolved origin, and the origin URL and headers SHALL NOT appear in a
client response, a log line or an error string.

#### Scenario: Viewer tunes a channel

- **WHEN** a viewer asks for playback of a visible Live Source
- **THEN** core answers with a live HLS stream on the live stream route and the playlist has no end

#### Scenario: Origin failure

- **WHEN** the origin cannot be resolved or opened
- **THEN** core reports the Live Source unavailable without the origin address or the cause

### Requirement: Shared live sessions

Core SHALL run at most one FFmpeg session per Live Source and rendition, shared by every viewer,
and SHALL stop a session once its last viewer has made no request for the grace period. A
playlist request with a valid token after the session stopped SHALL tune again.

#### Scenario: Second viewer joins

- **WHEN** a second viewer tunes a Live Source that is already playing in the same rendition
- **THEN** core joins the running session and opens no second origin connection

#### Scenario: Idle session

- **WHEN** no viewer requests a session's playlist or segments for the grace period
- **THEN** core stops FFmpeg, closes the origin and removes the session's files

### Requirement: Concurrent tune limit

Core SHALL refuse to start a new live session with the typed reason `live-tune-limit` when the
Library already runs as many sessions as its provider's maximum concurrent tunes, and SHALL
always admit a viewer joining a running session.

#### Scenario: Over the limit

- **WHEN** a Library whose provider allows one tune is playing one Live Source and a viewer tunes another
- **THEN** core refuses the tune with `live-tune-limit`

### Requirement: Live engagement

Core SHALL record plays of a Live Source as live-context engagement with no position and no
duration, so they create no resume point and no Continue Watching entry.

#### Scenario: Live play is not resumable

- **WHEN** a viewer reports progress on a Live Source
- **THEN** the Live Source has no resume position and does not appear in Continue Watching
