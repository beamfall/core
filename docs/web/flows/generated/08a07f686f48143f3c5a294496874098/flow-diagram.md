# Console qBittorrent ingest connection and outcomes — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:aebd45d90840183e184200d63458ba48 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/RemoteAccess\.tsx:165; symbol: QB\_OUTCOME; span SHA256: 974482f2a9553d3517a2b9ec34f3668717f270709c24d1e6ee63eeada0c060da.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 08a07f686f48143f3c5a294496874098
    Note over S,U: Source contains call useT at line 651 - order unresolved
    Note over S,U: Source contains call useAsync at line 652 - order unresolved
    Note over S,U: Source contains call refresh at line 662 - order unresolved
    Note over S,U: Source contains call t at line 664 - order unresolved
    Note over S,U: Source contains call t at line 679 - order unresolved
    Note over S,U: Source contains call t at line 680 - order unresolved
    Note over S,U: Source contains call map at line 683 - order unresolved
    Note over S,U: Source contains call t at line 692 - order unresolved
    Note over S,U: Source contains call t at line 695 - order unresolved
    Note over S,U: Source contains call t at line 696 - order unresolved
    Note over S,U: Source contains call map at line 699 - order unresolved
    Note over S,U: Source contains call t at line 704 - order unresolved
```
