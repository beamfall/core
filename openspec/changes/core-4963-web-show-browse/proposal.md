# Make shows easier to browse on Web

## Why
CORE-4963. Imported shows currently appear as albums. Following also separates directory results from the controls needed to find a particular episode.

## What Changes
Use existing library identity and listening state to present searchable episodes, keep ordinary albums intact and give directory results responsive artwork and actions.

## Impact
Web viewer only. No schema, subscription policy or server persistence changes.

## Listening workflow
Extend CORE-4963 with library listening views, a direct route to the existing profile queue, directory category browsing and scoped keyboard navigation. Reuse existing sources and player semantics.

## Discovery preferences
CORE-4963 also lets a viewer dismiss unwanted Discover results on this browser and restore them without changing any subscription.

## Discover search
CORE-4963 adds local typeahead and focused previews to preserve the listener’s place.

Use an adjacent details pane where space permits and offer compact list browsing alongside the grid.

## Profile discovery and preview recovery
CORE-4963 uses existing per-profile preferences for hidden results and imports browser dismissals. A resizable pane and recoverable previews support comparison. Rank relevant suggestions locally using visible follows, opted-in listening history and dismissals. Do not send private signals to directories.

## Large feeds
CORE-4963 also covers valid feeds rejected by the existing 5 MiB document limit. Bound feed reads at 10 MiB by default and retain explicit limits.

Allow listeners to adjust artwork density independently of preview width.

## Show details
CORE-4963 exposes bounded public author and description text from the same guarded feed read. Show dates and recent episodes alongside the details.

Discover also offers Up Next for an individual preview without following the show. The existing temporary preview lifetime applies.

Queued previews must stay playable across restarts and expiry sweeps while retained in Up Next. Keep source locations private, avoid subscriptions and preserve the existing limits for unqueued previews. Bound live event connections in the development preview so concurrent tabs leave room for profile requests.
