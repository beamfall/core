## ADDED Requirements

### Requirement: Verified episode credits

An episode scraper configured with episode credit lookup SHALL use the matched episode's credits, including guest cast, to create person links. If the episode cannot be resolved, the scraper SHALL preserve existing links without creating new links from the series roster.

#### Scenario: A series regular is absent from an episode

- **WHEN** the matched episode's credits omit a person listed in the series roster
- **THEN** the scraper does not add a credit for that person to the episode
