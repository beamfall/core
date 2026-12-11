# Manage bulk edit and organize with preview and confirm — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:cd6b0423d52695913011c6c64a67c4af -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/BulkOpsPage\.tsx:119; symbol: BulkEditSection; span SHA256: db6aa577ed3727de44cd02a2fddc9566e2c559aec93bd596e853da77ea69bd77.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 6dfceb70ed5574fc0dd74165b30a0088
    Note over S,U: Source contains call useT at line 120 - order unresolved
    Note over S,U: Source contains call useSession at line 121 - order unresolved
    Note over S,U: Source contains call useState at line 123 - order unresolved
    Note over S,U: Source contains call useState at line 124 - order unresolved
    Note over S,U: Source contains call useState at line 126 - order unresolved
    Note over S,U: Source contains call useState at line 127 - order unresolved
    Note over S,U: Source contains call useState at line 130 - order unresolved
    Note over S,U: Source contains call useT at line 64 - order unresolved
    Note over S,U: Source contains call useState at line 65 - order unresolved
    Note over S,U: Source contains call useState at line 67 - order unresolved
    Note over S,U: Source contains call useState at line 68 - order unresolved
    Note over S,U: Source contains call useT at line 433 - order unresolved
    Note over S,U: Source contains call t at line 445 - order unresolved
    Note over S,U: Source contains call t at line 449 - order unresolved
    Note over S,U: Source contains call useT at line 275 - order unresolved
    Note over S,U: Source contains call useState at line 277 - order unresolved
    Note over S,U: Source contains call useState at line 278 - order unresolved
    Note over S,U: Source contains call useState at line 280 - order unresolved
    Note over S,U: Source contains call useState at line 281 - order unresolved
    Note over S,U: Source contains call useState at line 282 - order unresolved
    Note over S,U: Source contains call useEffect at line 284 - order unresolved
    Note over S,U: Source contains call async at line 286 - order unresolved
    Note over S,U: Source contains call fetchLibraries at line 288 - order unresolved
    Note over S,U: Source contains call setLibraries at line 290 - order unresolved
    Note over S,U: Source contains call setLibraryID at line 291 - order unresolved
    Note over S,U: Source contains call setError at line 293 - order unresolved
    Note over S,U: Source contains call t at line 293 - order unresolved
    Note over S,U: Source contains call map at line 53 - order unresolved
    Note over S,U: Source contains call join at line 53 - order unresolved
    Note over S,U: Source contains call trim at line 139 - order unresolved
    Note over S,U: Source contains call setBatch at line 71 - order unresolved
    Note over S,U: Source contains call setUndone at line 72 - order unresolved
    Note over S,U: Source contains call async at line 75 - order unresolved
    Note over S,U: Source contains call setError at line 77 - order unresolved
    Note over S,U: Source contains call setUndoing at line 78 - order unresolved
    Note over S,U: Source contains call undoBatch at line 80 - order unresolved
    Note over S,U: Source contains call setBatch at line 81 - order unresolved
    Note over S,U: Source contains call setUndone at line 82 - order unresolved
    Note over S,U: Source contains call setError at line 84 - order unresolved
    Note over S,U: Source contains call t at line 84 - order unresolved
    Note over S,U: Source contains call setUndoing at line 86 - order unresolved
```
