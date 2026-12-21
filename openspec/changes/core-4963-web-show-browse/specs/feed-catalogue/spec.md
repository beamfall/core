## ADDED Requirements

### Requirement: Web show browsing
Web SHALL offer case-insensitive episode title search for local audio shows in a feed library and for subscription catalogues. Search SHALL compose with listening filters and preserve the visible playback order and locked item protections. Ordinary albums SHALL retain their listening controls.

#### Scenario: Find an unfinished episode
- **WHEN** a listener selects Unplayed and enters part of an episode title
- **THEN** only matching unfinished entries appear and clearing search retains Unplayed

#### Scenario: Browse a local show
- **WHEN** a listener opens an imported audio show in a podcast library
- **THEN** the page labels episodes, exposes playback and listening state and omits music shuffle and radio actions

#### Scenario: Discover on a phone
- **WHEN** a listener opens Following at phone width
- **THEN** artwork, provenance, preview and follow controls fit without horizontal scrolling

### Requirement: Navigate listening views and manage the profile queue
Web SHALL provide addressable listening views for new releases, unfinished episodes, recent listening, discovery and the profile play queue. Podcast browsing shortcuts SHALL preserve typing, modal controls and the full player's bindings. Directory categories SHALL be reachable before the chart and reversible. The queue SHALL preserve identity, current-item and lock protections.

#### Scenario: Resume from another show
- **WHEN** a listener chooses In progress
- **THEN** the library's resumable episodes are available with their progress and playback actions

#### Scenario: Plan a listening session
- **WHEN** a listener queues an unlocked episode and opens Up next
- **THEN** the profile queue provides playback, reorder and removal of eligible items

#### Scenario: Browse a category and return
- **WHEN** a listener chooses a directory category and then clears it
- **THEN** the chart and suggestions return without another directory fetch

#### Scenario: Type in search
- **WHEN** focus is in a search input
- **THEN** listening navigation shortcuts do not intercept typing

### Requirement: Hide unwanted discovery results
Web SHALL allow listeners to hide directory results and local suggestions from Discover per profile on this browser. Hidden results SHALL remain searchable. The preference SHALL store no feed addresses and SHALL be reversible without modifying subscriptions.

#### Scenario: Dismiss a show
- **WHEN** a listener hides a trending result and returns to Discover
- **THEN** the same feed is omitted from the chart and category results for that listener

#### Scenario: Restore a result
- **WHEN** a listener reveals hidden results and restores a show
- **THEN** it is eligible for discovery again

### Requirement: Find and preview shows
Discover SHALL surface matches from loaded shows and categories while typing without sending partial searches to the directory. Submitted searches SHALL remain available.

#### Scenario: Inspect a show
- **WHEN** a listener opens a preview in Discover and then dismisses it
- **THEN** the artwork grid retains its layout and the listener can continue browsing

#### Scenario: Compare shows
- **WHEN** a listener opens a Discover preview with sufficient room
- **THEN** results remain accessible beside episode details and switching between grid and list retains the selection
