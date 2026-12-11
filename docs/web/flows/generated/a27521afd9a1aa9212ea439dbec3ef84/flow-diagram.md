# Console retention rules — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:70a4b7a561e855b9bd630408774b8e25 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/Retention\.tsx:42; symbol: Retention; span SHA256: e7fe8429b520baef04dd1941a40c2c4e44d2b3f3db6421b63b073b877342d5a1.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow a27521afd9a1aa9212ea439dbec3ef84
    Note over S,U: Source contains call useT at line 43 - order unresolved
    Note over S,U: Source contains call useAsync at line 44 - order unresolved
    Note over S,U: Source contains call useState at line 45 - order unresolved
    Note over S,U: Source contains call useAsync at line 46 - order unresolved
    Note over S,U: Source contains call useState at line 48 - order unresolved
    Note over S,U: Source contains call preventDefault at line 52 - order unresolved
    Note over S,U: Source contains call createRetentionRule at line 54 - order unresolved
    Note over S,U: Source contains call setCreating at line 55 - order unresolved
    Note over S,U: Source contains call setSourceMode at line 56 - order unresolved
    Note over S,U: Source contains call setDraft at line 57 - order unresolved
    Note over S,U: Source contains call refresh at line 58 - order unresolved
    Note over S,U: Source contains call deleteRetentionRule at line 67 - order unresolved
    Note over S,U: Source contains call refresh at line 68 - order unresolved
    Note over S,U: Source contains call updateRetentionRule at line 62 - order unresolved
    Note over S,U: Source contains call refresh at line 63 - order unresolved
```
