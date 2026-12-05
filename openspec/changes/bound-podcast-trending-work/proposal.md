# Bound podcast Trending cache and fetch work

## Why

Trending is cached per source, region and language, but the valid locale key space is much larger
than the number of locales a server normally uses. Without explicit bounds, rotating valid locale
pairs can retain hundreds of thousands of live entries and start one upstream fetch per novel key.

## What Changes

- Keep at most 64 live Trending locale entries, evicting the entry closest to expiry when full.
- Allow at most 15 novel Trending fetches at once, matching the shared feed request budget.
- Continue allowing callers for an existing in-flight key to join its shared fetch at capacity.
- Return an empty result for a novel key that arrives while the fetch limit is full, without
  starting another goroutine or outbound request.

## Capabilities

### Modified Capabilities

- `podcast-trending`: bound retained locale state and concurrent directory work.

