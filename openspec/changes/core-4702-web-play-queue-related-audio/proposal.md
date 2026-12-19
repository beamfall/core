# Explore related audio inside the web Play Queue during listening

Ticket: CORE-4702 (`queue:core:main`).

## Why

Listeners using the persistent web audio player (with lyrics and the Play Queue open) can view,
reorder, clear and save the queue, but cannot discover related audio from the currently playing
track without leaving the queue surface. Connecting credit-based discovery (`relatedMedia` and the
current item's lead person credit via `entity-media`) directly inside the Play Queue lets listeners
explore eligible audio and explicitly append selections while playback and lyrics continue
uninterrupted.

## What Changes

- Add credit-based related audio discovery helpers in `src/areas/viewer/lib/related.ts` that query
  `relatedMedia` and, when the current item carries a lead person credit, `entity-media`, then
  filter strictly to eligible audio (`kind === "media"`, `mediaClass === "audio"`, unlocked,
  non-`playsAlone`, excluding the current item, deduplicated).
- Add a **Queue / Related** tab switcher inside `MusicQueuePanel` using the Tier 1 `Tabs`
  primitive. The default tab remains **Queue** so opening the Play Queue makes no extra requests
  and performs no queue mutations.
- Switching to **Related** lazily reads eligible related audio for the currently playing item
  without editing the queue. Changing tracks refreshes discovery for the new item; switching
  Profiles or relocking discards retired results immediately.
- Each discovered audio row offers an explicit append action that appends the track through the
  existing queue handler (`PlayerPage`'s `handleQueueAction(..., "end")`, supporting both the
  server Play Queue and seamless catalog-to-server conversion) without interrupting playback or
  closing the lyrics panel.
- Add localized strings in all five shipped locales (`en`, `fr`, `de`, `es`, `pt`).

## Non-goals

- Changing GraphQL wire contracts or server ranking rules in `relatedMedia`.
- Auto-appending or mutating the queue while browsing related audio.
- Modifying `UpNextDrawer` or adding visual effects (visual effects belong only in Oscillux).

## Failure modes

- Discovery read failure: show an inline alert with a Retry action; playback and the current queue
  are untouched.
- Queue append failure: show the existing queue write failure alert without interrupting playback.
- Profile switch or relock mid-request: abort in-flight discovery and clear cached results so
  titles from a retired identity never appear.

## Acceptance evidence

- `vitest`: `related.test.ts` (eligibility filtering, deduplication, fallback to lead person
  credit, error propagation), `MusicQueuePanel.test.tsx` (browse without mutations, explicit
  append, already-queued state, error/retry, identity isolation, localization), `PlayerPage.test.tsx`
  (appending related audio preserves playback and lyrics).
- Web conformance checks (`design-system-conformance.test.ts`, `widget-conformance.test.ts`,
  `check-colour-literals.mjs`), `tsc -b --noEmit`, `biome check .`, and `npm run build`.

## Rollback

Revert the branch; no server schema, migrations or wire contracts are changed.
