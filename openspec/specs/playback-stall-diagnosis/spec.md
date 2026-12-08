# playback-stall-diagnosis Specification

## Purpose

Explain to an operator why a playback session stalled. The server keeps a bounded, local-only
timeline of playback samples, detects stall incidents from client stall reports or position
deltas, and ranks likely server-side causes with confidence, evidence and fixes, falling back to
the network or device when nothing on the server stands out.

## Requirements

### Requirement: Client rebuffer reports feed incidents

The server SHALL record a stall incident with source `client` when a `reportPlayback` carries a
positive `rebufferMS`, ending at that report. A client-reported incident SHALL need at least 3
seconds of lost playback.

#### Scenario: Client reports rebuffering

- **WHEN** a client's `reportPlayback` carries `rebufferMS` of 4000
- **THEN** an incident with source `client` and 4 seconds lost ends at that report

### Requirement: Stalls are inferred from position reports

For a stream whose client has never sent `rebufferMS`, the server SHALL infer a stalled interval
when consecutive position reports advance by less than 0.6 of the wall time between them. Stalled
intervals of one stream closer than 60 seconds SHALL merge into one incident with source
`inferred`, which SHALL need at least 15 seconds of lost playback.

#### Scenario: Position stops advancing

- **WHEN** a client that never sends `rebufferMS` reports the same position twice 20 seconds apart while playing
- **THEN** an incident with source `inferred` and 20 seconds lost is detected

### Requirement: Inference skips intervals that are not stalls

Inference SHALL ignore intervals where either report is paused, intervals shorter than 5 seconds
or longer than 90 seconds, the first 30 seconds of a play, the 15 seconds after a seek, and seeks
themselves: a position jump backwards by more than 5 seconds or forwards by more than three times
the interval.

#### Scenario: Paused, starting or seeking

- **WHEN** the position stands still because the viewer paused, the play began less than 30 seconds earlier, or the viewer seeked
- **THEN** no incident is detected for that interval

### Requirement: Stall causes are ranked

The server SHALL analyse an incident against the samples from 5 minutes before it to 2 minutes
after it and SHALL return findings from the closed cause vocabulary `transcode-slow`,
`cpu-saturated`, `upload-saturated`, `bitrate-over-path`, `server-unavailable`, `server-slow` and
`client`, ordered by confidence.

#### Scenario: Slow transcode

- **WHEN** the stalled stream was transcoding at under real time with less than 10 seconds encoded ahead
- **THEN** the top finding is `transcode-slow`

#### Scenario: Upload full for a remote viewer

- **WHEN** a remote viewer stalled while the server's sent rate was at least 85% of the upload capacity
- **THEN** an `upload-saturated` finding is returned, with lower confidence when the capacity is estimated from the peak seen

### Requirement: Findings carry evidence and fixes

Each finding SHALL carry its evidence as closed keys with numeric values and its fixes as closed
codes, so that clients localize them.

#### Scenario: Evidence of a slow transcode

- **WHEN** a `transcode-slow` finding is returned
- **THEN** it carries the `encode-speed` and `encode-lead-seconds` evidence and at least one fix code

### Requirement: Client fallback finding

When no server-side finding reaches a confidence of 0.45 the analysis SHALL add a `client` finding
whose confidence is unknown.

#### Scenario: Nothing on the server explains it

- **WHEN** no server-side signal reaches a confidence of 0.45
- **THEN** the analysis returns a `client` finding with unknown confidence

### Requirement: Stall sampling is bounded and local

Stall sampling SHALL hold its samples, reports and incidents in memory only, bounded by a
retention window and fixed count limits, and SHALL NOT send any of it off the server. It SHALL be
on by default with a 15-second interval and a 6-hour retention, configurable through
`BEAMFALL_STALL_DIAGNOSIS_INTERVAL` and `BEAMFALL_STALL_DIAGNOSIS_RETENTION`, and SHALL record
nothing when `BEAMFALL_STALL_DIAGNOSIS` is `off`.

#### Scenario: Sampling turned off

- **WHEN** the server starts with `BEAMFALL_STALL_DIAGNOSIS=off`
- **THEN** no samples or reports are recorded and `playbackStalls` reports `enabled: false` with no incidents

#### Scenario: Retention passes

- **WHEN** a sample is older than the retention window
- **THEN** it is dropped and no longer contributes to detection or analysis

### Requirement: Admins read stall incidents and analyses

The Graph API SHALL expose `playbackStalls` and `playbackStallAnalysis` to an Admin Session only.
`playbackStalls` SHALL return whether sampling is on, its interval and retention, and the most
recent incidents, newest first. `playbackStallAnalysis` SHALL accept an `incidentID`, or a
`sessionID` with an `at` time, and return the incident and its findings. A Media title SHALL be
suppressed when the Media is outside the operator's visibility.

#### Scenario: Non-admin caller

- **WHEN** a session without an Admin Session asks for `playbackStalls`
- **THEN** the request is refused

#### Scenario: Analysis of a session at a time

- **WHEN** an admin asks for the analysis of a session at a time no incident covers
- **THEN** the minute before that time is analysed and returned with source `operator`

### Requirement: The Console renders stall diagnosis

The Console SHALL list recent stall incidents and render the analysis of a chosen incident,
with every label, cause, evidence key and fix in EN and fr-CA.

#### Scenario: Admin opens an incident

- **WHEN** an admin opens Console > Monitor > Playback stalls and chooses an incident
- **THEN** its findings render with localized causes, evidence and fixes
