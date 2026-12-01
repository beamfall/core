# Manager feed controls: household settings and the Console Subscriptions page

Ticket: CORE-2962 (`queue:core:main`).

## Why

Managers could add and export feeds but could not see every Library's Subscriptions in one place,
set household defaults, stop adults following feeds, or store the extended directory's
credential. The Console page showed a thin table with no health, size or follower detail.

## What Changes

- Store: household feed settings in `server_config` (viewer follow allowed, default download
  policy, default latest N) and per-Subscription follower counts. No migration.
- Graph:
  - `feedSettings` and `setFeedSettings` (manager only).
  - `setFeedDirectoryCredential`: write-only key and secret for a searcher that supports an
    extended directory; reads report presence and provider name only.
  - `refreshAllSubscriptions` queues a poll of every Subscription and returns the count.
  - `addSubscription` takes `downloadPolicy` and `latestN`; a blank root gets a show folder.
  - `SubscriptionInfo.followers`.
  - Following a feed requires an adult; managers always pass; other adults are refused when the
    household turned following off.
- Web Console Subscriptions page lists every Library's feeds with health, size, policy,
  retention, followers and next check; edit, remove, refresh, refresh all, add feed, import link
  (not on the App Store host) and the household settings section.
- Viewer feeds page hides the follow panel for adults when following is turned off.
- Wire goldens regenerated; no contract version published.

Core stays generic: every name is "feed" or "Subscription"; no domain vocabulary.

## Non-goals

- Client (Apple, Android) parity for the settings; Playwright fixture coverage.
