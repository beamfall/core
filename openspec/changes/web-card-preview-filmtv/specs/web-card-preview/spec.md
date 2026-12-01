## ADDED Requirements

### Requirement: Film and TV cards never preview on the web

The web Viewer browse card SHALL start a hover or keyboard-focus preview clip only for Media
whose Library is listed in the navigation manifest with a plugin other than `filmtv`. A card
whose Library uses `filmtv`, or whose Library the manifest does not resolve, SHALL keep its
artwork and SHALL NOT request preview info.

#### Scenario: Hovering a film card

- **WHEN** a pointer rests on a card for Media from a `filmtv` Library for longer than the dwell
- **THEN** the card keeps its artwork and no preview info is requested

#### Scenario: Hovering a home video card

- **WHEN** a pointer rests on a card for Media from a `homevideo` Library for longer than the dwell
- **THEN** the card requests preview info and plays the muted preview clip

#### Scenario: Library cannot be told

- **WHEN** a card's Media names no Library, or a Library missing from the manifest
- **THEN** the card keeps its artwork and no preview info is requested
