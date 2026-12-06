## ADDED Requirements

### Requirement: Cross-plane search reclaims unused quota safely

Core SHALL distribute one bounded candidate budget across authorized readable
catalog planes and SHALL deterministically reclaim quota unused by sparse
planes. A search phase SHALL admit no more than 5,000 candidates.

#### Scenario: One visible plane is dense and the others are sparse

- **WHEN** the initial fair share does not fill the requested page
- **THEN** Core reassigns unused quota to saturated planes until the page fills,
  every matching plane is exhausted, or the global budget is exhausted

#### Scenario: Every visible plane is dense

- **WHEN** the global candidate budget is exhausted
- **THEN** Core ranks and paginates the deterministic bounded candidate set
  without widening the scan

### Requirement: Search fanout is bounded and cancellable

Core SHALL execute plane queries with a fixed concurrency ceiling and one
shared cancellation context. A failed or canceled query SHALL cancel sibling
work and SHALL NOT return a partial page.

#### Scenario: One plane query fails

- **WHEN** a catalog query returns an error
- **THEN** Core cancels in-flight siblings and returns an error without results

### Requirement: Authorization precedes plane work

Core SHALL construct fanout only from Libraries the caller can reveal and
catalog planes that are currently unsealed and registered.

#### Scenario: A Library is hidden or sealed

- **WHEN** a caller searches across Libraries
- **THEN** Core neither queries nor ranks candidates from that Library

