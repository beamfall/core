# feed-preview Specification

## Purpose

Lets an adult profile listen to items from a public feed before following it, and keeps the progress made while previewing when the profile later follows that feed.

## Requirements

### Requirement: Preview playback without a subscription

An adult profile SHALL be able to stream an item from a public feed through the proxy-tee path
without following the feed.

#### Scenario: Preview plays

- **WHEN** a client calls `previewFeed` with a feed URL and an item ID, then requests playback info
  for the returned Media
- **THEN** playback info returns a proxy stream URL for that item and no Subscription row exists

#### Scenario: Blocked address

- **WHEN** the feed URL resolves to a private or blocked address
- **THEN** `previewFeed` fails and nothing is fetched or registered

### Requirement: Progress survives a later follow

Progress made on a previewed item SHALL carry to the catalogue Media when the feed is followed.

#### Scenario: Follow after preview

- **WHEN** a listener has progress on a previewed item and then follows the feed
- **THEN** the catalogue Media for that item carries the same progress
