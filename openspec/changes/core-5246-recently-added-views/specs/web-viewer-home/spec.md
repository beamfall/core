## ADDED Requirements

### Requirement: Select a Recently Added display for listening libraries

The web Viewer SHALL offer List and Artwork displays on library-scoped Recently Added sections for Music and Podcasts. When the library has no saved display choice, these sections SHALL show the List display. The browser SHALL remember a choice per library without changing other library view preferences.

#### Scenario: Review new podcast episodes

- **WHEN** a Profile views Podcasts in List display
- **THEN** the compact rows retain the show links and their available new-item counts

#### Scenario: Play a newly added song

- **WHEN** a Profile views Music in List display
- **THEN** individual songs have Play controls and link to their albums when a container is available
- **AND** choosing Artwork restores the grouped artwork shelf
