# Web responsive matrix

Which views of Core's web app (`internal/web/app`) the responsive sweep visits, at which sizes, and
how each one is reached. The sweep is [`e2e/responsive.spec.ts`](../../internal/web/app/e2e/responsive.spec.ts)
(CORE-4059); the view list comes from the UI state inventory
([`e2e/lib/ui-states.mjs`](../../internal/web/app/e2e/lib/ui-states.mjs)) plus the player surfaces it
has no row for, and the navigation to each one is shared with `ui-states.spec.ts` through
[`e2e/lib/screens.ts`](../../internal/web/app/e2e/lib/screens.ts). When a route is added to the
inventory the sweep picks it up; add a row here in the same change.

## Sizes

| Set | Sizes |
|---|---|
| Full (`BEAMFALL_WEB_E2E_RESPONSIVE=full`) | 320, 360, 390, 768, 1024, 1280, 1440 and 1920 wide at 900 tall; 1280×600 (short laptop); 844×390 (landscape phone) |
| Smoke (`BEAMFALL_WEB_E2E_RESPONSIVE=smoke`, the `make` default) | 390×844, 768×1024, 1440×900 |
| Live resize (both sets) | one page loaded at 1440, resized to 1280, 1024, 768, 390, then back up to 1440, checked at each step |

## Checks at each size

| Check | Fails when |
|---|---|
| `doc-overflow`, `main-overflow` | the document or a `main` element is wider than the viewport (`scrollWidth > clientWidth`) |
| `content-clipped` | an element inside `main` runs past the right edge and an ancestor clips it, outside any horizontal scroller |
| `action-offscreen` | a visible button, link, tab or field in the first screenful sits partly outside the viewport and is not inside a horizontal scroller (shelves and tab strips scroll by design) |
| `action-covered` | `elementFromPoint` at the control's centre hits something that is neither the control nor part of it. Content under a fixed bar counts only if it stays there with every scroller at its end (measured a second time, scrolled to the bottom) |
| `fixed-overlap` | two fixed or sticky bars that are not nested overlap and the overlap hides a control of the one underneath |
| `text-squeezed` | text is pressed into a column under three characters wide and several lines tall (a flex item with no room) |
| `dialog-overflow` | an open dialog extends past the viewport |
| `nav-unreachable` | the shell shows no navigation links, or at phone width the Navigation button does not open a drawer with links that closes on Escape, or (Manage and Console below 768px) the section menu toggle does not open on links |
| `console-error`, `load-failed` | the page logs an error, or the view could not be reached at that size |

Known breakage is listed in `RESPONSIVE_GAPS` in the spec, keyed by view and check, with the ticket
that fixes it; delete the entry in the fixing change.

## Running it

```sh
make web-e2e-responsive                                   # default sizes
make web-e2e-responsive RESPONSIVE=full                   # every size
make web-e2e-responsive RESPONSIVE=full SHOTS=/tmp/shots  # plus screenshots and findings.jsonl
node script/web-responsive-sheet.mjs /tmp/shots           # contact sheet of the findings
```

The sweep is not part of the smoke gate: the full set is about 1,400 checkpoints. It runs muted
(`--mute-audio`, like every Chromium project).

## Results

First full run (2026-12-10, 9 sizes, before 320 was added): 83 views, 1,411 checkpoints, 3 failing,
plus two problems found by reviewing the screenshots. Each has a ticket and a fix:

| Ticket | Problem |
|---|---|
| CORE-4056 | Library card titles squeezed to one letter per line on phones (Manage and Console Libraries, Player profiles) |
| CORE-4057 | Activity rows grew very wide on phones, pushing the details toggle off screen |
| CORE-4058 | Library health table did not reflow in the Console's narrow column |
| CORE-4064 | The library sidebar's last links sat under the mini player with no way to scroll them clear |

With all four fixes: 1,411 checkpoints, 0 failing.

Adding 320 wide found three more, each fixed on its own:

| Ticket | Problem at 320 |
|---|---|
| CORE-4074 | Console section toolbars and library card actions did not wrap and ran off the right edge |
| CORE-4075 | Followed-feed episode titles squeezed to one letter per line |
| CORE-4077 | The image viewer's top bar collapsed the photo title to nothing |

With all seven fixes, a full run at 320 wide: 83 views, 747 checkpoints, 0 failing.

