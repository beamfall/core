# Tasks (CORE-2966)

- [x] 1. OpenSpec change
- [x] 2. Identify helpers for the subscription container; store `FollowedSubscriptions` and
      `EntitiesSharingNeighbors` with tests
- [x] 3. Graph fields `feedCategories`, `categoryFeeds`, `followSuggestions`, registrations, tests
- [x] 4. Directory category adapter (Podcast Index trending by category when keyed, iTunes genre
      search otherwise), cached like trending, with loopback tests
- [x] 5. Wire goldens regenerated (no new published version: the lead reconciles versions)
- [x] 6. Web Discover layout, strings, tests
- [x] 7. Directory artwork through the server: `internal/remoteart` proxy, `/api/remote-artwork/{key}`
      route, graph rewrite on `searchFeeds`/`trendingFeeds`/`categoryFeeds`, tests
- [x] 8. Suggestions name feeds by Subscription id and a viewer-safe title, never the feed
      address (review P1); the web follows them with `setFollow`
- [ ] 9. Follow-up: plugin-declared Discover Layout and a non-Media `directory` Source
