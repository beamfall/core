# Podcasts: Discover categories and "because you follow"

Ticket: CORE-2966 (`queue:core:main`). Design `podcasts.md` §3.5, §W4 and §8.2 (NEW-PC14), owner
defaults in §9. Trending (Podcast Index only when keyed, Apple chart opt-in) already shipped in
CORE-3554; search shipped in CORE-2970. This change adds the rest of the Discover surface as a
vertical slice.

## Why

The Follow page offers search, a pasted address and (when keyed) Trending. A person who does not
already know a show's name has nowhere to browse: no categories and no "more like what I follow".

## What Changes

- **Wire (additive)**:
  - `feedCategories(language: String)` returns `[FeedCategory]` (`id label`): the directory
    categories the server can browse. Empty when no directory adapter is installed.
  - `categoryFeeds(category: String!, region: String, language: String)` returns
    `[FeedTrendingResult]` for one category. With a Podcast Index key the server reads that
    directory's trending list for the category (`source: directory-index`); without one it runs a
    keyless iTunes genre search (`source: directory-search`). An unknown category is a client error.
  - `followSuggestions(limit: Int)` returns `[FeedSuggestionGroup]` (`anchorTitle via items`):
    for each feed the Profile follows, other feeds already in a visible Library whose container
    Entity shares a related Entity (any outgoing entity relation the plugin declares, such as a
    person or topic) with the followed feed's container. Items carry `source: local`. Computed
    from on-box data only; no outbound request.
  - Same role rule as `searchFeeds` and `trendingFeeds`: adult Profile or manager device.
- **Store**: `FollowedSubscriptions` and a domain-agnostic `EntitiesSharingNeighbors` read (same
  kind, same Library, not trashed, shared outgoing entity relation). No schema change.
- **Identify**: the subscription container kind and ID helpers move from `internal/app` to
  `internal/identify` so the graph can find a feed's container without naming a kind.
- **Web**: the Follow panel's idle state becomes a Discover layout: Trending shelf (only when the
  server returns results), "Because you follow" rows, a category grid with a result list, and an
  Editions slot that renders nothing until the entitlement exists. Every directory result shows its
  provenance label. EN and fr-CA strings.

## Deviations and remaining work

- The `directory` layout Source in `internal/store` stays an empty stub: its SDK value vocabulary
  is closed to `trending`, and store Sources yield Media rows while directory candidates are remote
  feeds. A plugin-declared Discover Layout needs an SDK value set (`similar`, categories), an
  external-candidate item kind on the wire and a plugin release (follow-up).
- The category catalogue lives in core (`cmd/beamfall`, beside the existing directory adapters)
  until the podcasts plugin bundle can carry it (§7.1).
- Apple TV and mobile Discover surfaces, Editions entitlement (CORE-2964).
