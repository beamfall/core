# Viewer entity detail page and not\-available state — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:006b61f503bce0588abf5d333fc16f6f -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/viewer/components/NotAvailable\.tsx:12; symbol: NotAvailable; span SHA256: bcc1fb11f85246e5aea8aaf1983829233de1717f09c48dc7c7b0bcd21e68c688.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 2dde8c97f28a6263f2ca97e2f2a0477e
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/components/NotAvailable.tsx at line 19 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/components/NotAvailable.tsx at line 22 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/components/NotAvailable.tsx at line 23 - order unresolved
    Note over S,U: Source contains call useParams in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 136 - order unresolved
    Note over S,U: Source contains call entityIdFromAddress in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 137 - order unresolved
    Note over S,U: Source contains call useLocation in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 138 - order unresolved
    Note over S,U: Source contains call useSession in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 139 - order unresolved
    Note over S,U: Source contains call useViewerIdentity in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 140 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 141 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 142 - order unresolved
    Note over S,U: Source contains call useNavigate in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 143 - order unresolved
    Note over S,U: Source contains call entityCacheKey in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 145 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 147 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 148 - order unresolved
    Note over S,U: Source contains call entityMediaCacheKey in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 150 - order unresolved
    Note over S,U: Source contains call readEntityPreview in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 157 - order unresolved
    Note over S,U: Source contains call findCachedSectionItem in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 158 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 160 - order unresolved
    Note over S,U: Source contains call entityFacts in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 163 - order unresolved
    Note over S,U: Source contains call textOverview in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 165 - order unresolved
    Note over S,U: Source contains call entitySummary in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 166 - order unresolved
    Note over S,U: Source contains call heroFields in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 167 - order unresolved
    Note over S,U: Source contains call heroGroups in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 172 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 175 - order unresolved
    Note over S,U: Source contains call some in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 179 - order unresolved
    Note over S,U: Source contains call listensOverLayout in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 184 - order unresolved
    Note over S,U: Source contains call layoutListsOnlyMedia in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 196 - order unresolved
    Note over S,U: Source contains call useListingRows in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 202 - order unresolved
    Note over S,U: Source contains call useRelationProbe in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 206 - order unresolved
    Note over S,U: Source contains call listsPlaysAlone in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 209 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 210 - order unresolved
    Note over S,U: Source contains call containerTrackRows in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 214 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 214 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 226 - order unresolved
    Note over S,U: Source contains call nextUpChild in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 227 - order unresolved
    Note over S,U: Source contains call nextUpFinished in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 231 - order unresolved
    Note over S,U: Source contains call rolledContainerLeft in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 231 - order unresolved
    Note over S,U: Source contains call seeAllTargetFor in internal/web/app/src/areas/viewer/pages/EntityPage.tsx at line 620 - order unresolved
```
