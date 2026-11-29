## ADDED Requirements

### Requirement: The direct route streams a Part by its selector

The direct byte route SHALL serve `/api/media/direct/{token}/parts/{selector}` as the bytes of the
Part the selector names, with Range support, after authorising the token exactly as for the primary
direct stream. It SHALL answer 404, serving no bytes, when the selector is unknown, malformed,
expired, signed for another Profile, or names another Media, another Version or a Part that is not
a live file of the granted Version.

#### Scenario: Later Part of a book

- **WHEN** a client appends `/parts/` and Part 3's selector to its direct stream URL
- **THEN** the route serves Part 3's bytes, and a Range request is answered with 206

#### Scenario: Cross-Media selector

- **WHEN** the selector was minted for another Media
- **THEN** the route answers 404 and serves no bytes

### Requirement: The Part route serves only flagged, bound, contained files

The Part route SHALL refuse a Part when the grant does not carry the signed `parts` flag, when it
does not bind the negotiated Version's primary file, when the Library is encrypted, or when the
Part's path does not resolve inside a Library root without leaving it.

#### Scenario: Grant without the parts flag

- **WHEN** the token's grant binds the Version's primary file but does not carry the `parts` flag
- **THEN** the route serves the primary stream but answers 404 for every Part

#### Scenario: Book directory swapped for a link

- **WHEN** the directory holding a Part is replaced by a link to a directory outside the Library
- **THEN** the route refuses the Part and serves no bytes from the link's target

### Requirement: Parts are delivered only when provably direct-playable

playbackInfo SHALL deliver Parts (the grant's `parts` flag and each Part's timing) only on a
direct-play decision in an unencrypted Library, with no selected subtitle track on a video item,
when every Part's runtime is known and every later Part's own recorded stream inventory passes the
primary's direct-play policy, bitrate judged on the Part's fractional runtime.

#### Scenario: Later Part in a codec the client cannot play

- **WHEN** Part 3 is FLAC and the client declares only MP3
- **THEN** the decision stays direct-play of the primary, and no Part carries timing

#### Scenario: Later Part without its own stream inventory

- **WHEN** Part 2 has no recorded streams
- **THEN** it is not judged on the primary's codec, and no Part carries timing

#### Scenario: Transcode

- **WHEN** no Part direct-plays and the Version transcodes
- **THEN** the timeline keeps the primary's duration

### Requirement: Undeliverable Parts keep the primary-only answer

When Parts are not delivered, playbackInfo SHALL answer as before Parts were streamed: the
primary's timeline and token lifetime, `parts[]` without timing, and a grant the Part route
refuses.

#### Scenario: Selected subtitle on a video item

- **WHEN** a two-Part video is requested with a subtitle track selected
- **THEN** no Part carries timing and the Part route answers 404

### Requirement: playbackInfo times delivered Parts on one timeline

When Parts are delivered, each `parts[]` entry SHALL carry `durationSeconds`, the Part's runtime
in seconds rounded to the millisecond, and `startSeconds`, the sum of the earlier Parts'
durations, and the timeline `durationSeconds`, the direct stream token and the selectors SHALL run
the summed runtime.

#### Scenario: Three-Part book

- **WHEN** the Parts run 1801.25, 1799.5 and 912.125 seconds
- **THEN** their `startSeconds` are 0, 1801.25 and 3600.75

#### Scenario: Grant outlives the whole book

- **WHEN** the Parts run 4512.875 seconds in total
- **THEN** the timeline `durationSeconds` is 4513 and the last Part still plays two hours after
  playbackInfo

### Requirement: Part runtime probes never publish an unknown as zero

A Part runtime probe whose request ended, or whose file changed while it ran, SHALL publish nothing
about the file: a request still waiting on it SHALL probe again, and an unknown runtime SHALL
withhold Parts. A request that ends SHALL stop scheduling probes and return only after the probes
it started have exited.

#### Scenario: Leader canceled mid-probe

- **WHEN** the request leading a shared probe is canceled while another request waits on it
- **THEN** the waiting request probes again and receives the real runtime, and no zero is cached
