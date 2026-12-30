## ADDED Requirements

### Requirement: Long cold opens require corroboration

The detector SHALL preserve trusted early openings. A bounded longer prefix search of a limited set of ordered siblings SHALL require matching boundaries from two distinct siblings above the existing confidence floor. The opening MUST extend beyond the initial window and end before the extended cutoff. Playback preemption, suppression, manual markers and runtime bounds SHALL apply.

#### Scenario: Late theme recurs

- **WHEN** two distinct sibling comparisons independently locate the same complete opening after a long cold open
- **THEN** the detector can offer the opening without skipping the preceding scene

#### Scenario: Only one sibling matches

- **WHEN** an otherwise missing late opening appears in just one comparison
- **THEN** the detector does not create a late skip
