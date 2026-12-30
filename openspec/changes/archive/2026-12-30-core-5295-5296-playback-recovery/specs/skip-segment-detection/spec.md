## ADDED Requirements

### Requirement: Title chapters respect position

For enabled video libraries the detector SHALL recognize explicit title sequence labels with valid bounds. It SHALL respect manual edits, suppressions and existing specific chapter cues. It SHALL NOT guess timings based on a neighboring file.

#### Scenario: Opening and closing title cues

- **WHEN** a short chapter named Title Sequence occurs wholly in the first half, or a short End Titles chapter occurs wholly in the second half
- **THEN** the detector uses the authored chapter bounds for intro or credits respectively

#### Scenario: Ambiguous chapter label

- **WHEN** a generic title sequence crosses the midpoint, lacks usable bounds, or is part of a longer sentence
- **THEN** that label supplies no skip range
