## ADDED Requirements

### Requirement: Verified credit identity spans visible libraries

Core SHALL use authoritative, namespaced source IDs to distinguish imported credits and group matching entity search results. The entity page SHALL include the matching identity's credits visible to the viewer. Name equality alone SHALL NOT combine records. Results and credit aggregation stay within a catalog plane.

#### Scenario: Same verified person in two libraries

- **WHEN** visible Films and TV libraries on the same catalog plane contain credits for a single TMDB person ID
- **THEN** global search shows one result and its credit list includes both libraries

#### Scenario: Two people share a display name

- **WHEN** credits have equal names and distinct provider IDs
- **THEN** those credits remain separate even within one library

#### Scenario: Previously imported credits

- **WHEN** a successful re-identification supplies verified IDs for existing scraper-owned credits
- **THEN** Core rebuilds those links using the verified IDs while preserving manual credit links

#### Scenario: A prior operator decision used a legacy key

- **WHEN** a verified re-identification would replace a locked or manually removed credit under the old name-based key
- **THEN** the refresh preserves that decision instead of creating an equivalent new link under the provider ID

#### Scenario: Combined credit counts

- **WHEN** a Search card represents verified credits from several libraries on the same catalog plane
- **THEN** its unplayed count reflects unique credited items in the current Search scope
