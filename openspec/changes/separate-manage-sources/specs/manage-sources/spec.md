## ADDED Requirements

### Requirement: Manage separates sources from file libraries

Manage SHALL offer separate searchable Libraries and Sources destinations. It SHALL group existing entries by plugin declarations and offer creation through the corresponding plugin setup forms. It SHALL retain the current authorization and host restrictions.

#### Scenario: A provider supplies a live lineup

- **WHEN** a manager opens Sources for a live-source plugin
- **THEN** the lineup appears once, outside the file library list, with a link to its source settings where permitted
- **AND** it offers no folder, file scan or preview clip controls

#### Scenario: Local media and optional downloads

- **WHEN** the server offers local file types and a remote feed with an optional download folder
- **THEN** local media appears in Libraries and the feed in Sources
- **AND** the feed needs no folder to be usable and audio-only media has no video clip control
