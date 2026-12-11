# Manage trash: restore, purge and reversible activity — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:18ede8bc22ccbe2bc90020f3cd1199ed -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/TrashPage\.tsx:586; symbol: ActivitySection; span SHA256: 3e2fc884c05c8129d8711b4459d6edb419f3d3df241580fc199f55605564e3e4.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow b0c5440f654fa21d739d5b2b5c585f3b
    Note over S,U: Source contains call useT at line 597 - order unresolved
    Note over S,U: Source contains call useState at line 599 - order unresolved
    Note over S,U: Source contains call useState at line 600 - order unresolved
    Note over S,U: Source contains call useT at line 448 - order unresolved
    Note over S,U: Source contains call useState at line 450 - order unresolved
    Note over S,U: Source contains call useState at line 451 - order unresolved
    Note over S,U: Source contains call useState at line 452 - order unresolved
    Note over S,U: Source contains call useState at line 453 - order unresolved
    Note over S,U: Source contains call Set at line 62 - order unresolved
    Note over S,U: Source contains call useT at line 117 - order unresolved
    Note over S,U: Source contains call useState at line 119 - order unresolved
    Note over S,U: Source contains call useState at line 120 - order unresolved
    Note over S,U: Source contains call useState at line 121 - order unresolved
    Note over S,U: Source contains call useState at line 122 - order unresolved
    Note over S,U: Source contains call useRef at line 123 - order unresolved
    Note over S,U: Source contains call async at line 473 - order unresolved
    Note over S,U: Source contains call setError at line 474 - order unresolved
    Note over S,U: Source contains call setPurged at line 475 - order unresolved
    Note over S,U: Source contains call setError at line 477 - order unresolved
    Note over S,U: Source contains call t at line 477 - order unresolved
    Note over S,U: Source contains call setBusy at line 480 - order unresolved
    Note over S,U: Source contains call purgeTrash at line 482 - order unresolved
    Note over S,U: Source contains call toISOString at line 482 - order unresolved
    Note over S,U: Source contains call setPurged at line 483 - order unresolved
    Note over S,U: Source contains call setAcknowledged at line 484 - order unresolved
    Note over S,U: Source contains call setBefore at line 485 - order unresolved
    Note over S,U: Source contains call onPurged at line 486 - order unresolved
    Note over S,U: Source contains call setError at line 488 - order unresolved
    Note over S,U: Source contains call t at line 488 - order unresolved
    Note over S,U: Source contains call setBusy at line 490 - order unresolved
    Note over S,U: Source contains call async at line 155 - order unresolved
    Note over S,U: Source contains call setError at line 156 - order unresolved
    Note over S,U: Source contains call setRestoringID at line 157 - order unresolved
    Note over S,U: Source contains call restoreMedia at line 161 - order unresolved
    Note over S,U: Source contains call load at line 162 - order unresolved
    Note over S,U: Source contains call setActivityRefreshKey at line 163 - order unresolved
    Note over S,U: Source contains call setError at line 165 - order unresolved
    Note over S,U: Source contains call t at line 165 - order unresolved
    Note over S,U: Source contains call setRestoringID at line 167 - order unresolved
    Note over S,U: Source contains call async at line 262 - order unresolved
    Note over S,U: Source contains call setError at line 263 - order unresolved
    Note over S,U: Source contains call setBusy at line 264 - order unresolved
    Note over S,U: Source contains call undoVersionMerge at line 266 - order unresolved
    Note over S,U: Source contains call onUndone at line 267 - order unresolved
    Note over S,U: Source contains call setError at line 269 - order unresolved
    Note over S,U: Source contains call t at line 269 - order unresolved
    Note over S,U: Source contains call setBusy at line 271 - order unresolved
    Note over S,U: Source contains call useMemo at line 618 - order unresolved
```
