# Console access: sign\-in security mode — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:4e6f76a2bfc906a4baf513653da37290 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/SignInSecurity\.tsx:44; symbol: MODES; span SHA256: 90e6161f267e5263014b4b349fff23872e6b22df4a24310a8031f8712616117d.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 5071ab9e9b6eb0a48f1c2a791179b71e
    Note over S,U: Source contains call useT at line 78 - order unresolved
    Note over S,U: Source contains call useId at line 79 - order unresolved
    Note over S,U: Source contains call useId at line 80 - order unresolved
    Note over S,U: Source contains call useId at line 81 - order unresolved
    Note over S,U: Source contains call useId at line 82 - order unresolved
    Note over S,U: Source contains call useId at line 83 - order unresolved
    Note over S,U: Source contains call useId at line 84 - order unresolved
    Note over S,U: Source contains call useState at line 88 - order unresolved
    Note over S,U: Source contains call useState at line 89 - order unresolved
    Note over S,U: Source contains call useState at line 91 - order unresolved
    Note over S,U: Source contains call useState at line 95 - order unresolved
    Note over S,U: Source contains call useState at line 96 - order unresolved
    Note over S,U: Source contains call useState at line 99 - order unresolved
    Note over S,U: Source contains call useState at line 103 - order unresolved
    Note over S,U: Source contains call useState at line 104 - order unresolved
    Note over S,U: Source contains call useState at line 105 - order unresolved
    Note over S,U: Source contains call useState at line 106 - order unresolved
    Note over S,U: Source contains call useEffect at line 110 - order unresolved
    Note over S,U: Source contains call setLoadFailed at line 112 - order unresolved
    Note over S,U: Source contains call fetchSetupStatus at line 113 - order unresolved
    Note over S,U: Source contains call then at line 113 - order unresolved
    Note over S,U: Source contains call setLoadFailed at line 116 - order unresolved
    Note over S,U: Source contains call setCurrent at line 119 - order unresolved
    Note over S,U: Source contains call setSelected at line 120 - order unresolved
    Note over S,U: Source contains call fetchOIDCStatus at line 122 - order unresolved
    Note over S,U: Source contains call then at line 122 - order unresolved
    Note over S,U: Source contains call setOidcStatus at line 123 - order unresolved
    Note over S,U: Source contains call useEffect at line 130 - order unresolved
    Note over S,U: Source contains call AbortController at line 132 - order unresolved
    Note over S,U: Source contains call fetchProfilesAdmin at line 133 - order unresolved
    Note over S,U: Source contains call then at line 134 - order unresolved
    Note over S,U: Source contains call setOidcProfiles at line 136 - order unresolved
    Note over S,U: Source contains call setOidcProfile at line 137 - order unresolved
    Note over S,U: Source contains call catch at line 139 - order unresolved
    Note over S,U: Source contains call abort at line 140 - order unresolved
    Note over S,U: Source contains call preventDefault at line 144 - order unresolved
    Note over S,U: Source contains call setConfirmStrict at line 147 - order unresolved
    Note over S,U: Source contains call apply at line 150 - order unresolved
```
