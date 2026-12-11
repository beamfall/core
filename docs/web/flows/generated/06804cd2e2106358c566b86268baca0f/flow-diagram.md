# Manage restrictions — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:81591007b037041f06a2388546b4035c -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/RestrictionsPage\.tsx:22; symbol: RestrictionsPage; span SHA256: 417dbc6d2a1bbd8599adf1cdd5447cc8a1ddd58b2d00abca38ee259921f56a2a.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 06804cd2e2106358c566b86268baca0f
    Note over S,U: Source contains call useT in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 23 - order unresolved
    Note over S,U: Source contains call useSession in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 24 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 28 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 29 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 30 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 31 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 32 - order unresolved
    Note over S,U: Source contains call signalOrCommitted in internal/web/app/src/lib/graphql/viewer.ts at line 237 - order unresolved
    Note over S,U: Source contains call rebindCompatibility in internal/web/app/src/lib/graphql/viewer.ts at line 238 - order unresolved
    Note over S,U: Source contains call rebindCompatibility in internal/web/app/src/lib/graphql/viewer.ts at line 211 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 56 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 57 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 58 - order unresolved
    Note over S,U: Source contains call setSaved in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 59 - order unresolved
    Note over S,U: Source contains call relock in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 61 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 63 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 34 - order unresolved
    Note over S,U: Source contains call preventDefault in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 35 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 36 - order unresolved
    Note over S,U: Source contains call setSaved in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 37 - order unresolved
    Note over S,U: Source contains call setPin in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 39 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 41 - order unresolved
    Note over S,U: Source contains call reveal in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 43 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 44 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 44 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 46 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 48 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 49 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/manage/pages/RestrictionsPage.tsx at line 52 - order unresolved
```
