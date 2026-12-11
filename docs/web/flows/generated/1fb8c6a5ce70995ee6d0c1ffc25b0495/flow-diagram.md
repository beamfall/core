# Console access: create and manage Profiles — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:082d93d1fb01651ea0d2deaff818dcc3 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/AccessAdmin\.tsx:7; symbol: AccessAdmin; span SHA256: c16358ed09362a9e222e69940c34cbc673fdce2e160503341857566a3346f415.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 1fb8c6a5ce70995ee6d0c1ffc25b0495
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Profiles.tsx at line 209 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Profiles.tsx at line 210 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Profiles.tsx at line 211 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Profiles.tsx at line 212 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Profiles.tsx at line 213 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Profiles.tsx at line 298 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Profiles.tsx at line 299 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Profiles.tsx at line 300 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Profiles.tsx at line 301 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Profiles.tsx at line 304 - order unresolved
    Note over S,U: Source contains call trim in internal/web/app/src/areas/console/sections/Profiles.tsx at line 305 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Profiles.tsx at line 63 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/Profiles.tsx at line 64 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/Profiles.tsx at line 65 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/lib/graphql/console.ts at line 1126 - order unresolved
    Note over S,U: Source contains call trim in internal/web/app/src/areas/console/sections/Profiles.tsx at line 308 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/console/sections/Profiles.tsx at line 310 - order unresolved
    Note over S,U: Source contains call updateProfile in internal/web/app/src/areas/console/sections/Profiles.tsx at line 312 - order unresolved
    Note over S,U: Source contains call onChanged in internal/web/app/src/areas/console/sections/Profiles.tsx at line 313 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/console/sections/Profiles.tsx at line 315 - order unresolved
    Note over S,U: Source contains call preventDefault in internal/web/app/src/areas/console/sections/Profiles.tsx at line 216 - order unresolved
    Note over S,U: Source contains call trim in internal/web/app/src/areas/console/sections/Profiles.tsx at line 217 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/console/sections/Profiles.tsx at line 219 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/console/sections/Profiles.tsx at line 220 - order unresolved
    Note over S,U: Source contains call createProfile in internal/web/app/src/areas/console/sections/Profiles.tsx at line 222 - order unresolved
    Note over S,U: Source contains call setName in internal/web/app/src/areas/console/sections/Profiles.tsx at line 223 - order unresolved
    Note over S,U: Source contains call setKind in internal/web/app/src/areas/console/sections/Profiles.tsx at line 224 - order unresolved
    Note over S,U: Source contains call onCreated in internal/web/app/src/areas/console/sections/Profiles.tsx at line 225 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/console/sections/Profiles.tsx at line 227 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/console/sections/Profiles.tsx at line 229 - order unresolved
```
