## MODIFIED Requirements

### Requirement: Trending feeds are read through the server from opted-in directories only

`trendingFeeds` SHALL return shows currently popular in a public directory, for an adult Profile or
manager device. The server SHALL query Podcast Index trending only with a usable key pair (the
operator's, else the bundled one) and Apple's top-shows chart only when
`BEAMFALL_PODCAST_APPLE_CHART` is true. With neither, it SHALL make no outbound request and SHALL
return an empty list.

#### Scenario: No source enabled

- **WHEN** no Podcast Index key pair exists and the Apple chart is not enabled
- **THEN** `trendingFeeds` returns an empty list and no outbound request is made

#### Scenario: Podcast Index key present

- **WHEN** an operator or bundled key pair exists and Podcast Index accepts it
- **THEN** the results include Podcast Index trending shows labelled `directory-index`

#### Scenario: Apple chart enabled

- **WHEN** the Apple chart is enabled
- **THEN** the results include the chart's shows with their feed addresses, labelled `directory-chart`

#### Scenario: Podcast Index refused the key

- **WHEN** Podcast Index answered 401, 403 or 429 for the current key pair
- **THEN** `trendingFeeds` makes no Podcast Index request while the refusal stands
