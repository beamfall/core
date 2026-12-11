# Viewer full library browse: sort, filters, grouping, virtual grid — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:5b0d2ac12fe121fe626124cacee60bca -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/viewer/components/useVirtualGrid\.ts:22; symbol: VIRTUAL\_GRID\_COLUMN\_MIN; span SHA256: 87590b98abc150d2bb68da279e1fa3abe4e7ee1db2f02213a61255815d87e645.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 89e5f11cc94f6f133a5558cd0f4edf61
    Note over S,U: Source contains call getComputedStyle in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 62 - order unresolved
    Note over S,U: Source contains call includes in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 64 - order unresolved
    Note over S,U: Source contains call split in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 65 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 65 - order unresolved
    Note over S,U: Source contains call readColumnGap in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 68 - order unresolved
    Note over S,U: Source contains call readColumnMin in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 69 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 71 - order unresolved
    Note over S,U: Source contains call floor in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 71 - order unresolved
    Note over S,U: Source contains call getComputedStyle in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 38 - order unresolved
    Note over S,U: Source contains call parseFloat in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 39 - order unresolved
    Note over S,U: Source contains call isFinite in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 40 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 381 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 382 - order unresolved
    Note over S,U: Source contains call usePosterSize in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 387 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 389 - order unresolved
    Note over S,U: Source contains call keys in internal/web/app/src/areas/viewer/lib/libraryBrowse.ts at line 306 - order unresolved
    Note over S,U: Source contains call keys in internal/web/app/src/areas/viewer/lib/libraryBrowse.ts at line 320 - order unresolved
    Note over S,U: Source contains call browseQuery in internal/web/app/src/areas/viewer/lib/libraryBrowse.ts at line 321 - order unresolved
    Note over S,U: Source contains call includes in internal/web/app/src/areas/viewer/lib/libraryBrowse.ts at line 119 - order unresolved
    Note over S,U: Source contains call getItem in internal/web/app/src/areas/viewer/lib/libraryBrowse.ts at line 358 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/areas/viewer/lib/libraryBrowse.ts at line 362 - order unresolved
    Note over S,U: Source contains call setItem in internal/web/app/src/areas/viewer/lib/libraryBrowse.ts at line 374 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 130 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 131 - order unresolved
    Note over S,U: Source contains call useNavigate in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 132 - order unresolved
    Note over S,U: Source contains call useViewerIdentity in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 133 - order unresolved
    Note over S,U: Source contains call useSearchParams in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 134 - order unresolved
    Note over S,U: Source contains call useTimelineField in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 137 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 66 - order unresolved
    Note over S,U: Source contains call useParams in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 67 - order unresolved
    Note over S,U: Source contains call useLocation in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 68 - order unresolved
    Note over S,U: Source contains call useSession in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 69 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 74 - order unresolved
    Note over S,U: Source contains call findNodeBySlug in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 78 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 79 - order unresolved
    Note over S,U: Source contains call nodePath in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 83 - order unresolved
    Note over S,U: Source contains call nodeSlug in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 86 - order unresolved
    Note over S,U: Source contains call nodePath in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 89 - order unresolved
    Note over S,U: Source contains call isKaraokeLibrary in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 96 - order unresolved
    Note over S,U: Source contains call nodePath in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 97 - order unresolved
    Note over S,U: Source contains call randomUUID in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 550 - order unresolved
    Note over S,U: Source contains call String in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 552 - order unresolved
    Note over S,U: Source contains call now in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 552 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 390 - order unresolved
    Note over S,U: Source contains call set in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 394 - order unresolved
    Note over S,U: Source contains call delete in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 395 - order unresolved
    Note over S,U: Source contains call readGap in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 397 - order unresolved
    Note over S,U: Source contains call readColumns in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 398 - order unresolved
    Note over S,U: Source contains call delete in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 404 - order unresolved
    Note over S,U: Source contains call Map in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 410 - order unresolved
    Note over S,U: Source contains call min in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 414 - order unresolved
    Note over S,U: Source contains call keys in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 417 - order unresolved
    Note over S,U: Source contains call floor in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 418 - order unresolved
    Note over S,U: Source contains call variableGridWindow in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 422 - order unresolved
    Note over S,U: Source contains call readCardHeight in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 433 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 437 - order unresolved
    Note over S,U: Source contains call set in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 440 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 442 - order unresolved
    Note over S,U: Source contains call set in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 443 - order unresolved
    Note over S,U: Source contains call estimateCardHeight in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 446 - order unresolved
    Note over S,U: Source contains call ceil in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 448 - order unresolved
    Note over S,U: Source contains call getBoundingClientRect in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 450 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 453 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 454 - order unresolved
    Note over S,U: Source contains call min in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 455 - order unresolved
    Note over S,U: Source contains call min in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 456 - order unresolved
    Note over S,U: Source contains call floor in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 456 - order unresolved
    Note over S,U: Source contains call min in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 457 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 459 - order unresolved
    Note over S,U: Source contains call ceil in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 459 - order unresolved
    Note over S,U: Source contains call windowRows in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 461 - order unresolved
    Note over S,U: Source contains call min in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 470 - order unresolved
    Note over S,U: Source contains call min in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 471 - order unresolved
    Note over S,U: Source contains call ceil in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 472 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 473 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 479 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 480 - order unresolved
    Note over S,U: Source contains call requestAnimationFrame in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 506 - order unresolved
    Note over S,U: Source contains call compute in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 508 - order unresolved
    Note over S,U: Source contains call setWindowState in internal/web/app/src/areas/viewer/components/useVirtualGrid.ts at line 509 - order unresolved
    Note over S,U: Source contains call setStarting in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 367 - order unresolved
    Note over S,U: Source contains call startPlayQueue in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 369 - order unresolved
    Note over S,U: Source contains call newSeed in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 370 - order unresolved
    Note over S,U: Source contains call navigate in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 375 - order unresolved
    Note over S,U: Source contains call mediaPath in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 375 - order unresolved
    Note over S,U: Source contains call navTitleFor in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 376 - order unresolved
    Note over S,U: Source contains call setFailed in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 380 - order unresolved
    Note over S,U: Source contains call setStarting in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 382 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 391 - order unresolved
    Note over S,U: Source contains call has in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 395 - order unresolved
    Note over S,U: Source contains call has in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 397 - order unresolved
    Note over S,U: Source contains call push in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 399 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 399 - order unresolved
    Note over S,U: Source contains call playQueueOf in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 400 - order unresolved
    Note over S,U: Source contains call set in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 401 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 139 - order unresolved
    Note over S,U: Source contains call parseBrowseState in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 139 - order unresolved
    Note over S,U: Source contains call browseStateParams in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 351 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 352 - order unresolved
    Note over S,U: Source contains call set in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 353 - order unresolved
    Note over S,U: Source contains call setSearchParams in internal/web/app/src/areas/viewer/pages/LibraryBrowsePage.tsx at line 354 - order unresolved
```