### Before and after

Each fix at the size where its problem shows, before the fix and with all seven fixes applied.

| Ticket | View | Before | After |
|---|---|---|---|
| CORE-4056 | /manage/libraries, 390 wide | <img src="responsive-fixes/core-4056-before.png" width="240" alt="CORE-4056 before"> | <img src="responsive-fixes/core-4056-after.png" width="240" alt="CORE-4056 after"> |
| CORE-4057 | /console/activity, 390 wide | <img src="responsive-fixes/core-4057-before.png" width="240" alt="CORE-4057 before"> | <img src="responsive-fixes/core-4057-after.png" width="240" alt="CORE-4057 after"> |
| CORE-4058 | /console/health, 844x390 | <img src="responsive-fixes/core-4058-before.png" width="240" alt="CORE-4058 before"> | <img src="responsive-fixes/core-4058-after.png" width="240" alt="CORE-4058 after"> |
| CORE-4064 | Mini player, 844x390, sidebar scrolled to its end | <img src="responsive-fixes/core-4064-before.png" width="240" alt="CORE-4064 before"> | <img src="responsive-fixes/core-4064-after.png" width="240" alt="CORE-4064 after"> |
| CORE-4074 | /console/libraries, 320 wide | <img src="responsive-fixes/core-4074-before.png" width="240" alt="CORE-4074 before"> | <img src="responsive-fixes/core-4074-after.png" width="240" alt="CORE-4074 after"> |
| CORE-4075 | Followed-feed detail, 320 wide | <img src="responsive-fixes/core-4075-before.png" width="240" alt="CORE-4075 before"> | <img src="responsive-fixes/core-4075-after.png" width="240" alt="CORE-4075 after"> |
| CORE-4077 | /view/*, 320 wide, controls showing | <img src="responsive-fixes/core-4077-before.png" width="240" alt="CORE-4077 before"> | <img src="responsive-fixes/core-4077-after.png" width="240" alt="CORE-4077 after"> |

### Design fixes

The sweep also turned up three places where the layout works but reads poorly. Each was filed and
fixed on its own branch; these shots are before and after that one fix.

| Ticket | View | Change | Before | After |
|---|---|---|---|---|
| CORE-4060 | /console/libraries, 390x844 | On phone the session rows fold into one row (advanced switch, Lock Console), so the section title starts at 181px instead of 272px | <img src="responsive-fixes/core-4060-before.png" width="240" alt="CORE-4060 before"> | <img src="responsive-fixes/core-4060-after.png" width="240" alt="CORE-4060 after"> |
| CORE-4061 | /console/health, 1280x900 | One note replaces the "Not applicable" cells for a library whose plugin runs no checks, so counts and actions stand out | <img src="responsive-fixes/core-4061-before.png" width="400" alt="CORE-4061 before"> | <img src="responsive-fixes/core-4061-after.png" width="400" alt="CORE-4061 after"> |
| CORE-4062 | /manage/artwork, 390 wide | The picker says "Search by title" with a line on pasting an ID, and the Load button that repeated the pick is gone | <img src="responsive-fixes/core-4062-before.png" width="240" alt="CORE-4062 before"> | <img src="responsive-fixes/core-4062-after.png" width="240" alt="CORE-4062 after"> |

## Views

The fixture is what the sweep does to reach the view; "development seed" is the `serve -seed
development` server `e2e/global-setup.ts` boots, signed in as the console (owner) profile.

| Area | Route | Fixture |
|---|---|---|
| Onboarding | `/setup` | `/api/setup` stubbed `{required:true}` (fresh server) |
| Onboarding | `/enroll` | unenrolled view of the enroll page (console storage state; page renders regardless) |
| Onboarding | `/promote` | console storage state |
| Onboarding | `/join/:code` | literal `:code` (unknown-code error state) |
| Onboarding | `/guest/:link` | literal `:link` (password form) |
| Viewer | `/` | development seed |
| Viewer | `/n/:nodeId` | first seeded library node from the home sidebar |
| Viewer | `/n/:nodeId/all` | seeded library node |
| Viewer | `/n/:nodeId/collections` | seeded library node |
| Viewer | `/n/:nodeId/categories` | seeded library node |
| Viewer | `/n/:nodeId/feeds` | seeded library node; `FeedSubscriptions` stubbed (one feed) |
| Viewer | `/n/:nodeId/favorites` | literal `:nodeId` (redirect/empty) |
| Viewer | `/n/:nodeId/feeds/:subscriptionId` | `FeedSubscriptions` + `SubscriptionEntries` stubbed |
| Viewer | `/entity/:entityId` | `Entity` + `MediaForEntity` stubbed (category) |
| Viewer | `/credits/*` | seeded `media-alpha` |
| Viewer | `/seeall/:sourceId` | first See all on the seeded home |
| Viewer | `/collections` | development seed |
| Viewer | `/collections/:libraryId/:collectionId` | `Collections` + `CollectionItems` stubbed |
| Viewer | `/search` | development seed |
| Viewer | `/plugin/:pluginID/:surfaceID` | `PluginSurfaces` + `PluginSurfaceQuery` stubbed |
| Viewer | `/mydata` | development seed |
| Viewer | `/favorites` | development seed |
| Viewer | `/history` | development seed |
| Viewer | `/playlists` | development seed |
| Viewer | `/playlists/smart/:smartId` | `SmartCollections` + `SmartCollectionItems` stubbed |
| Viewer | `/playlists/:playlistId` | `Collections` stubbed |
| Viewer | `/notifications` | development seed |
| Viewer | `/remote` | development seed |
| Viewer | `/play-on` | development seed |
| Viewer | `/profiles` | development seed |
| Viewer | `/settings` | development seed |
| Viewer | `/view/*` | `Media` stubbed as an image (photos) |
| Viewer | `/slideshow` | `?source=all-items` on the seed |
| Viewer | `/party` | `PartySession` stubbed null (karaoke host start form) |
| Viewer | `/party/stage/:sessionID` | `PartyScreenRegister`/`PartyStage` stubbed (between songs) |
| Viewer | `/watch/*` | seeded video `media-alpha` (video player) |
| Manage | `/manage/libraries` | development seed |
| Manage | `/manage/convert` | development seed |
| Manage | `/manage/rename` | development seed |
| Manage | `/manage/upload` | development seed |
| Manage | `/manage/trash` | development seed |
| Manage | `/manage/subscriptions` | development seed |
| Manage | `/manage/collections` | development seed |
| Manage | `/manage/bulk` | development seed |
| Manage | `/manage/tags` | development seed |
| Manage | `/manage/curation` | development seed |
| Manage | `/manage/entities` | development seed |
| Manage | `/manage/items` | development seed |
| Manage | `/manage/items/:mediaID` | seeded `media-alpha` |
| Manage | `/manage/artwork` | development seed |
| Manage | `/manage/markers` | development seed |
| Manage | `/manage/field-locks` | development seed |
| Manage | `/manage/navigation` | development seed |
| Manage | `/manage/unmatched` | development seed |
| Manage | `/manage/restrictions` | development seed |
| Manage | `/manage/profile` | development seed |
| Console | `/console` | development seed |
| Console | `/console/operations` | development seed |
| Console | `/console/sessions` | development seed |
| Console | `/console/history` | development seed |
| Console | `/console/stalls` | development seed |
| Console | `/console/health` | development seed |
| Console | `/console/activity` | development seed |
| Console | `/console/logs` | development seed |
| Console | `/console/libraries` | development seed |
| Console | `/console/plugins` | development seed |
| Console | `/console/plugin-store` | development seed |
| Console | `/console/access` | development seed |
| Console | `/console/schedules` | development seed |
| Console | `/console/remote` | development seed |
| Console | `/console/guest-links` | development seed |
| Console | `/console/api` | development seed |
| Console | `/console/webhooks` | development seed |
| Console | `/console/jellyfin-compat` | development seed |
| Console | `/console/backups` | development seed |
| Console | `/console/retention` | development seed |
| Console | `/console/identification` | development seed |
| Console | `/console/migrate` | development seed |
| Console | `/console/updates` | development seed |
| Console | `/console/config` | development seed |
| Viewer | `/media/*` (video detail) | seeded `media-alpha` |
| Player | `/watch/*` (audio Now Playing, fullscreen) | synthetic album: `routeSyntheticAlbum` (lib/synthetic-audio.ts) |
| Player | mini player (Now Playing bar over Browse) | synthetic album, Play, then Back |
