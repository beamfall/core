## MODIFIED Requirements

### Requirement: Resume-eligible audio finishes on remaining time

The server SHALL mark audio made resume-eligible by its plugin played on an explicit finish. An ordinary report SHALL mark it played only for an unambiguous single-Part timeline, when it has reached the final chapter if present, at least 80% has played, and 30 seconds or less remain. Otherwise, the report SHALL keep the resume position. Audio without resume SHALL keep the 80% rule, and video SHALL keep the 95% rule.

#### Scenario: Long audiobook at 80%

- **WHEN** a Profile reports 16 hours into a 20-hour resume-eligible audio Media
- **THEN** the Media stays unplayed, keeps its position, and stays in Continue Watching

#### Scenario: Short final Part has yet to start

- **WHEN** a Profile reports ordinary progress at 580 seconds of a 600-second resume-eligible audio Media whose final Part starts at 590 seconds
- **THEN** the Media stays unplayed and keeps its position at 580 seconds

#### Scenario: Ordinary progress in the final Part

- **WHEN** a Profile reports ordinary progress at 595 seconds on the same timeline
- **THEN** the Media stays unplayed and keeps its position at 595 seconds

#### Scenario: Progress at the start of the final chapter

- **WHEN** a Profile reports ordinary progress at 590 seconds on a 600-second single-Part timeline whose final chapter starts at 590 seconds
- **THEN** the Media is marked played, counts one play, and its resume position is cleared

#### Scenario: Book end

- **WHEN** a Profile reports progress with 20 seconds remaining in long, single-file resume-eligible audio with no chapter boundaries
- **THEN** it is marked played, counts one play, and its resume position is cleared

#### Scenario: Final boundary unavailable

- **WHEN** the catalog lacks final boundary timing or the report cannot identify which Version is playing
- **THEN** ordinary progress keeps the resume position and leaves unplayed Media unplayed

#### Scenario: Explicit completion

- **WHEN** a Profile reports `finished: true` at the end of the Media
- **THEN** the Media is marked played and its resume position is cleared even if the server cannot establish the final boundary

#### Scenario: Music unchanged

- **WHEN** audio that is not resume-eligible is reported at 80%
- **THEN** it is marked played

#### Scenario: Video unchanged

- **WHEN** video is reported at 95%
- **THEN** the Media is marked played
