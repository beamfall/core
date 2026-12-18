## ADDED Requirements

### Requirement: Library entry points
The viewer SHALL keep the active tab visible on direct navigation and offer a library-appropriate entry point using only items authorized for the current view. The viewer SHALL retain the existing playback routes, declared sections, and empty and restricted states.

#### Scenario: A listener opens a collection
- **WHEN** the library offers stations and recent items
- **THEN** playback is reachable without navigating through a full list of station settings
- **AND** the complete station controls remain available

#### Scenario: A viewer follows a link on a narrow display
- **WHEN** the selected library tab lies outside the visible row
- **THEN** the row reveals the selected tab without scrolling the surrounding page

#### Scenario: A host switches between the songbook and show controls
- **WHEN** the host opens a karaoke library
- **THEN** the search and show controls are available without starting playback automatically

#### Scenario: A section has no suitable items
- **WHEN** all items are restricted or the section is empty
- **THEN** no featured playback action appears for those items
