# Manage unmatched records: inbox, fix match, suppression — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:d3397ef2a6658591a75180b326e3647d -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/UnmatchedPage\.tsx:44; symbol: UnmatchedPage; span SHA256: 291cd556681df34fe7de2db62444f5e8829fef17ccee656c8b5c8514585cd6ce.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 9ea9caf14ba4eee1f30846a1994a3132
    Note over S,U: Source contains call useT in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 45 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 48 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 49 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 50 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 51 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 52 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 59 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 60 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 62 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 65 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 36 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 39 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 40 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 41 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 42 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 43 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/manage/pages/unmatched/SuppressionPanel.tsx at line 93 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/unmatched/SuppressionPanel.tsx at line 95 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/manage/pages/unmatched/SuppressionPanel.tsx at line 96 - order unresolved
    Note over S,U: Source contains call fetchUnmatchedQueuePages in internal/web/app/src/lib/graphql/manage.ts at line 1969 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 73 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 73 - order unresolved
    Note over S,U: Source contains call setLoading in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 75 - order unresolved
    Note over S,U: Source contains call all in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 77 - order unresolved
    Note over S,U: Source contains call fetchUnmatchedQueuePages in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 77 - order unresolved
    Note over S,U: Source contains call fetchLibraries in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 77 - order unresolved
    Note over S,U: Source contains call setItems in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 79 - order unresolved
    Note over S,U: Source contains call setComplete in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 80 - order unresolved
    Note over S,U: Source contains call setLibraries in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 81 - order unresolved
    Note over S,U: Source contains call setLibraryID in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 82 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 86 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 86 - order unresolved
    Note over S,U: Source contains call setLoading in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 89 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 151 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 152 - order unresolved
    Note over S,U: Source contains call setWriting in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 153 - order unresolved
    Note over S,U: Source contains call allSettled in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 154 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 154 - order unresolved
    Note over S,U: Source contains call dismissUnmatched in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 154 - order unresolved
    Note over S,U: Source contains call reloadAfterWrite in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 155 - order unresolved
    Note over S,U: Source contains call some in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 156 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 156 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 156 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 161 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 163 - order unresolved
    Note over S,U: Source contains call setNotice in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 164 - order unresolved
    Note over S,U: Source contains call setWriting in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 165 - order unresolved
    Note over S,U: Source contains call runHealthBulkOp in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 168 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 171 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 171 - order unresolved
    Note over S,U: Source contains call reloadAfterWrite in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 173 - order unresolved
    Note over S,U: Source contains call setNotice in internal/web/app/src/areas/manage/pages/UnmatchedPage.tsx at line 174 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 45 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 45 - order unresolved
    Note over S,U: Source contains call all in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 47 - order unresolved
    Note over S,U: Source contains call fetchUnmatchedRecords in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 48 - order unresolved
    Note over S,U: Source contains call fetchUnmatchedSuppressions in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 49 - order unresolved
    Note over S,U: Source contains call setRecords in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 51 - order unresolved
    Note over S,U: Source contains call setSuppressions in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 52 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 53 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 55 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 55 - order unresolved
    Note over S,U: Source contains call setNotice in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 66 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 66 - order unresolved
    Note over S,U: Source contains call setActiveID in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 67 - order unresolved
    Note over S,U: Source contains call load in internal/web/app/src/areas/manage/pages/unmatched/RecordInbox.tsx at line 68 - order unresolved
```
