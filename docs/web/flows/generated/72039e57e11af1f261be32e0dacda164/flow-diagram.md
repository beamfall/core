# Viewer notifications inbox — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:022de9e1c3870011e548cee6056eaee1 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/viewer/pages/NotificationsPage\.tsx:23; symbol: NOTIFICATIONS\_CHANGED\_EVENT; span SHA256: 7dde5112c416d78842d0a78b8b573bc6866f08d7ac535b0bcf9c82ce0969e72c.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 72039e57e11af1f261be32e0dacda164
    Note over S,U: Source contains call useT at line 255 - order unresolved
    Note over S,U: Source contains call useState at line 257 - order unresolved
    Note over S,U: Source contains call useT at line 37 - order unresolved
    Note over S,U: Source contains call useNavigate at line 38 - order unresolved
    Note over S,U: Source contains call useSearchParams at line 39 - order unresolved
    Note over S,U: Source contains call get at line 40 - order unresolved
    Note over S,U: Source contains call useEffect at line 42 - order unresolved
    Note over S,U: Source contains call fetchNotification at line 45 - order unresolved
    Note over S,U: Source contains call then at line 45 - order unresolved
    Note over S,U: Source contains call navigate at line 49 - order unresolved
    Note over S,U: Source contains call mediaPath at line 49 - order unresolved
    Note over S,U: Source contains call setMissingEvent at line 51 - order unresolved
    Note over S,U: Source contains call setMissingEvent at line 55 - order unresolved
    Note over S,U: Source contains call useState at line 63 - order unresolved
    Note over S,U: Source contains call useState at line 64 - order unresolved
    Note over S,U: Source contains call useCallback at line 67 - order unresolved
    Note over S,U: Source contains call async at line 68 - order unresolved
    Note over S,U: Source contains call setError at line 69 - order unresolved
    Note over S,U: Source contains call setLoading at line 70 - order unresolved
    Note over S,U: Source contains call setNotifications at line 72 - order unresolved
    Note over S,U: Source contains call fetchNotifications at line 72 - order unresolved
    Note over S,U: Source contains call setError at line 74 - order unresolved
    Note over S,U: Source contains call t at line 74 - order unresolved
    Note over S,U: Source contains call setLoading at line 76 - order unresolved
    Note over S,U: Source contains call useEffect at line 82 - order unresolved
    Note over S,U: Source contains call refreshNotifications at line 83 - order unresolved
    Note over S,U: Source contains call useEffect at line 86 - order unresolved
    Note over S,U: Source contains call Date at line 415 - order unresolved
    Note over S,U: Source contains call isNaN at line 416 - order unresolved
    Note over S,U: Source contains call getTime at line 416 - order unresolved
    Note over S,U: Source contains call toLocaleString at line 417 - order unresolved
    Note over S,U: Source contains call t at line 392 - order unresolved
    Note over S,U: Source contains call t at line 394 - order unresolved
    Note over S,U: Source contains call t at line 396 - order unresolved
    Note over S,U: Source contains call t at line 398 - order unresolved
    Note over S,U: Source contains call t at line 400 - order unresolved
    Note over S,U: Source contains call t at line 402 - order unresolved
    Note over S,U: Source contains call setError at line 102 - order unresolved
    Note over S,U: Source contains call markNotificationRead at line 104 - order unresolved
    Note over S,U: Source contains call setNotifications at line 106 - order unresolved
    Note over S,U: Source contains call map at line 107 - order unresolved
    Note over S,U: Source contains call dispatchEvent at line 109 - order unresolved
    Note over S,U: Source contains call Event at line 109 - order unresolved
    Note over S,U: Source contains call refreshNotifications at line 112 - order unresolved
    Note over S,U: Source contains call setError at line 114 - order unresolved
    Note over S,U: Source contains call t at line 114 - order unresolved
    Note over S,U: Source contains call refreshNotifications at line 89 - order unresolved
```
