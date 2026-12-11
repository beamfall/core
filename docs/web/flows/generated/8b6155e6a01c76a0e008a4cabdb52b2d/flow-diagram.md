# Player auto\-skip of intro/credits segments with skipped toast — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:efbe5dbe6004fab2e549142092b9223e -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/viewer/lib/transport\.ts:276; symbol: AUTO\_SKIP\_SEGMENT\_KINDS; span SHA256: 2e633e03c2e4350e761a44c3004dc3188aa3f7905718c7e9dfa7924147ecc96a.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 8b6155e6a01c76a0e008a4cabdb52b2d
    Note over S,U: Source contains call Set in internal/web/app/src/areas/viewer/lib/transport.ts at line 276 - order unresolved
    Note over S,U: Source contains call Set in internal/web/app/src/areas/viewer/lib/transport.ts at line 23 - order unresolved
    Note over S,U: Source contains call Boolean in internal/web/app/src/areas/viewer/lib/transport.ts at line 296 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/player/SkippedOverlay.tsx at line 31 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/player/SkippedOverlay.tsx at line 33 - order unresolved
    Note over S,U: Source contains call setTimeout in internal/web/app/src/areas/viewer/player/SkippedOverlay.tsx at line 34 - order unresolved
    Note over S,U: Source contains call clearTimeout in internal/web/app/src/areas/viewer/player/SkippedOverlay.tsx at line 35 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/SkippedOverlay.tsx at line 42 - order unresolved
    Note over S,U: Source contains call skippedLabelKey in internal/web/app/src/areas/viewer/player/SkippedOverlay.tsx at line 42 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/player/SkippedOverlay.tsx at line 45 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 72 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 75 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 76 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 78 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 80 - order unresolved
    Note over S,U: Source contains call isFinite in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 81 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 84 - order unresolved
    Note over S,U: Source contains call setSkipped in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 88 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 91 - order unresolved
    Note over S,U: Source contains call setSkipped in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 92 - order unresolved
    Note over S,U: Source contains call getWatchParty in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 191 - order unresolved
    Note over S,U: Source contains call trySkip in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 199 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 95 - order unresolved
    Note over S,U: Source contains call getWatchParty in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 99 - order unresolved
    Note over S,U: Source contains call setSkipped in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 101 - order unresolved
    Note over S,U: Source contains call autoSkipSegmentKey in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 107 - order unresolved
    Note over S,U: Source contains call markViewerIntent in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 109 - order unresolved
    Note over S,U: Source contains call setSkipped in internal/web/app/src/areas/viewer/player/useAutoSkip.ts at line 111 - order unresolved
```
