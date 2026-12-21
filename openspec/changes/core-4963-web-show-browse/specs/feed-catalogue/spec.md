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
Web SHALL allow listeners to hide directory results and local suggestions from Discover per profile across Web devices. Hidden results SHALL remain searchable. The preference SHALL store no feed addresses and SHALL be reversible without modifying subscriptions.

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

### Requirement: Profile discovery
Web SHALL import existing browser dismissals without deleting unconfirmed changes and use the profile preference service to hide and restore results across devices. Discover SHALL use follows, hides and opted-in recent listening to prioritize related results locally while preserving access to the original chart.

#### Scenario: Resume discovery elsewhere
- **WHEN** a listener hides a result and opens Discover on another Web device using the same profile
- **THEN** the result stays hidden until restored, independently of other profiles

#### Scenario: Find relevant shows
- **WHEN** recommendations are enabled and relevant results are available
- **THEN** Discover prioritizes related shows, excludes hidden results and identifies the basis of the suggestions

### Requirement: Adjustable and recoverable previews
Web SHALL support pointer and keyboard resizing of the wide preview and preserve readable minimum widths. Failed previews SHALL offer recovery without following.

#### Scenario: Compare shows
- **WHEN** the listener resizes the split and switches shows
- **THEN** the new preview retains the chosen width where space permits

#### Scenario: Retry a failed read
- **WHEN** previewing fails
- **THEN** the listener may retry and see the available failure classification without exposing feed addresses

### Requirement: Bounded large feeds
Public feed preview and ingestion SHALL accept valid feed documents up to 10 MiB by default while preserving explicit response limits, general resource limits and network safeguards.

#### Scenario: Preview a long-running show
- **WHEN** the server reads a valid 8 MiB feed using default limits
- **THEN** its entries are available for preview and documents over 10 MiB remain rejected

#### Scenario: Fit more shows
- **WHEN** a listener changes the artwork size slider
- **THEN** the grid responds immediately and remembers the choice on this device independently of pane width

### Requirement: Show context in Discover
Discover SHALL present available publisher and description text alongside dated episode previews without requiring a follow. Older servers SHALL retain episode playback. Opening or resizing the pane SHALL preserve the selected artwork size.

#### Scenario: Inspect a show from a chart
- **WHEN** a chart supplies no description but the feed includes one
- **THEN** the listener can read the feed summary and preview recent episodes without losing the grid size

### Requirement: Queue individual previews
Discover SHALL allow queueing a playable preview without subscribing or interrupting playback.

#### Scenario: Queue without following
- **WHEN** a listener adds a preview episode from an unfollowed show
- **THEN** Up Next includes that episode for the current profile and the show remains unfollowed

### Requirement: Retain queued previews privately
Core SHALL keep a queued preview playable while its source is available, without a follow. Only the server SHALL retain the source privately. Unqueued previews SHALL retain existing expiration behavior.

#### Scenario: Restart while queued
- **WHEN** a profile queues a preview and the server restarts or preview cleanup runs
- **THEN** that profile can still play it through the existing guarded proxy without subscribing

#### Scenario: Last queue reference removed
- **WHEN** no profile queue retains the preview
- **THEN** its durable playback source is released and normal preview expiry applies

### Requirement: Development preview connection availability
The regular web preview SHALL leave HTTP capacity for profile and playback requests as additional listening tabs open.

#### Scenario: Concurrent viewers
- **WHEN** several tabs subscribe to live events
- **THEN** event readers share connection capacity without sharing profile payloads and resume from their own cursors
