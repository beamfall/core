# Live Source lineup and guide pages

## Opening the Live TV surface

Before showing a generic Live TV surface, a client checks two things and closes the surface if
either fails:

1. `GET /health` lists `live-read-v1` in `features`. Core advertises it only when the running
   server composes a live-source provider, the live tuner behind `/api/playback-info` and its
   `/api/media/live/` route, and FFmpeg resolves on its PATH. An App Store build composes no
   provider, so it never advertises the feature. The feature proves the protocol is implemented,
   not that any content is available to this session.
2. The session's `liveLibraries` read (wire 3.27.0 and later) returns at least one entry.

`liveLibraries` takes no arguments and returns `[{ id, title }]`: the Libraries this session can
see that are bound to an active live-source bundle with a provider in the tune path and at least
one Live Source visible under the session's grants, Reveal state and certification ceiling. An
App Store-distribution session sees only Libraries whose bundle is official, signed, first-party
and trusted, with no store sensitivity other than `acquisition-adjacent`. The list never carries a
plugin or provider identity, and it is empty, never an error, when the live surface is not wired.
Treat an error or a malformed response as "closed". Never infer Live TV support from a plugin ID.
Read lineups and guides for the listed Library IDs with the pages below.

New clients should use the bounded `liveSourcePage` and `liveSchedulePage` Graph fields. The
legacy `liveSources` and `liveSchedule` fields remain available for the 1.x compatibility window,
but a client must not use them when it needs a complete large lineup before first render.

## Lineup

`liveSourcePage(libraryID, at?, limit?, cursor?, ifVersion?)` returns:

- `at`: the exact now/next instant used (reuse it when conditionally revalidating the same page);
- `items`: at most 200 Live Sources, in stable lineup-position then Media-id order;
- `truncated`: whether more authorized rows remain;
- `nextCursor`: the only supported input for the next page, absent on the final page;
- `version`: an opaque validator for this exact page and authorization scope; and
- `notModified`: true, with no items, when `ifVersion` still matches.

The default page size is 50. A page contains now/next only for its own sources, so a 5,000-source
Library does not need a full lineup or guide allocation before the first rows render.
If the first request omits `at`, carry the returned `at` into every continuation and conditional
request in that chain; advancing `at` intentionally starts a fresh now/next snapshot.

## Guide visible window

`liveSchedulePage(libraryID, from, to, liveSourceIDs?, limit?, cursor?, ifVersion?)` uses the same
page envelope with `slots` in stable start-time then Live Source Media-id order. `from`/`to` are a
half-open RFC 3339 window no longer than the stored guide window. A client should supply the Media
ids of the rows currently visible in its virtualized grid; at most 128 ids are accepted. Core
folds them into one database read rather than refreshing or querying each source separately.
Omitting the argument reads all authorized sources; an explicitly empty list reads no slots.

The default page size is 50 and the maximum is 200. Existing locked-source and withheld-slot
behavior applies independently on every page.

## Cursor and cache behavior

Cursors are opaque. Do not parse, persist long-term, modify, or move them between Libraries,
Profiles, source sets, time windows, page sizes or sorts. They are authenticated-encrypted, expire after ten
minutes, and are invalidated by a provider lineup/guide replacement or authorization change. On
the generic `live page cursor is invalid or stale` error, discard all accumulated rows for that
read and restart without a cursor. This prevents a UI from mixing snapshots.
Their encrypted envelope is fixed-size, so token length does not expose page depth or filtered rows.

Versions are also opaque and page-specific. Repeat the identical request (including its cursor)
with `ifVersion` to receive `notModified: true` and no items when the authorized representation is
unchanged. A Reveal, Library grant, sealing, certification or access-grant change produces a
different scoped version; a validator never bypasses a fresh authorization decision.

Clients should cap their own page cache and discard pages outside the current viewport. Core caps
each response near 256 KiB, cursor-chain accumulation at 5,000 lineup items or 10,000 guide slots,
concurrent page work at eight requests, and each page's resolver work at five seconds. It reports
truncation at the last complete item. Narrow the time/source window if a guide reaches the
accumulation cap.

Provider keys, locators, upstream URLs, headers and credentials never appear in either page,
cursor or validator.
