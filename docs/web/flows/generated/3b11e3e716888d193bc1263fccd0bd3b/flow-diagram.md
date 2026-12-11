# Console access: devices and pairing codes — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:627edae7273401dd1b8e57469578b420 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/Devices\.tsx:374; symbol: Devices; span SHA256: 91122bd481a61a50c8979c2c0c3e5c18a73f7bcb28014fd595308c1dee7ffbf5.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 3b11e3e716888d193bc1263fccd0bd3b
    Note over S,U: Source contains call useT at line 375 - order unresolved
    Note over S,U: Source contains call useAsync at line 376 - order unresolved
    Note over S,U: Source contains call useAsync at line 377 - order unresolved
    Note over S,U: Source contains call useAsync at line 380 - order unresolved
    Note over S,U: Source contains call useEffect at line 383 - order unresolved
    Note over S,U: Source contains call onPlayerProfilesChanged at line 383 - order unresolved
    Note over S,U: Source contains call refreshPlayers at line 383 - order unresolved
    Note over S,U: Source contains call map at line 384 - order unresolved
    Note over S,U: Source contains call useState at line 386 - order unresolved
    Note over S,U: Source contains call useT at line 120 - order unresolved
    Note over S,U: Source contains call useSecondsLeft at line 121 - order unresolved
    Note over S,U: Source contains call t at line 124 - order unresolved
    Note over S,U: Source contains call useState at line 125 - order unresolved
    Note over S,U: Source contains call useId at line 127 - order unresolved
    Note over S,U: Source contains call useEffect at line 128 - order unresolved
    Note over S,U: Source contains call focus at line 130 - order unresolved
    Note over S,U: Source contains call select at line 131 - order unresolved
    Note over S,U: Source contains call setBusy at line 389 - order unresolved
    Note over S,U: Source contains call setMinted at line 391 - order unresolved
    Note over S,U: Source contains call mintPairingCode at line 391 - order unresolved
    Note over S,U: Source contains call setBusy at line 393 - order unresolved
    Note over S,U: Source contains call revokeDevice at line 398 - order unresolved
    Note over S,U: Source contains call refresh at line 399 - order unresolved
    Note over S,U: Source contains call revokeAllDevices at line 403 - order unresolved
    Note over S,U: Source contains call refresh at line 404 - order unresolved
    Note over S,U: Source contains call setDeviceRole at line 408 - order unresolved
    Note over S,U: Source contains call refresh at line 409 - order unresolved
    Note over S,U: Source contains call setConsoleConfig at line 413 - order unresolved
    Note over S,U: Source contains call setData at line 414 - order unresolved
```
