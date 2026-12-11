# Console identification and layout capabilities — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:b6216acf00de71903620456bc61f35b4 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/Capabilities\.tsx:40; symbol: Capabilities; span SHA256: 32a8e7803eaa9f383ff15e6655ced66770a6b1877e806367d42975679b21d5a5.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow eb1e1e74570853618e9ae7606e648ec7
    Note over S,U: Source contains call useT at line 41 - order unresolved
    Note over S,U: Source contains call useAsync at line 42 - order unresolved
    Note over S,U: Source contains call setBusy at line 46 - order unresolved
    Note over S,U: Source contains call setCapabilityEnabled at line 48 - order unresolved
    Note over S,U: Source contains call setData at line 49 - order unresolved
    Note over S,U: Source contains call publishManageCapabilities at line 50 - order unresolved
    Note over S,U: Source contains call setBusy at line 52 - order unresolved
```
