# Tasks (CORE-3554)

- [x] 1. `trendingFeeds` graph field, types and registrations
- [x] 2. Server fetchers (Podcast Index trending, Apple chart + lookup), cache, opt-in config
- [x] 3. Unit tests with loopback fixtures; wire goldens regenerated; publish wire contract 3.5.0
- [x] 4. Web: Trending list on the Following page, EN and fr-CA, tests
- [x] 5. Full-server live check (`TestTrendingFeedsLiveServerOverHTTP` boots throwaway `beamfall` server instances via `config.Load` + `app.New` + `Run` over HTTP `/api/graphql` against loopback fixtures: neither configured -> empty & 0 outbound requests, Podcast Index key -> `directory-index`, `BEAMFALL_PODCAST_APPLE_CHART=true` -> `directory-chart`)
