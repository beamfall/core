# Manage rename: pattern preview, batch rename managed paths, undo — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:a7ee900810878723a59ba48b854a0455 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/lib/powertools\.ts:95; symbol: BATCH\_RENAME\_MUTATION; span SHA256: e5dd76e8dbf66d08a67333fab549d2fe731dd892ba3f96313995cd7a069e2b96.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 22599c7f8807f3dd5b813ad23f4c85e0
    Note over S,U: Source contains call split in internal/web/app/src/areas/manage/lib/renamePattern.ts at line 66 - order unresolved
    Note over S,U: Source contains call join in internal/web/app/src/areas/manage/lib/renamePattern.ts at line 66 - order unresolved
    Note over S,U: Source contains call padNumber in internal/web/app/src/areas/manage/lib/renamePattern.ts at line 69 - order unresolved
    Note over S,U: Source contains call includes in internal/web/app/src/areas/manage/lib/renamePattern.ts at line 72 - order unresolved
    Note over S,U: Source contains call String in internal/web/app/src/areas/manage/lib/renamePattern.ts at line 53 - order unresolved
    Note over S,U: Source contains call padStart in internal/web/app/src/areas/manage/lib/renamePattern.ts at line 54 - order unresolved
    Note over S,U: Source contains call lastIndexOf in internal/web/app/src/areas/manage/lib/renamePattern.ts at line 47 - order unresolved
    Note over S,U: Source contains call slice in internal/web/app/src/areas/manage/lib/renamePattern.ts at line 49 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 410 - order unresolved
    Note over S,U: Source contains call onChange in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 427 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 447 - order unresolved
    Note over S,U: Source contains call parseInt in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 460 - order unresolved
    Note over S,U: Source contains call isFinite in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 461 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 462 - order unresolved
    Note over S,U: Source contains call min in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 462 - order unresolved
    Note over S,U: Source contains call onChange in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 464 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 60 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 62 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 63 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 66 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 67 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 68 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 69 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 71 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 77 - order unresolved
    Note over S,U: Source contains call trim in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 81 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 83 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 84 - order unresolved
    Note over S,U: Source contains call fetchLibraries in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 86 - order unresolved
    Note over S,U: Source contains call setLibraries in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 87 - order unresolved
    Note over S,U: Source contains call setLibraryID in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 88 - order unresolved
    Note over S,U: Source contains call setLoadError in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 90 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 90 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 96 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 96 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 95 - order unresolved
    Note over S,U: Source contains call previewRenames in internal/web/app/src/areas/manage/pages/RenamePage.tsx at line 95 - order unresolved
```
