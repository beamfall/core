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
- **THEN** the timeline runs the primary Part's own duration

### Requirement: Undeliverable Parts keep the primary-only answer

When Parts are not delivered, playbackInfo SHALL answer for the primary Part alone: a timeline and
token lifetime from the primary file's own runtime (never the whole book's runtime the Media row
records), `parts[]` without timing, and a grant bound to the primary file that the Part route
refuses. When the primary's runtime is unknown, the timeline SHALL report it unknown and the book
runtime SHALL only bound the token lifetime.

#### Scenario: Book with an unplayable later Part

- **WHEN** a two-Part book of one-hour Parts records two hours on its Media row and Part 2 cannot
  direct-play
- **THEN** the timeline runs one hour and the token outlives it by twice that, not by four hours

#### Scenario: Primary file goes missing

- **WHEN** the primary Part's file is marked missing after the primary-only grant was issued
- **THEN** the stream URL answers 404 and never serves a later Part

#### Scenario: A multipart audio Version loses a file

- **WHEN** the selected audio Version has fewer available files than catalogued Parts
- **THEN** the response includes the available Part descriptors without timing, even if only one is available
- **AND** it provides a primary-only grant so clients can recognize the incomplete Version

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
about the file, and an unknown runtime SHALL withhold Parts. A request waiting on a probe whose
leading request ended SHALL probe again; every request waiting on a probe whose file changed SHALL
end with the runtime unknown. A request that ends SHALL stop scheduling probes and return only
after the probes it started have exited.

#### Scenario: Leader canceled mid-probe

- **WHEN** the request leading a shared probe is canceled while another request waits on it
- **THEN** the waiting request probes again and receives the real runtime, and no zero is cached

#### Scenario: Part replaced mid-probe

- **WHEN** a Part's file is replaced while three requests share its probe
- **THEN** all three withhold Parts after that one probe, and none probes the replaced file again
