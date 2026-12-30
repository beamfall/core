## ADDED Requirements

### Requirement: Preview encoder inactivity is bounded

Generated preview work SHALL retire stalled encoder processes and descendants, release capacity and keep incomplete output unpublished. Progressing previews SHALL be allowed to exceed the idle interval. Playback preemption SHALL retain precedence.

#### Scenario: No encoding progress

- **WHEN** the encoder stalls beyond its inactivity budget
- **THEN** other background jobs can proceed and a later attempt can retry the preview

#### Scenario: Healthy long encode

- **WHEN** an encoder continues making progress within each idle interval
- **THEN** total elapsed time alone does not expire its idle budget
