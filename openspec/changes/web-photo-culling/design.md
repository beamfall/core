# Design: photo culling in the web gallery (CORE-4759)

## Existing APIs this builds on

| Need | Existing path | Notes |
| --- | --- | --- |
| Gallery items | `libraryItems` (store `LibraryBrowseQuery`) | Paged. `photoStacks` collapses bursts. Session `LibraryFilter` already applied. |
| Per-Profile rating write | `setRating(mediaID, rating: 0..10)` | `LibraryWriteFilter` refuses locked or read-only Libraries; 0 clears. Web stars already map `star * 2`. |
| Per-Profile rating read | `itemState(mediaID)` -> `rating` | One item per call. Hidden and missing items both read "unknown item". |
| Cross-session refresh | `client.invalidate` `engagement-changed` | Carries no item identity; the web refetches. |
| Server-side rating filter | `libraryItems(minRating)` | Unchanged and still owned by the toolbar. Culling does not depend on it. |
| Image bytes | `/api/playback-info` direct-play stream (`fetchDirectStream`) | Same Stream Token URLs the viewer uses. |
| Pick / reject | **none** | `setFavorite` is the retention keep bit and the Favourites pivot, so it is not reused. |

There is no per-Profile flag store on the server and this change adds no mutation, so picks and
rejects are browser-local.

## Local flag store

- Key: `beamfall.photoCull.v1.<profileID>.<libraryID>`. The value is
  `{ v: 1, flags: { [mediaID]: "pick" | "reject" } }`, and a cleared flag deletes its entry.
- An index key `beamfall.photoCull.v1.index.<profileID>` lists the Library IDs with records, so a
  Profile-wide reset deletes exactly those keys and nothing else. The settings counts and the
  Profile-wide reset also scan the Profile's record-key prefix, so a record whose index write
  failed is still listed and removed. The device-wide reset deletes
  every key with the `beamfall.photoCull.v1.` prefix.
- Bounds: at most 20,000 flags per Library record. Past the bound, a new flag is refused with a
  message, never silently dropped. A record that fails to parse or validate is removed and treated
  as empty.
- Records hold only opaque IDs and the flag. Titles, paths, EXIF and thumbnails are never stored.
  Records are never sent to the server or logged.
- The acting Profile ID comes from the session. With no Profile bound, culling is not offered.
  A Profile switch remounts the store, so no state crosses Profiles.

## Ratings

- Keys `1`-`5` call `setRating(mediaID, stars * 2)` and `0` calls `setRating(mediaID, 0)`. Ratings
  stored by other clients as odd values display as `ceil(rating / 2)` stars.
- The UI updates optimistically and reverts on error. A per-item in-flight set drops further rating
  keys for that item until the write settles, the same guard the viewer uses for favourites.
- Reads use `itemState`, called lazily for cards in or near the viewport and for every compare
  pane, with at most 4 requests in flight. Results are cached for the culling session.
- A failed read (not an aborted or superseded one) is recorded and not re-sent on later asks;
  a refused write with no rating to restore clears that record and reads again.
  Under Rated or Unrated, once only failed reads remain the view shows an error with a Retry that
  re-asks just those; an invalidation also clears the record. Compare asks for its panes' ratings
  only when the compared photos change, not on every zoom, pan or loupe.
- `engagement-changed` carries no origin, and the server appends it before `setRating` answers, so
  the session's own writes echo back. Each write holds an echo credit from send until 5 seconds
  after it succeeds (a refused write gives it back), and each epoch step claims one. A step with
  no credit is a change from elsewhere: cached ratings are marked stale, keep showing and filtering
  until re-read (stale-while-revalidate, reads aborted and deduplicated), and a membership reload
  the gallery started for that change goes ahead. An echo-only step re-reads nothing and skips
  the gallery's engagement-only membership reload. A foreign change that lands while a write's
  credit is live is taken for the echo; the write's real echo then reads as foreign, so the
  refresh happens one event later rather than never.

## Culling set and filters

- The culling set is the gallery's loaded items, at most 1,000 (the existing page sizes, stopped
  at the cap with a notice).
