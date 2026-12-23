## ADDED Requirements
### Requirement: Alternative video files
The Viewer SHALL group visible standalone videos with matching title, release year and corroborating metadata (a matching synopsis or, for duration-only summaries, matching certification and audience score) in local and merged library grids, retaining each distinct file as a playback option.
#### Scenario: Multiple versions in one library
- **WHEN** a library contains a long and a short file with the same identifying metadata
- **THEN** the longer file represents the card and both runtimes are offered with their own playable identities
#### Scenario: Ambiguous match
- **WHEN** release years or available identifying metadata disagree, or an item belongs to a sequence
- **THEN** the Viewer does not combine different files by title alone
