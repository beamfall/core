# Viewer home and node browse: manifest layout, sections, hero — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:c37d8827514c653c240c6de3f5708c4e -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/viewer/components/FilterBar\.tsx:11; symbol: FilterBar; span SHA256: a05dc4ffb51e8914d4a20896ac942330016731ce8a9440707383e1be4ee7eb00.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow e9b164fba48705f4d491078997ee3846
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/areas/viewer/components/FilterBar.tsx at line 21 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/areas/viewer/components/FilterBar.tsx at line 28 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/viewer/components/FilterBar.tsx at line 30 - order unresolved
    Note over S,U: Source contains call onToggle in internal/web/app/src/areas/viewer/components/FilterBar.tsx at line 37 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/areas/viewer/components/FilterBar.tsx at line 40 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/components/Hero.tsx at line 46 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/areas/viewer/components/Hero.tsx at line 47 - order unresolved
    Note over S,U: Source contains call useNavigate in internal/web/app/src/areas/viewer/components/Hero.tsx at line 48 - order unresolved
    Note over S,U: Source contains call useViewerIdentity in internal/web/app/src/areas/viewer/components/Hero.tsx at line 49 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/Hero.tsx at line 50 - order unresolved
    Note over S,U: Source contains call useSpoilerGuard in internal/web/app/src/areas/viewer/components/Hero.tsx at line 51 - order unresolved
    Note over S,U: Source contains call isSpoilerCandidate in internal/web/app/src/areas/viewer/components/Hero.tsx at line 51 - order unresolved
    Note over S,U: Source contains call state in internal/web/app/src/areas/viewer/components/Hero.tsx at line 52 - order unresolved
    Note over S,U: Source contains call artworkSlotURL in internal/web/app/src/areas/viewer/components/Hero.tsx at line 57 - order unresolved
    Note over S,U: Source contains call cardHeading in internal/web/app/src/areas/viewer/components/Hero.tsx at line 59 - order unresolved
    Note over S,U: Source contains call cardRating in internal/web/app/src/areas/viewer/components/Hero.tsx at line 60 - order unresolved
    Note over S,U: Source contains call serverDurationSummary in internal/web/app/src/areas/viewer/components/Hero.tsx at line 64 - order unresolved
    Note over S,U: Source contains call heroRuntime in internal/web/app/src/areas/viewer/components/Hero.tsx at line 65 - order unresolved
    Note over S,U: Source contains call cardByline in internal/web/app/src/areas/viewer/components/Hero.tsx at line 67 - order unresolved
    Note over S,U: Source contains call String in internal/web/app/src/areas/viewer/components/Hero.tsx at line 68 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/components/Hero.tsx at line 71 - order unresolved
    Note over S,U: Source contains call trim in internal/web/app/src/areas/viewer/components/Hero.tsx at line 72 - order unresolved
    Note over S,U: Source contains call includes in internal/web/app/src/areas/viewer/components/Hero.tsx at line 77 - order unresolved
    Note over S,U: Source contains call useViewerIdentity in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 124 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 125 - order unresolved
    Note over S,U: Source contains call useExperienceLens in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 126 - order unresolved
    Note over S,U: Source contains call useEngagementEpoch in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 129 - order unresolved
    Note over S,U: Source contains call useGridChoices in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 130 - order unresolved
    Note over S,U: Source contains call sectionCacheKey in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 132 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 142 - order unresolved
    Note over S,U: Source contains call useContinueWatchingRemoved in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 154 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 156 - order unresolved
    Note over S,U: Source contains call AbortController in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 158 - order unresolved
    Note over S,U: Source contains call from in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 311 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 311 - order unresolved
    Note over S,U: Source contains call viewerCacheEntries in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 76 - order unresolved
    Note over S,U: Source contains call startsWith in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 77 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 78 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 55 - order unresolved
    Note over S,U: Source contains call useSession in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 56 - order unresolved
    Note over S,U: Source contains call useLibraryHasFeeds in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 57 - order unresolved
    Note over S,U: Source contains call useServerRecoveryEpoch in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 59 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 60 - order unresolved
    Note over S,U: Source contains call useExperienceLens in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 61 - order unresolved
    Note over S,U: Source contains call Boolean in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 62 - order unresolved
    Note over S,U: Source contains call useNavigationType in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 66 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 67 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 70 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 72 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 73 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 74 - order unresolved
    Note over S,U: Source contains call setFilterState in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 94 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 97 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 100 - order unresolved
    Note over S,U: Source contains call has in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 100 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 101 - order unresolved
    Note over S,U: Source contains call sectionMatchesLens in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 101 - order unresolved
    Note over S,U: Source contains call Set in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 105 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 105 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 105 - order unresolved
    Note over S,U: Source contains call has in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 105 - order unresolved
    Note over S,U: Source contains call warn in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 106 - order unresolved
    Note over S,U: Source contains call slice in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 108 - order unresolved
    Note over S,U: Source contains call findHomeRecentSection in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 110 - order unresolved
    Note over S,U: Source contains call some in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 114 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 115 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 118 - order unresolved
    Note over S,U: Source contains call warn in internal/web/app/src/areas/viewer/components/LayoutView.tsx at line 122 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/areas/viewer/components/SectionView.tsx at line 60 - order unresolved
    Note over S,U: Source contains call useNavigate in internal/web/app/src/areas/viewer/components/SectionView.tsx at line 61 - order unresolved
    Note over S,U: Source contains call isRankedShelf in internal/web/app/src/areas/viewer/components/SectionView.tsx at line 65 - order unresolved
    Note over S,U: Source contains call escape in internal/web/app/src/areas/viewer/lib/renderFocus.ts at line 49 - order unresolved
    Note over S,U: Source contains call replace in internal/web/app/src/areas/viewer/lib/renderFocus.ts at line 51 - order unresolved
    Note over S,U: Source contains call Set in internal/web/app/src/areas/viewer/lib/sections.ts at line 12 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 38 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 39 - order unresolved
    Note over S,U: Source contains call useParams in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 40 - order unresolved
    Note over S,U: Source contains call useSession in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 41 - order unresolved
    Note over S,U: Source contains call useExperienceLens in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 42 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 43 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 52 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 60 - order unresolved
    Note over S,U: Source contains call findNodeBySlug in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 64 - order unresolved
    Note over S,U: Source contains call nodeSlug in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 70 - order unresolved
    Note over S,U: Source contains call nodePath in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 71 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 74 - order unresolved
    Note over S,U: Source contains call isKaraokeLibrary in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 77 - order unresolved
    Note over S,U: Source contains call isLiveLibrary in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 79 - order unresolved
    Note over S,U: Source contains call navigate in internal/web/app/src/areas/viewer/components/Hero.tsx at line 85 - order unresolved
    Note over S,U: Source contains call mediaPath in internal/web/app/src/areas/viewer/components/Hero.tsx at line 85 - order unresolved
    Note over S,U: Source contains call navTitleFor in internal/web/app/src/areas/viewer/components/Hero.tsx at line 87 - order unresolved
    Note over S,U: Source contains call navigate in internal/web/app/src/areas/viewer/components/Hero.tsx at line 91 - order unresolved
    Note over S,U: Source contains call entityLinkState in internal/web/app/src/areas/viewer/components/Hero.tsx at line 92 - order unresolved
    Note over S,U: Source contains call clearTimeout in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 171 - order unresolved
    Note over S,U: Source contains call abort in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 172 - order unresolved
    Note over S,U: Source contains call setItems in internal/web/app/src/areas/viewer/components/HydratedSection.tsx at line 177 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/viewer/components/SectionView.tsx at line 92 - order unresolved
    Note over S,U: Source contains call sectionQueue in internal/web/app/src/areas/viewer/components/SectionView.tsx at line 92 - order unresolved
    Note over S,U: Source contains call seeAllTargetFor in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 86 - order unresolved
    Note over S,U: Source contains call nodePath in internal/web/app/src/areas/viewer/pages/BrowsePage.tsx at line 90 - order unresolved
```
