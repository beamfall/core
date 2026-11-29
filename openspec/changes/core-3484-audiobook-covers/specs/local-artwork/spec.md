## ADDED Requirements

### Requirement: Opted-in audio folder posters follow cover precedence

For a parser that opts in to audio folder posters, the scan SHALL fill the Media poster from a regular file named `cover.jpg`, `cover.jpeg`, `cover.png` or `cover.webp` (case-insensitive), then the first supported image in natural filename order, then the embedded picture of the default Version's first Part. For grouped Parts the folder is the parser's group folder inside the scan root. The scan SHALL respect manual artwork and protected Library artwork rules. Images SHALL be excluded from the catalogue by the audio-only Library's image admission rule.

#### Scenario: A named cover takes precedence for grouped Parts

- **WHEN** a group spans disc subfolders and its folder contains both `COVER.jpg` and another image
- **THEN** the Media poster comes from `COVER.jpg` and neither image is catalogued as a separate item

#### Scenario: An unnamed cover sorts naturally

- **WHEN** the folder has `Image 10.jpg` and `Image 2.jpg` and no named cover
- **THEN** the Media poster comes from `Image 2.jpg`

#### Scenario: The first Part has an embedded picture

- **WHEN** the folder has no cover image and the first Part contains an embedded picture
- **THEN** the Media poster comes from that picture
