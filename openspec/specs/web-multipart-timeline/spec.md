# web-multipart-timeline Specification

## Purpose

How the web player presents a multi-Part audio Version as one continuous timeline for transport, chapters, sleep and progress.

## Requirements

### Requirement: Web playback uses a single timeline for playable audio Parts

For an audio Version with direct-play Part timings and selectors, the web player SHALL use the selected Version's exact Part offsets and durations for transport, chapters, sleep, and progress. It SHALL map Media positions to Part-local seeks and retain the existing primary stream path when the server withholds Part timings.

#### Scenario: Resume in Part 3 and seek back to Part 2

- **WHEN** the saved position falls in Part 3 and the listener selects a chapter in Part 2
- **THEN** playback opens Part 3 at its local offset and the chapter selection opens Part 2 at its local offset
- **AND** the scrubber and progress reports use Media-wide positions

### Requirement: Web playback hands off between preloaded Parts

The web player SHALL preload the next Part and start it at the current speed and pitch preservation when the active Part ends. It SHALL allow end-of-item navigation at the end of the final Part.

#### Scenario: Part ends at 1.5x with a chapter timer armed

- **WHEN** a Part ends at 1.5x and the selected chapter ends inside a later Part
- **THEN** the next Part starts at 1.5x with the same pitch preservation and no finish report
- **AND** the sleep timer pauses playback at the selected chapter's end

### Requirement: Web playback reports completion from the active Part

The web player SHALL report playback finished at final-Part EOF or when playback pauses, stops, or the page unloads with 30 seconds or less remaining in the active final Part. Reports SHALL use the selected Version's playback duration and floor Media-wide positions to whole seconds.

#### Scenario: EOF of a primary-only multipart fallback

- **WHEN** the primary stream ends without a playable multipart timeline
- **THEN** the player sends ordinary progress at the primary stream's EOF
