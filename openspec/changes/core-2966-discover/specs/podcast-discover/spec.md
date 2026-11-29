## ADDED Requirements

### Requirement: Directory categories are browsable through the server

`feedCategories` SHALL list the browsable directory categories with a stable `id` and a localized
label. `categoryFeeds` SHALL return feeds for one category: from Podcast Index trending
(`directory-index`) when an operator key exists, otherwise from a keyless genre search
(`directory-search`). An unknown category SHALL be a client error with no outbound request.

#### Scenario: No key configured

- **WHEN** no Podcast Index key exists and a category is opened
- **THEN** results come from the keyless genre search, each labelled `directory-search`, and no
  Podcast Index request is made

#### Scenario: Key configured

- **WHEN** an operator key and secret exist and a category is opened
- **THEN** results come from Podcast Index trending for that category, labelled `directory-index`

#### Scenario: Unknown category

- **WHEN** `categoryFeeds` is called with an id not in `feedCategories`
- **THEN** the call fails with a client error and no outbound request is made

### Requirement: "Because you follow" suggestions use on-box data only

`followSuggestions` SHALL group, per followed feed, other feeds already in a Library visible to the
caller whose container Entity shares an outgoing related Entity with the followed feed's container.
Feeds the Profile already follows SHALL be excluded. Each group SHALL name the followed feed and the
shared Entities. Items SHALL be labelled `local`. The server SHALL make no outbound request to
compute suggestions.

#### Scenario: Shared person

- **WHEN** a Profile follows feed A and feed B in the same Library shares a related person with A
- **THEN** `followSuggestions` returns a group anchored on A whose items include B and whose `via`
  names that person

#### Scenario: Already followed

- **WHEN** the Profile follows both A and B
- **THEN** B is not suggested

### Requirement: Discover layout shows provenance and hides unavailable shelves

The web Discover layout SHALL render the Trending shelf only when `trendingFeeds` returns results
(so without a Podcast Index key or chart opt-in no Trending shelf renders), SHALL label every
directory result with its provenance, and SHALL reserve an Editions slot that renders nothing
without an entitlement.

#### Scenario: No Trending source

- **WHEN** `trendingFeeds` returns an empty list
- **THEN** no Trending heading or shelf is rendered
