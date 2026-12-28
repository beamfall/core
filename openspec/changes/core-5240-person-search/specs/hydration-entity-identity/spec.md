## ADDED Requirements

### Requirement: Verified credit identity spans visible libraries

Core SHALL use authoritative, namespaced source IDs to distinguish imported credits and group matching entity search results. The entity page SHALL include the matching identity's credits visible to the viewer. Name equality alone SHALL NOT combine records.

#### Scenario: Same verified person in two libraries

- **WHEN** visible Films and TV libraries contain credits for a single TMDB person ID
- **THEN** global search shows one result and its credit list includes both libraries

#### Scenario: Two people share a display name

- **WHEN** credits have equal names and distinct provider IDs
- **THEN** those credits remain separate even within one library

#### Scenario: Previously imported credits

- **WHEN** a successful re-identification supplies verified IDs for existing scraper-owned credits
- **THEN** Core rebuilds those links using the verified IDs while preserving manual credit links
