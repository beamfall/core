# Console operations: resource governor, job queue and job log — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:f1ce1ed6efb84e59e8c457a01cb5ac19 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/OperationsControls\.tsx:155; symbol: GovernorSettings; span SHA256: abc1dc8faca9781de3fb18b37fb9703e88f622dd772866977a585ed5dcf4a906.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 885f6abe7bb1ef95a751a5407b6eaa1d
    Note over S,U: Source contains call useT at line 156 - order unresolved
    Note over S,U: Source contains call useAsync at line 157 - order unresolved
    Note over S,U: Source contains call useState at line 158 - order unresolved
    Note over S,U: Source contains call useState at line 159 - order unresolved
    Note over S,U: Source contains call max at line 163 - order unresolved
    Note over S,U: Source contains call max at line 164 - order unresolved
    Note over S,U: Source contains call useT at line 89 - order unresolved
    Note over S,U: Source contains call useAsync at line 90 - order unresolved
    Note over S,U: Source contains call useEventRefresh at line 94 - order unresolved
    Note over S,U: Source contains call refresh at line 101 - order unresolved
    Note over S,U: Source contains call t at line 103 - order unresolved
    Note over S,U: Source contains call t at line 115 - order unresolved
    Note over S,U: Source contains call t at line 121 - order unresolved
    Note over S,U: Source contains call t at line 137 - order unresolved
    Note over S,U: Source contains call t at line 140 - order unresolved
    Note over S,U: Source contains call t at line 142 - order unresolved
    Note over S,U: Source contains call useT at line 294 - order unresolved
    Note over S,U: Source contains call useDisplayLocale at line 295 - order unresolved
    Note over S,U: Source contains call useState at line 296 - order unresolved
    Note over S,U: Source contains call useAsync at line 297 - order unresolved
    Note over S,U: Source contains call fetchJobEvents at line 298 - order unresolved
    Note over S,U: Source contains call useT at line 539 - order unresolved
    Note over S,U: Source contains call useAsync at line 540 - order unresolved
    Note over S,U: Source contains call useAsync at line 541 - order unresolved
    Note over S,U: Source contains call useState at line 543 - order unresolved
    Note over S,U: Source contains call useT at line 70 - order unresolved
    Note over S,U: Source contains call t at line 73 - order unresolved
    Note over S,U: Source contains call t at line 76 - order unresolved
    Note over S,U: Source contains call jobStatusState at line 57 - order unresolved
```
