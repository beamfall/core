# Manage profile page — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:84364f8020cc8f5596a0e5de1ed3a682 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/ProfilePage\.tsx:24; symbol: ProfilePage; span SHA256: 4ba868beed16d5e1b0a3312a29108effc7ac5ec88745f35e968b9ad7c00be57b.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 57894dc67c94738140390052cc0a3567
    Note over S,U: Source contains call useT at line 31 - order unresolved
    Note over S,U: Source contains call useSession at line 32 - order unresolved
    Note over S,U: Source contains call useState at line 33 - order unresolved
    Note over S,U: Source contains call useState at line 34 - order unresolved
    Note over S,U: Source contains call useState at line 35 - order unresolved
    Note over S,U: Source contains call find at line 38 - order unresolved
```
