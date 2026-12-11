# Player route: lazy load, timestamp links, info overlay, audio stage — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:8f08f6465223fb0da070854aacfafa6d -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/viewer/pages/PlayerPage\.tsx:201; symbol: PlayerPage; span SHA256: 23cf3dbe101367b8eb37216ba93bd2f3395527a8ecb2a14a2b116775aff2b593.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow d950458d8d21d8cd6527c9e9982e3442
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 202 - order unresolved
    Note over S,U: Source contains call useLocation in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 203 - order unresolved
    Note over S,U: Source contains call useNavigate in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 204 - order unresolved
    Note over S,U: Source contains call useNavigationType in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 205 - order unresolved
    Note over S,U: Source contains call useMediaAddress in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 207 - order unresolved
    Note over S,U: Source contains call usePlayerHost in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 208 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 209 - order unresolved
    Note over S,U: Source contains call hostTitleSelectionEpoch in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 215 - order unresolved
    Note over S,U: Source contains call getWatchParty in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 218 - order unresolved
    Note over S,U: Source contains call URLSearchParams in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 221 - order unresolved
    Note over S,U: Source contains call has in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 222 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 231 - order unresolved
    Note over S,U: Source contains call AbortController in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 233 - order unresolved
    Note over S,U: Source contains call resolve in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 234 - order unresolved
    Note over S,U: Source contains call then in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 235 - order unresolved
    Note over S,U: Source contains call fetchPrePlayQueue in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 235 - order unresolved
    Note over S,U: Source contains call catch in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 236 - order unresolved
    Note over S,U: Source contains call then in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 237 - order unresolved
    Note over S,U: Source contains call setDecided in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 238 - order unresolved
    Note over S,U: Source contains call abort in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 240 - order unresolved
    Note over S,U: Source contains call URL in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 2577 - order unresolved
    Note over S,U: Source contains call set in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 2581 - order unresolved
    Note over S,U: Source contains call String in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 2581 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 2581 - order unresolved
    Note over S,U: Source contains call floor in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 2581 - order unresolved
    Note over S,U: Source contains call trim in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 2571 - order unresolved
    Note over S,U: Source contains call Number in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 2572 - order unresolved
    Note over S,U: Source contains call isFinite in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 2573 - order unresolved
    Note over S,U: Source contains call floor in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 2573 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 76 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 78 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 79 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 80 - order unresolved
    Note over S,U: Source contains call useInRouterContext in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 83 - order unresolved
    Note over S,U: Source contains call usePrefersReducedMotion in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 86 - order unresolved
    Note over S,U: Source contains call motionForChange in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 87 - order unresolved
    Note over S,U: Source contains call useTrackChangeMotion in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 87 - order unresolved
    Note over S,U: Source contains call useAmbientMotion in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 89 - order unresolved
    Note over S,U: Source contains call useLayers in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 100 - order unresolved
    Note over S,U: Source contains call artworkKey in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 104 - order unresolved
    Note over S,U: Source contains call useVisualChoice in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 105 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 106 - order unresolved
    Note over S,U: Source contains call setVisualArt in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 107 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 145 - order unresolved
    Note over S,U: Source contains call splitsLetters in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 160 - order unresolved
    Note over S,U: Source contains call mediaPath in internal/web/app/src/areas/viewer/player/AudioStage.tsx at line 161 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 41 - order unresolved
    Note over S,U: Source contains call buildRouteDetailModel in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 43 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 49 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 50 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 51 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 52 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 53 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 54 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 55 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 56 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 57 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 58 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 59 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 60 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 67 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 71 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 78 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 81 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 86 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 88 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/InfoOverlay.tsx at line 90 - order unresolved
    Note over S,U: Source contains call lazyRoute in internal/web/app/src/areas/viewer/player/LazyPlayerPage.ts at line 6 - order unresolved
    Note over S,U: Source contains call preload in internal/web/app/src/areas/viewer/player/preload.ts at line 9 - order unresolved
    Note over S,U: Source contains call catch in internal/web/app/src/areas/viewer/player/preload.ts at line 9 - order unresolved
    Note over S,U: Source contains call navigate in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 2049 - order unresolved
    Note over S,U: Source contains call navigate in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 2050 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 1503 - order unresolved
    Note over S,U: Source contains call runQueueAction in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 1506 - order unresolved
    Note over S,U: Source contains call runCatalogAdvance in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 1508 - order unresolved
    Note over S,U: Source contains call goToQueueItem in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 1508 - order unresolved
    Note over S,U: Source contains call runCatalogAdvance in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 1510 - order unresolved
    Note over S,U: Source contains call advanceToNext in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 1510 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 1534 - order unresolved
    Note over S,U: Source contains call runQueueAction in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 1536 - order unresolved
    Note over S,U: Source contains call runCatalogAdvance in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 1539 - order unresolved
    Note over S,U: Source contains call goToQueueItem in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 1539 - order unresolved
    Note over S,U: Source contains call runCatalogAdvance in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 1543 - order unresolved
    Note over S,U: Source contains call playItem in internal/web/app/src/areas/viewer/pages/PlayerPage.tsx at line 1543 - order unresolved
```
