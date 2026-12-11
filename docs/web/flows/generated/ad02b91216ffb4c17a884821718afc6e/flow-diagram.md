# Viewer See\-All: paginate a Source from a shelf — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:35dc7221ff6127a19e79c18c39766408 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/viewer/lib/seeall\.ts:9; symbol: SeeAllContext; span SHA256: 921399fdb693119d57af0c253f1ee17c14f48420ced5c43e2f5ba1b72b0af4aa.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow ad02b91216ffb4c17a884821718afc6e
    Note over S,U: Source contains call useLocation at line 54 - order unresolved
    Note over S,U: Source contains call useViewerIdentity at line 55 - order unresolved
    Note over S,U: Source contains call useSession at line 56 - order unresolved
    Note over S,U: Source contains call navigate at line 326 - order unresolved
    Note over S,U: Source contains call useCallback at line 227 - order unresolved
    Note over S,U: Source contains call async at line 227 - order unresolved
    Note over S,U: Source contains call getIdentityEpochSignal at line 230 - order unresolved
    Note over S,U: Source contains call setBusy at line 231 - order unresolved
    Note over S,U: Source contains call fetchPage at line 233 - order unresolved
    Note over S,U: Source contains call setResult at line 236 - order unresolved
    Note over S,U: Source contains call setLibraryTitle at line 244 - order unresolved
    Note over S,U: Source contains call setHasMore at line 246 - order unresolved
    Note over S,U: Source contains call clearResults at line 248 - order unresolved
    Note over S,U: Source contains call setFailed at line 250 - order unresolved
    Note over S,U: Source contains call isAuthRejection at line 253 - order unresolved
    Note over S,U: Source contains call isGridSourceRejection at line 253 - order unresolved
    Note over S,U: Source contains call clearResults at line 254 - order unresolved
    Note over S,U: Source contains call setFailed at line 256 - order unresolved
    Note over S,U: Source contains call setBusy at line 259 - order unresolved
    Note over S,U: Source contains call useMemo at line 212 - order unresolved
    Note over S,U: Source contains call sectionQueue at line 212 - order unresolved
    Note over S,U: Source contains call useCallback at line 266 - order unresolved
    Note over S,U: Source contains call async at line 266 - order unresolved
    Note over S,U: Source contains call getIdentityEpochSignal at line 269 - order unresolved
    Note over S,U: Source contains call max at line 270 - order unresolved
    Note over S,U: Source contains call setBusy at line 274 - order unresolved
    Note over S,U: Source contains call fetchPage at line 277 - order unresolved
    Note over S,U: Source contains call clearResults at line 280 - order unresolved
    Note over S,U: Source contains call setFailed at line 281 - order unresolved
    Note over S,U: Source contains call push at line 284 - order unresolved
    Note over S,U: Source contains call setResult at line 288 - order unresolved
    Note over S,U: Source contains call setLibraryTitle at line 289 - order unresolved
    Note over S,U: Source contains call setHasMore at line 291 - order unresolved
    Note over S,U: Source contains call setFailed at line 292 - order unresolved
    Note over S,U: Source contains call isAuthRejection at line 295 - order unresolved
    Note over S,U: Source contains call isGridSourceRejection at line 295 - order unresolved
    Note over S,U: Source contains call clearResults at line 296 - order unresolved
    Note over S,U: Source contains call setFailed at line 298 - order unresolved
    Note over S,U: Source contains call setBusy at line 302 - order unresolved
```
