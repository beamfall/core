# WEB-PLAYER-POLISH-1 (CORE-0405) evidence

Branch `claude/core-0405-s11`, cut from `claude/core-0022-s11` (11d88f535). All paths are under `internal/web/app/src/areas/viewer`.

## Built

| Item | Commit | Tests |
|---|---|---|
| 7.1 audio and DV/HDR10+ probing (`lib/capabilityProfile.ts`) | 243934ec9 | `lib/capabilityProfile.test.ts`: 8ch for eac3/truehd/flac, 8-to-6 fallback, `dvh1.05.06`/`dvhe.08.06` strings and `smpteSt2094-40` |
| Memoized device probe (`lib/capabilityProfile.ts`) | 78b5a6f54 | `lib/capabilityProfile.test.ts`: second probe makes zero further `decodingInfo` calls |
| Screen wake lock (`player/useWakeLock.ts`, used in `pages/PlayerPage.tsx`) | 22b80888c | `player/useWakeLock.test.tsx`: acquire on play, release on pause and unmount, no-op without the API |

## Already built (no change)

- Buffering indicator: `player/useMediaLoading.ts` (waiting/stalled spinner after 500 ms), used at `pages/PlayerPage.tsx:799`.
- Media Session artwork: `player/useMediaSession.ts:93` (artist, album, artwork); `pages/PlayerPage.tsx:873-890` supplies `artworkURL`.
- pagehide progress flush: `player/usePlayer.ts:880-895` reports `unload` on `pagehide`, sent as a keepalive POST at `player/usePlayer.ts:826-838`.

## Checks

vitest for `src/areas/viewer/lib`, `pages/PlayerPage.test.tsx` and `player/useWakeLock.test.tsx` passed (742 tests); tsc and biome clean.

## Not done

- Playwright (`make web-ui-e2e-smoke`), the gate and Gate B.
- On-device check of 8ch and DV/HDR10+ on a real Chromium profile.
