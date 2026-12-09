## ADDED Requirements

### Requirement: Light sessions are bounded by a process cap

The server SHALL count every session that holds an FFmpeg process, including copied-video and
audio-only sessions, against a configured process cap and SHALL refuse or preempt before spawning
a process beyond it.

#### Scenario: Cap reached by copied-video sessions

- **WHEN** the process cap is 2 and two copied-video sessions are live
- **THEN** a third copied-video session is refused with transcode capacity and no process starts

### Requirement: Session egress is reserved against a budget

The server SHALL reserve each session's peak rung bandwidth against the configured egress budget
and SHALL NOT let reservations exceed 80% of it, except for degraded Watch Party admission.

#### Scenario: Second session would cross the ceiling

- **WHEN** one session is live and a second would raise reservations above 80% of the budget
- **THEN** the second is refused or preempts a lower-priority or idle session