- A new search, sort or filter in the gallery reloads the set in place, as a membership change
  does: the session stays mounted and the previous photos stay on screen, marked busy, until the
  new read succeeds, then are replaced. Selected photos still in the new set stay selected and
  the rest leave the selection; a compare whose photo left closes; focus moves to the next shown
  photo if the focused one left. Flags are kept per Library and do not change. A failed read
  keeps the previous photos with the inline error and Retry.
- Picks and Rejects come from the local store. Rated and Unrated need each item's rating, so the
  ratings for the whole set are fetched under the same concurrency bound. Until they finish, the
  filter is marked partial ("Checking ratings: n of m") and an unknown item is neither shown as
  unrated nor hidden as rated.
- The filter is per tab. It survives navigation within the Library and resets on leaving it.

## Keyboard model

The keyboard handling is a pure reducer, `cullKey(context, event) -> action | null`, unit-tested
apart from React.

| Key | Grid | Compare | Loupe |
| --- | --- | --- | --- |
| `P` / `X` / `U` | flag focused | flag focused pane | - |
| `0`-`5` | rate focused | rate focused pane | - |
| arrows | move focus | move pane focus | - |
| Space / Shift+arrows | toggle / extend selection | - | - |
| `C` | open compare (2-4 selected) | - | - |
| `L` | - | toggle Lock | - |
| Option/Alt (hold) | - | start loupe on a B pane | end on release |
| `?` | sheet (grid keys) | sheet (compare keys) | - |
| Escape | close sheet, else clear selection | close sheet, else exit compare | cancel loupe |

- Ignored when the target is editable (input, textarea, select, contenteditable), during IME
  composition, with Ctrl/Meta held, or for auto-repeat of flag and rating keys.
- Letter keys match `event.key` case-insensitively. Digits match `event.code` (`Digit*` or
  `Numpad*`), so a layout that shifts digits still works.
- Culling mode is off by default. The keys are bound only while it is on, so ordinary gallery
  keyboard navigation is unchanged.

## Compare and lock

- 2-4 selected photos. More than 4 refuses with a message; fewer than 2 disables `C`.
- Each pane has a transform `{ scale, cx, cy }`. `scale` is relative to the pane's fit size, and
  `cx`/`cy` is the normalised image point at the pane centre (0-1). Photos of different
  resolutions and aspect ratios therefore align on the same relative point.
- With Lock on, one shared transform drives every pane, and a pan or zoom in any pane writes it.
  Turning Lock off copies the shared transform into each pane. Turning it on adopts the focused
  pane's transform. Scale is clamped to [1, 8] and the centre to the range that keeps the image
  covering the pane.

## A/B loupe

- A is the first selected photo, and B is any other pane under focus or the pointer. Option/Alt
  `keydown` (not repeat) on B swaps the image shown in B to A at B's current transform. B's
  transform is not changed.
- It ends on Alt `keyup`, Escape, window `blur`, `visibilitychange` to hidden, or compare closing.
  All of these restore B's image, and none writes a flag or rating.
- Alt is captured with `preventDefault` only while compare is open, so the browser's menu-bar
  focus on Windows/Linux does not steal it.

## Privacy reset

- Profile settings have a Photo culling section with "Clear culling flags in this Library" and
  "Clear culling flags in all my Libraries". Each needs confirmation, deletes only `photoCull`
  keys, and reports the count cleared.
- Removing this device (`SignOutButton`) deletes every `beamfall.photoCull.v1.` key before the
  reload, covering every Profile that used this browser.
- No reset touches server ratings. The confirmation says ratings are kept and are cleared per photo
  with `0`.

## Accessibility and locales

- Flag and rating state are exposed as text and `aria-pressed`/`aria-label`, never colour alone.
  Flag, rating and filter changes are announced through a polite live region.
- The shortcut sheet is a modal dialog with a focus trap that returns focus to the opener on close.
- All strings ship in every locale the web app ships, including fr-CA (ADR-0034). Shortcut keys are
  shown with locale-appropriate modifier names ("Option" on macOS, "Alt" elsewhere).
