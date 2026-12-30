## ADDED Requirements

### Requirement: Recoverable detection sweep
A sweep SHALL retry a failed item once on a later claim before advancing, distinguish failure from a completed no-match, preserve protected markers, and report failure counts without paths or raw decoder messages.

#### Scenario: Transient read
- **WHEN** a probe fails once and succeeds on retry
- **THEN** the sweep records a recovery and continues without counting a permanent failure

#### Scenario: Persistent failure
- **WHEN** a probe fails on both attempts
- **THEN** the sweep reports a failure category and continues to later items

#### Scenario: Interrupted retry
- **WHEN** playback interrupts the retry
- **THEN** its attempt stays pending and no later item is skipped
