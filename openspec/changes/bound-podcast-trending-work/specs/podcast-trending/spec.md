## MODIFIED Requirements

### Requirement: Trending is cached and degrades

Results SHALL be cached per source, region and language for one hour, and a failed source SHALL be
cached as empty for five minutes. One failing source SHALL NOT remove the other's results. The
server SHALL bound retained locale state and concurrent directory work.

#### Scenario: Repeat reads

- **WHEN** `trendingFeeds` is called twice within the hour
- **THEN** the directory is contacted once

## ADDED Requirements

### Requirement: Trending locale cache has bounded cardinality

The server SHALL retain no more than 64 live Trending locale entries and SHALL evict the entry
closest to expiry before caching a novel key at capacity.

#### Scenario: Live locale cache reaches capacity

- **WHEN** a successful result for a 65th novel locale key is cached while 64 entries remain live
- **THEN** the entry closest to expiry is evicted and exactly 64 entries remain

### Requirement: Trending directory work has bounded concurrency

The server SHALL run no more than 15 novel Trending fetches concurrently. A caller for an existing
in-flight key SHALL still join that fetch at capacity; a novel key at capacity SHALL return an
empty result without starting an outbound request.

#### Scenario: Novel concurrent work reaches capacity

- **WHEN** 15 novel locale keys are already fetching and another novel key is requested
- **THEN** the new request returns an empty result without starting another fetch

#### Scenario: Existing concurrent work reaches capacity

- **WHEN** 15 novel locale keys are already fetching and another caller requests one of those keys
- **THEN** the caller joins the existing fetch without starting another fetch

