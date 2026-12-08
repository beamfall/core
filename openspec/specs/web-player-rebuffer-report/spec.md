# web-player-rebuffer-report Specification

## Purpose

Let the server build stall incidents for web sessions from measured rebuffer time instead of
inferring them from position progress. The embedded web player measures the time it spends
rebuffering during playback and sends it as `rebufferMS` with every playback report.

## Requirements

### Requirement: The web player reports rebuffer time on every progress report

The embedded web player SHALL send `rebufferMS` with every `reportPlayback`, including 0. It SHALL
be the whole milliseconds the player spent rebuffering since its previous accepted report, capped
at 3600000.

#### Scenario: Playback without a stall

- **WHEN** the web player reports progress after playing without rebuffering
- **THEN** the report carries `rebufferMS` of 0

#### Scenario: Playback stalls

- **WHEN** the media element waits for data for 4 seconds during playback and then plays again
- **THEN** the next report carries `rebufferMS` of 4000

### Requirement: Seeks, pauses and startup are not counted as rebuffering

The web player SHALL NOT count as rebuffering the buffering that follows a seek until playback can
resume, the time the viewer has playback paused, or the buffering before a play's first frame
plays.

#### Scenario: Viewer seeks

- **WHEN** the viewer seeks and the media element waits for data at the new position
- **THEN** the waiting time is not added to `rebufferMS`

#### Scenario: Viewer pauses during a stall

- **WHEN** the media element is waiting for data and the viewer pauses
- **THEN** the stall stops counting at the pause

### Requirement: Rebuffer time survives a failed report

The web player SHALL reset its rebuffer count only when the server accepts a report. Rebuffer time
carried by a report that fails SHALL be included in the next report.

#### Scenario: A report fails

- **WHEN** a report carrying 3000 ms of rebuffering fails and the player then rebuffers 1000 ms more
- **THEN** the next report carries `rebufferMS` of 4000
