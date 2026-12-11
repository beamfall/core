# Viewer header live search with keyboard shortcut — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:e71473953fa4f9ba274a6c9c0a4133b8 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/viewer/components/HeaderSearch\.tsx:37; symbol: Cell; span SHA256: 3b7bbd9317fb2ac063f6d5a3e62b50b6060e672f1448364128bed90693a799f7.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 219ee2ba822318eb61cc59b0c0f9ce8f
    Note over S,U: Source contains call useI18n in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 53 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 54 - order unresolved
    Note over S,U: Source contains call useNavigate in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 55 - order unresolved
    Note over S,U: Source contains call useLocation in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 56 - order unresolved
    Note over S,U: Source contains call useViewerIdentity in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 57 - order unresolved
    Note over S,U: Source contains call useExperienceLens in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 58 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 62 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 63 - order unresolved
    Note over S,U: Source contains call useLiveSearch in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 64 - order unresolved
    Note over S,U: Source contains call useSearchShortcut in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 65 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 67 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 68 - order unresolved
    Note over S,U: Source contains call itemMatchesLens in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 68 - order unresolved
    Note over S,U: Source contains call groupSearchRows in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 74 - order unresolved
    Note over S,U: Source contains call slice in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 74 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 74 - order unresolved
    Note over S,U: Source contains call flatMap in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 78 - order unresolved
    Note over S,U: Source contains call searchRowPlayPath in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 79 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 97 - order unresolved
    Note over S,U: Source contains call setOpen in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 98 - order unresolved
    Note over S,U: Source contains call setQuery in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 99 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 105 - order unresolved
    Note over S,U: Source contains call playQueueOf in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 107 - order unresolved
    Note over S,U: Source contains call flatMap in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 107 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 107 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 107 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 287 - order unresolved
    Note over S,U: Source contains call useSpoilerGuard in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 289 - order unresolved
    Note over S,U: Source contains call isSpoilerCandidate in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 289 - order unresolved
    Note over S,U: Source contains call state in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 291 - order unresolved
    Note over S,U: Source contains call artworkSlotURL in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 293 - order unresolved
    Note over S,U: Source contains call cardByline in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 294 - order unresolved
    Note over S,U: Source contains call searchRowDetail in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 294 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 294 - order unresolved
    Note over S,U: Source contains call join in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 294 - order unresolved
    Note over S,U: Source contains call onActivate in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 300 - order unresolved
    Note over S,U: Source contains call artworkBucketURL in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 308 - order unresolved
    Note over S,U: Source contains call setImageFailed in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 309 - order unresolved
    Note over S,U: Source contains call onActivate in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 326 - order unresolved
    Note over S,U: Source contains call useLocation in internal/web/app/src/areas/viewer/components/ViewerActions.tsx at line 13 - order unresolved
    Note over S,U: Source contains call includes in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 231 - order unresolved
    Note over S,U: Source contains call trim in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 51 - order unresolved
    Note over S,U: Source contains call join in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 52 - order unresolved
    Note over S,U: Source contains call useHomeMediaView in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 53 - order unresolved
    Note over S,U: Source contains call stringify in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 54 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 55 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 57 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 58 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 59 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 62 - order unresolved
    Note over S,U: Source contains call abort in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 65 - order unresolved
    Note over S,U: Source contains call setLoadingMore in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 67 - order unresolved
    Note over S,U: Source contains call setMoreFailed in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 68 - order unresolved
    Note over S,U: Source contains call setSettled in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 70 - order unresolved
    Note over S,U: Source contains call setPending in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 71 - order unresolved
    Note over S,U: Source contains call setPending in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 75 - order unresolved
    Note over S,U: Source contains call AbortController in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 76 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 237 - order unresolved
    Note over S,U: Source contains call navTitleFor in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 114 - order unresolved
    Note over S,U: Source contains call queueWindow in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 117 - order unresolved
    Note over S,U: Source contains call rememberFullCatalogQueue in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 118 - order unresolved
    Note over S,U: Source contains call navigate in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 123 - order unresolved
    Note over S,U: Source contains call searchRowPlayPath in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 123 - order unresolved
    Note over S,U: Source contains call navigate in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 125 - order unresolved
    Note over S,U: Source contains call searchRowOpenPath in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 125 - order unresolved
    Note over S,U: Source contains call navTitleFor in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 128 - order unresolved
    Note over S,U: Source contains call entityLinkState in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 129 - order unresolved
    Note over S,U: Source contains call preventDefault in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 136 - order unresolved
    Note over S,U: Source contains call navigate in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 137 - order unresolved
    Note over S,U: Source contains call withExperienceModeParam in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 137 - order unresolved
    Note over S,U: Source contains call searchPagePath in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 137 - order unresolved
    Note over S,U: Source contains call preventDefault in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 139 - order unresolved
    Note over S,U: Source contains call setQuery in internal/web/app/src/areas/viewer/components/HeaderSearch.tsx at line 140 - order unresolved
    Note over S,U: Source contains call toLowerCase in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 241 - order unresolved
    Note over S,U: Source contains call isEditable in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 242 - order unresolved
    Note over S,U: Source contains call preventDefault in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 246 - order unresolved
    Note over S,U: Source contains call focus in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 247 - order unresolved
    Note over S,U: Source contains call select in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 248 - order unresolved
    Note over S,U: Source contains call setSettled in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 79 - order unresolved
    Note over S,U: Source contains call setPending in internal/web/app/src/areas/viewer/lib/useLiveSearch.ts at line 80 - order unresolved
```
