## ADDED Requirements

### Requirement: Home offers a later video while the current video can be resumed

The video-scoped `next-up` Source SHALL scan forward from the last resumable video in the visible ordered group, using the same resume eligibility as Continue Watching. It SHALL offer the first later eligible unwatched video in play order, across ordered sibling containers when needed. When the resume position cannot be located in that group, the Source SHALL leave the group suppressed. Audio-scoped and unscoped reads SHALL retain their existing selection rules.

#### Scenario: The viewer pauses an episode

- **WHEN** a viewer has a resumable episode and a later eligible unwatched episode of the same show
- **THEN** Continue Watching keeps the paused episode and Up Next offers the later episode

#### Scenario: The viewer pauses near the end of a season

- **WHEN** the last resumable episode has no eligible successor in its season
- **THEN** Up Next offers the first eligible unwatched episode from a later ordered season when available
