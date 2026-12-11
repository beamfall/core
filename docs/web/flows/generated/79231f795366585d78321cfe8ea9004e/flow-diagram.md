# Console API tokens and keys: scopes, create, revoke, one\-time secret — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:a91ca23b52b97df28174abf09ddef556 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/ApiCredentials\.tsx:40; symbol: API\_SCOPE\_LABELS; span SHA256: ff2b726eff11658140fc63668c837d96b0b9923876a2c2de81700c20a04bfbfb.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 79231f795366585d78321cfe8ea9004e
    Note over S,U: Source contains call Map at line 40 - order unresolved
    Note over S,U: Source contains call map at line 40 - order unresolved
    Note over S,U: Source contains call useT at line 174 - order unresolved
    Note over S,U: Source contains call useAsync at line 175 - order unresolved
    Note over S,U: Source contains call useState at line 177 - order unresolved
    Note over S,U: Source contains call fromEntries at line 181 - order unresolved
    Note over S,U: Source contains call map at line 182 - order unresolved
    Note over S,U: Source contains call t at line 182 - order unresolved
    Note over S,U: Source contains call useT at line 81 - order unresolved
    Note over S,U: Source contains call useAsync at line 82 - order unresolved
    Note over S,U: Source contains call useState at line 84 - order unresolved
    Note over S,U: Source contains call useT at line 57 - order unresolved
    Note over S,U: Source contains call t at line 62 - order unresolved
    Note over S,U: Source contains call writeText at line 69 - order unresolved
    Note over S,U: Source contains call t at line 72 - order unresolved
    Note over S,U: Source contains call get at line 49 - order unresolved
    Note over S,U: Source contains call humanizeScope at line 50 - order unresolved
    Note over S,U: Source contains call trim at line 43 - order unresolved
    Note over S,U: Source contains call replace at line 43 - order unresolved
    Note over S,U: Source contains call toLowerCase at line 43 - order unresolved
    Note over S,U: Source contains call charAt at line 45 - order unresolved
    Note over S,U: Source contains call toUpperCase at line 45 - order unresolved
    Note over S,U: Source contains call slice at line 45 - order unresolved
    Note over S,U: Source contains call setScopes at line 186 - order unresolved
    Note over S,U: Source contains call filter at line 186 - order unresolved
```
