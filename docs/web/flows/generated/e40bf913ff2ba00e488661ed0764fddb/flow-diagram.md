# Console remote access: certificate, relay, direct connection, watch\-away guide — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:786209b29f4d10a61de26299e4f95511 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/RemoteAccess\.tsx:69; symbol: CERT\_STATE; span SHA256: 34c6e6df39126b1ed055c8538ad882ae2190a0b5ad63d03e6e98e2ef9e0b8cab.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow e40bf913ff2ba00e488661ed0764fddb
    Note over S,U: Source contains call useT at line 189 - order unresolved
    Note over S,U: Source contains call t at line 193 - order unresolved
    Note over S,U: Source contains call useT at line 238 - order unresolved
    Note over S,U: Source contains call t at line 244 - order unresolved
    Note over S,U: Source contains call t at line 246 - order unresolved
    Note over S,U: Source contains call useT at line 374 - order unresolved
    Note over S,U: Source contains call useAsync at line 375 - order unresolved
    Note over S,U: Source contains call useDisplayLocale at line 376 - order unresolved
    Note over S,U: Source contains call connectionClassLabels at line 377 - order unresolved
    Note over S,U: Source contains call refresh at line 384 - order unresolved
    Note over S,U: Source contains call t at line 386 - order unresolved
    Note over S,U: Source contains call t at line 397 - order unresolved
    Note over S,U: Source contains call ListFormat at line 399 - order unresolved
    Note over S,U: Source contains call format at line 399 - order unresolved
    Note over S,U: Source contains call map at line 400 - order unresolved
    Note over S,U: Source contains call t at line 400 - order unresolved
    Note over S,U: Source contains call t at line 407 - order unresolved
    Note over S,U: Source contains call t at line 412 - order unresolved
    Note over S,U: Source contains call useT at line 270 - order unresolved
    Note over S,U: Source contains call find at line 272 - order unresolved
    Note over S,U: Source contains call currentEndpointKind at line 273 - order unresolved
    Note over S,U: Source contains call directState at line 279 - order unresolved
    Note over S,U: Source contains call t at line 285 - order unresolved
    Note over S,U: Source contains call t at line 286 - order unresolved
    Note over S,U: Source contains call t at line 295 - order unresolved
    Note over S,U: Source contains call t at line 298 - order unresolved
    Note over S,U: Source contains call t at line 300 - order unresolved
    Note over S,U: Source contains call t at line 306 - order unresolved
    Note over S,U: Source contains call t at line 311 - order unresolved
    Note over S,U: Source contains call refresh at line 314 - order unresolved
    Note over S,U: Source contains call t at line 316 - order unresolved
    Note over S,U: Source contains call t at line 324 - order unresolved
    Note over S,U: Source contains call t at line 329 - order unresolved
    Note over S,U: Source contains call t at line 331 - order unresolved
    Note over S,U: Source contains call Boolean at line 338 - order unresolved
    Note over S,U: Source contains call t at line 344 - order unresolved
    Note over S,U: Source contains call t at line 345 - order unresolved
    Note over S,U: Source contains call t at line 348 - order unresolved
    Note over S,U: Source contains call t at line 354 - order unresolved
    Note over S,U: Source contains call t at line 356 - order unresolved
    Note over S,U: Source contains call t at line 362 - order unresolved
    Note over S,U: Source contains call from at line 200 - order unresolved
    Note over S,U: Source contains call Set at line 201 - order unresolved
    Note over S,U: Source contains call map at line 203 - order unresolved
    Note over S,U: Source contains call filter at line 204 - order unresolved
    Note over S,U: Source contains call Boolean at line 204 - order unresolved
    Note over S,U: Source contains call URL at line 211 - order unresolved
    Note over S,U: Source contains call toLowerCase at line 211 - order unresolved
    Note over S,U: Source contains call useT at line 447 - order unresolved
    Note over S,U: Source contains call useDisplayLocale at line 448 - order unresolved
    Note over S,U: Source contains call useState at line 449 - order unresolved
    Note over S,U: Source contains call useState at line 450 - order unresolved
    Note over S,U: Source contains call useT at line 596 - order unresolved
    Note over S,U: Source contains call useAsync at line 597 - order unresolved
    Note over S,U: Source contains call useBitratePresets at line 598 - order unresolved
    Note over S,U: Source contains call useState at line 599 - order unresolved
    Note over S,U: Source contains call useState at line 600 - order unresolved
    Note over S,U: Source contains call t at line 603 - order unresolved
    Note over S,U: Source contains call setBusy at line 608 - order unresolved
    Note over S,U: Source contains call setApplied at line 609 - order unresolved
    Note over S,U: Source contains call setData at line 611 - order unresolved
    Note over S,U: Source contains call setConsoleConfig at line 611 - order unresolved
    Note over S,U: Source contains call setApplied at line 612 - order unresolved
    Note over S,U: Source contains call setBusy at line 614 - order unresolved
    Note over S,U: Source contains call Date at line 430 - order unresolved
    Note over S,U: Source contains call isNaN at line 431 - order unresolved
    Note over S,U: Source contains call getTime at line 431 - order unresolved
    Note over S,U: Source contains call DateTimeFormat at line 432 - order unresolved
    Note over S,U: Source contains call format at line 432 - order unresolved
    Note over S,U: Source contains call setBusy at line 453 - order unresolved
    Note over S,U: Source contains call setFailed at line 454 - order unresolved
    Note over S,U: Source contains call onChange at line 456 - order unresolved
    Note over S,U: Source contains call action at line 456 - order unresolved
    Note over S,U: Source contains call setFailed at line 458 - order unresolved
    Note over S,U: Source contains call setBusy at line 460 - order unresolved
```
