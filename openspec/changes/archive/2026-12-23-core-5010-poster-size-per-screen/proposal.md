# CORE-5010: poster size is chosen per screen

## Why

CORE-2914 made the poster size roam with the Profile as one value, so picking Small on a phone also
shrinks the grids on a desktop. The owner asked that the web app can be set up separately for
desktop and mobile (UX audit, 2026-12-22).

## What changes

- The poster size is kept per screen: phone (up to 760 px wide), tablet (761 to 1100 px) and desktop
  (wider). These are the widths where the viewer already changes its layout.
- A pick in the poster size control sets the size for the current screen only. It is saved to the
  Profile as `web.poster-size.phone`, `web.poster-size.tablet` or `web.poster-size.desktop`.
- A screen with no size of its own uses the earlier single value (`web.poster-size` on the Profile,
  `beamfall.posterSize` in the browser), so nobody's grids change until they pick.
- Profile settings gains a "Poster size" group that sets all three from any screen.

## Non-goals

- Home rows. ADR-0251 section 7 rejects client-local Home customization; CORE-4195 covers Home.
- Native clients, which keep their own size settings.
- Any schema, migration or server change: client preferences already hold arbitrary keys.

## Impact

- Web: `src/components/chrome/posterSize.ts`, `ProfileSettingsPage.tsx`, strings in five locales.
