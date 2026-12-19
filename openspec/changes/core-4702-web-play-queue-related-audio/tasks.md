## 1. Credit-based related audio discovery

- [x] Add `isEligibleRelatedAudio`, `filterEligibleRelatedAudio`, and `fetchRelatedAudioForItem` in `internal/web/app/src/areas/viewer/lib/related.ts`
- [x] Add unit tests in `internal/web/app/src/areas/viewer/lib/related.test.ts`

## 2. Play Queue Related tab and explicit append

- [x] Add localized strings in `internal/web/app/src/strings/music-queue.ts` for all shipped locales (`en`, `fr`, `de`, `es`, `pt`)
- [x] Add Queue / Related tabs and explicit append controls to `MusicQueuePanel` and styles in `player-deferred.css`
- [x] Wire `currentCredits` and `onAppendToQueue` from `PlayerPage` through `PlayerTransport` to `MusicQueuePanel` so appending uses the existing queue path and preserves playback and lyrics

## 3. Verification

- [x] Add tests in `MusicQueuePanel.test.tsx` and `PlayerPage.test.tsx`
- [x] Run focused web tests, conformance checks, colour-literal check, typecheck, Biome lint/format, `openspec validate --all --strict`, and web build
