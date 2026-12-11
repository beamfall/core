# Rescan a library or all libraries and follow scan state — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:b04e658d96258cd9a9a4a89055b5618b -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/components/beamfall/LibraryRescan\.tsx:41; symbol: ACTIVE; span SHA256: e102279ed89eede4d9a82b5ea48e0c3014f5e434dc686556347bc33a19bc7aeb.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 21d4c394c2e983b00ddb45fdec2594fc
    Note over S,U: Source contains call Set at line 41 - order unresolved
    Note over S,U: Source contains call useT at line 279 - order unresolved
    Note over S,U: Source contains call useAnyRescanActive at line 280 - order unresolved
    Note over S,U: Source contains call useEffect at line 281 - order unresolved
    Note over S,U: Source contains call ensurePolling at line 282 - order unresolved
    Note over S,U: Source contains call filter at line 284 - order unresolved
    Note over S,U: Source contains call startRescan at line 292 - order unresolved
    Note over S,U: Source contains call t at line 296 - order unresolved
    Note over S,U: Source contains call useT at line 254 - order unresolved
    Note over S,U: Source contains call useRescanState at line 255 - order unresolved
    Note over S,U: Source contains call has at line 256 - order unresolved
    Note over S,U: Source contains call t at line 262 - order unresolved
    Note over S,U: Source contains call startRescan at line 263 - order unresolved
    Note over S,U: Source contains call t at line 266 - order unresolved
    Note over S,U: Source contains call useT at line 303 - order unresolved
    Note over S,U: Source contains call useRescanState at line 304 - order unresolved
    Note over S,U: Source contains call useEffect at line 305 - order unresolved
    Note over S,U: Source contains call ensurePolling at line 306 - order unresolved
    Note over S,U: Source contains call t at line 310 - order unresolved
    Note over S,U: Source contains call find at line 313 - order unresolved
    Note over S,U: Source contains call jobProgressDetail at line 315 - order unresolved
    Note over S,U: Source contains call doneDetail at line 317 - order unresolved
    Note over S,U: Source contains call t at line 319 - order unresolved
    Note over S,U: Source contains call t at line 324 - order unresolved
    Note over S,U: Source contains call t at line 326 - order unresolved
    Note over S,U: Source contains call t at line 328 - order unresolved
    Note over S,U: Source contains call t at line 330 - order unresolved
    Note over S,U: Source contains call t at line 335 - order unresolved
    Note over S,U: Source contains call listener at line 56 - order unresolved
    Note over S,U: Source contains call setInterval at line 170 - order unresolved
    Note over S,U: Source contains call poll at line 170 - order unresolved
    Note over S,U: Source contains call emit at line 174 - order unresolved
    Note over S,U: Source contains call poll at line 175 - order unresolved
    Note over S,U: Source contains call phaseFor at line 86 - order unresolved
    Note over S,U: Source contains call some at line 77 - order unresolved
    Note over S,U: Source contains call has at line 77 - order unresolved
    Note over S,U: Source contains call find at line 78 - order unresolved
    Note over S,U: Source contains call some at line 80 - order unresolved
    Note over S,U: Source contains call entries at line 100 - order unresolved
    Note over S,U: Source contains call filter at line 100 - order unresolved
    Note over S,U: Source contains call clearInterval at line 102 - order unresolved
    Note over S,U: Source contains call fetchJobs at line 108 - order unresolved
    Note over S,U: Source contains call isAuthRejection at line 110 - order unresolved
    Note over S,U: Source contains call clearInterval at line 111 - order unresolved
    Note over S,U: Source contains call emit at line 114 - order unresolved
    Note over S,U: Source contains call Map at line 118 - order unresolved
    Note over S,U: Source contains call map at line 118 - order unresolved
    Note over S,U: Source contains call get at line 121 - order unresolved
    Note over S,U: Source contains call map at line 124 - order unresolved
    Note over S,U: Source contains call get at line 126 - order unresolved
    Note over S,U: Source contains call has at line 128 - order unresolved
    Note over S,U: Source contains call foldRescan at line 131 - order unresolved
    Note over S,U: Source contains call setState at line 132 - order unresolved
    Note over S,U: Source contains call loadSummary at line 133 - order unresolved
    Note over S,U: Source contains call get at line 65 - order unresolved
    Note over S,U: Source contains call clear at line 238 - order unresolved
    Note over S,U: Source contains call clearInterval at line 239 - order unresolved
    Note over S,U: Source contains call emit at line 242 - order unresolved
    Note over S,U: Source contains call set at line 60 - order unresolved
    Note over S,U: Source contains call emit at line 61 - order unresolved
    Note over S,U: Source contains call add at line 220 - order unresolved
    Note over S,U: Source contains call delete at line 221 - order unresolved
    Note over S,U: Source contains call useSyncExternalStore at line 230 - order unresolved
    Note over S,U: Source contains call values at line 232 - order unresolved
    Note over S,U: Source contains call some at line 232 - order unresolved
    Note over S,U: Source contains call has at line 232 - order unresolved
    Note over S,U: Source contains call useSyncExternalStore at line 225 - order unresolved
    Note over S,U: Source contains call rescanState at line 225 - order unresolved
```
