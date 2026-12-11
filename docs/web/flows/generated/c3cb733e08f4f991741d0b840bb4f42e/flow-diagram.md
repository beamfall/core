# Manage entities — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:521fb7e985d78cfda5d23ee318b3f641 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/EntityPage\.tsx:29; symbol: EntityPage; span SHA256: 397517278d0181aa246f1fee6658b0eb41f983aa5dc7b254ae00d382ea6d7ad6.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow c3cb733e08f4f991741d0b840bb4f42e
    Note over S,U: Source contains call useT at line 30 - order unresolved
    Note over S,U: Source contains call useState at line 31 - order unresolved
    Note over S,U: Source contains call useState at line 33 - order unresolved
    Note over S,U: Source contains call useState at line 34 - order unresolved
    Note over S,U: Source contains call useState at line 35 - order unresolved
    Note over S,U: Source contains call useState at line 36 - order unresolved
    Note over S,U: Source contains call useRef at line 38 - order unresolved
    Note over S,U: Source contains call useEffect at line 40 - order unresolved
    Note over S,U: Source contains call clearTimeout at line 40 - order unresolved
    Note over S,U: Source contains call async at line 42 - order unresolved
    Note over S,U: Source contains call setError at line 43 - order unresolved
    Note over S,U: Source contains call setCopied at line 44 - order unresolved
    Note over S,U: Source contains call trim at line 45 - order unresolved
    Note over S,U: Source contains call setLoading at line 48 - order unresolved
    Note over S,U: Source contains call fetchEntity at line 50 - order unresolved
    Note over S,U: Source contains call setEntity at line 52 - order unresolved
    Note over S,U: Source contains call setLoaded at line 53 - order unresolved
    Note over S,U: Source contains call setEntity at line 56 - order unresolved
    Note over S,U: Source contains call setLoaded at line 57 - order unresolved
    Note over S,U: Source contains call setError at line 58 - order unresolved
    Note over S,U: Source contains call t at line 58 - order unresolved
    Note over S,U: Source contains call setLoading at line 60 - order unresolved
```
