# Photo culling in the web gallery

Ticket: CORE-4759 (`queue:core:main`).

## Why

A Photos Library's web gallery lets a viewer browse, open and favourite photos, but not cull them:
there is no quick pick/reject pass, no keyboard star rating, no way to narrow the grid to what is
left to review, and no side-by-side comparison of near-duplicates. Culling is a keyboard-driven,
high-volume task, so it has to work without the pointer and without a round trip per decision
wherever the platform already allows that.

## What Changes

- A **culling mode** on the existing image gallery (a Library browse whose items are images, in the
  thumbnail or poster display) that the session can already read. Nothing becomes reachable that
  was not reachable before.
- **Flags:** `P` picks, `X` rejects, `U` clears the flag of the focused photo. Flags are stored in
  this browser only, keyed by the acting Profile and the Library, because Core has no per-Profile
  pick/reject state and this change adds no server mutation.
- **Ratings 0-5:** `1`-`5` set a star rating and `0` clears it, through the existing `setRating`
  mutation (stars x 2 on its 0-10 scale, as the item actions already do). Ratings stay per Profile
  on the server and reach the Profile's other sessions through the existing `engagement-changed`
  invalidation.
- **Filters:** All, Picks, Rejects, Rated, Unrated, applied to the loaded culling set.
- **`?`** opens a shortcut sheet listing only the shortcuts active in the current context (grid,
  compare, or loupe).
- **Compare:** 2-4 selected photos open side by side. With **Lock** on (the default) zoom and pan
  apply to every pane together; off, each pane moves alone.
- **A/B loupe:** while the pointer or focus is on a pane other than the first (B), holding Option
  (Alt) shows the first selected photo (A) in that pane at the same transform. Releasing Option,
  pressing Escape, the window losing focus or the page being hidden ends it.
- **Privacy reset:** a confirmed control clears this browser's culling flags for the Library or for
  every Library of the acting Profile; removing this device clears every Profile's culling flags.
  Server ratings are not touched by either reset.

## Non-goals

- No new GraphQL field, mutation, migration, store column or wire-contract change. Picks and
  rejects do not sync between browsers or devices. A server-backed flag would need its own ticket
  and spec.
- Picks are not favourites: `setFavorite` carries the retention keep bit and the Favourites pivot,
  so culling never writes it.
- No change to the image viewer (`/view/...`), whose `0`, `R`, `Z` and `F` keys keep their meaning,
  or to the slideshow, native clients, or the Library toolbar's server-side minimum-rating filter.
- No batch rating of a multi-photo selection, no export of picks, no deletion of rejects. Trash
  stays on its existing audited paths.

## Failure modes

- **Rating write refused** (read-only or locked Library, network error, session lost): the
  optimistic stars revert, the item shows the error, and nothing is retried automatically. Only one
  rating write per photo is in flight; keys pressed during it are dropped, not queued.
- **Browser storage blocked, full or corrupt:** flags work for the page's lifetime, the view says
  they will not be kept, and an unreadable stored record is discarded rather than trusted.
- **Profile switch:** state keyed to the previous Profile is never shown or written under the new
  one.
- **Stuck modifier:** the loupe cannot outlive a lost `keyup`, because window blur and page hide
  end it.

## Acceptance evidence

- Vitest unit and component tests listed in `tasks.md`, all passing, including the privacy reset,
  Profile isolation, storage-failure, focus-guard and loupe-cancel cases.
- Web lint, colour-literal check, web conformance tests and `make gate` pass on the PR head.
- `openspec validate web-photo-culling --strict` passes.
- A preview run (`make -C <workspace> preview`) observed before and after the UI work, with
  keyboard-only culling of a Photos Library and the compare/loupe flow exercised.

## Rollback

Revert the web change. Server state is not changed by this feature beyond ordinary ratings, which
already exist. The browser-local flag records sit under one versioned namespace that a reverted
build ignores and that a later build or the reset can delete.

## Impact

- Web only: `internal/web/app` (gallery culling mode, compare view, shortcut sheet, local flag
  store, strings for every shipped locale including fr-CA).
- Server APIs used, unchanged: `libraryItems`, `itemState`, `setRating`, the `engagement-changed`
  `client.invalidate` event, `/api/playback-info` for direct image streams.
