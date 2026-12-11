# Manage field locks — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:e35f7b44d54280c504b07d7dc8194888 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/FieldLocksPage\.tsx:43; symbol: FieldLocksPage; span SHA256: 629fe5a8e1682004ada517a9e50ed36652f52d34446b7e26053fc1b83ad6cb3b.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 0d4e8f99d8c0f2f17e34c9a664bcb1cf
    Note over S,U: Source contains call useT at line 44 - order unresolved
    Note over S,U: Source contains call useState at line 45 - order unresolved
    Note over S,U: Source contains call useState at line 47 - order unresolved
    Note over S,U: Source contains call useState at line 50 - order unresolved
    Note over S,U: Source contains call useState at line 51 - order unresolved
    Note over S,U: Source contains call useState at line 52 - order unresolved
    Note over S,U: Source contains call useRef at line 54 - order unresolved
    Note over S,U: Source contains call t at line 25 - order unresolved
    Note over S,U: Source contains call replace at line 26 - order unresolved
    Note over S,U: Source contains call async at line 56 - order unresolved
    Note over S,U: Source contains call setError at line 57 - order unresolved
    Note over S,U: Source contains call trim at line 58 - order unresolved
    Note over S,U: Source contains call setLoadedID at line 62 - order unresolved
    Note over S,U: Source contains call setLocks at line 63 - order unresolved
    Note over S,U: Source contains call setMeta at line 64 - order unresolved
    Note over S,U: Source contains call setLoading at line 65 - order unresolved
    Note over S,U: Source contains call all at line 67 - order unresolved
    Note over S,U: Source contains call fetchMediaFieldLocks at line 68 - order unresolved
    Note over S,U: Source contains call fetchMediaMetadata at line 70 - order unresolved
    Note over S,U: Source contains call catch at line 70 - order unresolved
    Note over S,U: Source contains call resolve at line 71 - order unresolved
    Note over S,U: Source contains call setLoadedID at line 74 - order unresolved
    Note over S,U: Source contains call setLocks at line 75 - order unresolved
    Note over S,U: Source contains call setMeta at line 76 - order unresolved
    Note over S,U: Source contains call setError at line 78 - order unresolved
    Note over S,U: Source contains call t at line 78 - order unresolved
    Note over S,U: Source contains call setLoading at line 80 - order unresolved
    Note over S,U: Source contains call async at line 93 - order unresolved
    Note over S,U: Source contains call setError at line 94 - order unresolved
    Note over S,U: Source contains call setBusyField at line 99 - order unresolved
    Note over S,U: Source contains call setMediaFieldLock at line 101 - order unresolved
    Note over S,U: Source contains call setLocks at line 102 - order unresolved
    Note over S,U: Source contains call setError at line 104 - order unresolved
    Note over S,U: Source contains call t at line 104 - order unresolved
    Note over S,U: Source contains call setBusyField at line 106 - order unresolved
```
