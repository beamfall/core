# Manage operations: jobs, schedules, folder watcher — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:32a97d2cf6162675c626e9cf9dbd73e5 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/lib/schedule\.ts:48; symbol: TriggerFields; span SHA256: ca19feaf51a5b803a084aabbd6aebdde46ffcd58516ea0c62e1b87465a3acd35.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow c0e0b5fbe9dbf1708db4cb766307d1e1
    Note over S,U: Source contains call Date in internal/web/app/src/areas/manage/lib/schedule.ts at line 93 - order unresolved
    Note over S,U: Source contains call isNaN in internal/web/app/src/areas/manage/lib/schedule.ts at line 94 - order unresolved
    Note over S,U: Source contains call getTime in internal/web/app/src/areas/manage/lib/schedule.ts at line 94 - order unresolved
    Note over S,U: Source contains call toLocaleString in internal/web/app/src/areas/manage/lib/schedule.ts at line 95 - order unresolved
    Note over S,U: Source contains call String in internal/web/app/src/areas/manage/lib/schedule.ts at line 23 - order unresolved
    Note over S,U: Source contains call padStart in internal/web/app/src/areas/manage/lib/schedule.ts at line 23 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 89 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 91 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 92 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 94 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 95 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 96 - order unresolved
    Note over S,U: Source contains call setLoading in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 97 - order unresolved
    Note over S,U: Source contains call setJobs in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 99 - order unresolved
    Note over S,U: Source contains call fetchJobs in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 99 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 101 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 101 - order unresolved
    Note over S,U: Source contains call setLoading in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 103 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 109 - order unresolved
    Note over S,U: Source contains call load in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 110 - order unresolved
    Note over S,U: Source contains call some in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 113 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 116 - order unresolved
    Note over S,U: Source contains call setInterval in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 118 - order unresolved
    Note over S,U: Source contains call load in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 119 - order unresolved
    Note over S,U: Source contains call clearInterval in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 121 - order unresolved
    Note over S,U: Source contains call load in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 127 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 128 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 133 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 138 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 139 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 140 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 147 - order unresolved
    Note over S,U: Source contains call jobKindLabel in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 150 - order unresolved
    Note over S,U: Source contains call jobStatusState in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 159 - order unresolved
    Note over S,U: Source contains call jobStatusLabel in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 160 - order unresolved
    Note over S,U: Source contains call jobProgressDetail in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 164 - order unresolved
    Note over S,U: Source contains call parseInt in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 462 - order unresolved
    Note over S,U: Source contains call isFinite in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 463 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 463 - order unresolved
    Note over S,U: Source contains call min in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 463 - order unresolved
    Note over S,U: Source contains call onChange in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 464 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 284 - order unresolved
    Note over S,U: Source contains call triggerFieldsFrom in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 286 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 287 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 288 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 290 - order unresolved
    Note over S,U: Source contains call setKind in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 291 - order unresolved
    Note over S,U: Source contains call setFields in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 292 - order unresolved
    Note over S,U: Source contains call triggerFieldsFrom in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 292 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 178 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 180 - order unresolved
    Note over S,U: Source contains call Map in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 181 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 182 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 472 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 474 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 475 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 206 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 207 - order unresolved
    Note over S,U: Source contains call setScheduleEnabled in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 209 - order unresolved
    Note over S,U: Source contains call setSchedules in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 210 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 211 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 214 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 214 - order unresolved
    Note over S,U: Source contains call setSaved in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 296 - order unresolved
    Note over S,U: Source contains call setFields in internal/web/app/src/areas/manage/pages/OperationsPage.tsx at line 297 - order unresolved
```
