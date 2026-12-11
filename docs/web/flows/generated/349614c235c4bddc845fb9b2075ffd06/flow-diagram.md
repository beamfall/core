# Console play history: filters, history table and rankings — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:1c42c21ee8caeaea6f5f5e8a17af475b -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/PlayHistory\.tsx:38; symbol: ALL; span SHA256: ff90f3c4c9e00f62141a4cbb65a7eb2dc81a58af6fd26e22ce851a90921cf523.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 349614c235c4bddc845fb9b2075ffd06
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 195 - order unresolved
    Note over S,U: Source contains call dayStart in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 198 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 199 - order unresolved
    Note over S,U: Source contains call fetchPlayHistory in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 200 - order unresolved
    Note over S,U: Source contains call filterVariables in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 200 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 216 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 217 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 218 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 219 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 220 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 221 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 222 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 226 - order unresolved
    Note over S,U: Source contains call Date in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 229 - order unresolved
    Note over S,U: Source contains call toLocaleString in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 229 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 239 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 243 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 244 - order unresolved
    Note over S,U: Source contains call playMethodLabel in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 244 - order unresolved
    Note over S,U: Source contains call watched in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 245 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 248 - order unresolved
    Note over S,U: Source contains call setFilters in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 415 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 278 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 279 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 279 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 282 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 284 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 292 - order unresolved
    Note over S,U: Source contains call watched in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 292 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 312 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 316 - order unresolved
    Note over S,U: Source contains call filterVariables in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 318 - order unresolved
    Note over S,U: Source contains call fetchPlayStats in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 319 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 326 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 332 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 338 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 340 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 344 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 346 - order unresolved
    Note over S,U: Source contains call playMethodLabel in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 346 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 350 - order unresolved
    Note over S,U: Source contains call playDayLabel in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 352 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 363 - order unresolved
    Note over S,U: Source contains call onDays in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 370 - order unresolved
    Note over S,U: Source contains call onClearRange in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 371 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 374 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 389 - order unresolved
    Note over S,U: Source contains call watched in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 390 - order unresolved
    Note over S,U: Source contains call split in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 83 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 83 - order unresolved
    Note over S,U: Source contains call Date in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 85 - order unresolved
    Note over S,U: Source contains call toISOString in internal/web/app/src/areas/console/sections/PlayHistory.tsx at line 85 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/lib/graphql/console.ts at line 1126 - order unresolved
```
