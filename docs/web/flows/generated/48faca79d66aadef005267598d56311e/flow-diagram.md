# Console update awareness: update check, release channel and update\-available guidance — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:e0de9263216b4c650f14e5993fe9cf5b -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/Operations\.tsx:34; symbol: UPDATE\_STATE\_DISPLAY; span SHA256: 65aa5f072cfbdf321366c62d1c4e62076ce808f6ddf0938c4c83915546b723c2.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 48faca79d66aadef005267598d56311e
    Note over S,U: Source contains call useT at line 184 - order unresolved
    Note over S,U: Source contains call t at line 189 - order unresolved
    Note over S,U: Source contains call t at line 194 - order unresolved
    Note over S,U: Source contains call t at line 195 - order unresolved
    Note over S,U: Source contains call t at line 200 - order unresolved
    Note over S,U: Source contains call t at line 206 - order unresolved
    Note over S,U: Source contains call t at line 207 - order unresolved
    Note over S,U: Source contains call t at line 213 - order unresolved
    Note over S,U: Source contains call t at line 214 - order unresolved
    Note over S,U: Source contains call t at line 219 - order unresolved
    Note over S,U: Source contains call t at line 220 - order unresolved
    Note over S,U: Source contains call t at line 221 - order unresolved
    Note over S,U: Source contains call t at line 222 - order unresolved
    Note over S,U: Source contains call t at line 223 - order unresolved
    Note over S,U: Source contains call t at line 226 - order unresolved
    Note over S,U: Source contains call t at line 227 - order unresolved
    Note over S,U: Source contains call t at line 230 - order unresolved
    Note over S,U: Source contains call t at line 231 - order unresolved
    Note over S,U: Source contains call t at line 234 - order unresolved
    Note over S,U: Source contains call t at line 235 - order unresolved
    Note over S,U: Source contains call t at line 238 - order unresolved
    Note over S,U: Source contains call t at line 239 - order unresolved
    Note over S,U: Source contains call t at line 246 - order unresolved
    Note over S,U: Source contains call t at line 249 - order unresolved
    Note over S,U: Source contains call t at line 252 - order unresolved
    Note over S,U: Source contains call t at line 264 - order unresolved
    Note over S,U: Source contains call t at line 267 - order unresolved
    Note over S,U: Source contains call t at line 268 - order unresolved
    Note over S,U: Source contains call t at line 270 - order unresolved
    Note over S,U: Source contains call t at line 272 - order unresolved
    Note over S,U: Source contains call t at line 275 - order unresolved
    Note over S,U: Source contains call t at line 278 - order unresolved
    Note over S,U: Source contains call t at line 283 - order unresolved
    Note over S,U: Source contains call useT at line 293 - order unresolved
    Note over S,U: Source contains call useAsync at line 294 - order unresolved
    Note over S,U: Source contains call useAsync at line 295 - order unresolved
    Note over S,U: Source contains call useAsync at line 296 - order unresolved
    Note over S,U: Source contains call useState at line 297 - order unresolved
    Note over S,U: Source contains call useState at line 298 - order unresolved
    Note over S,U: Source contains call useEffect at line 300 - order unresolved
    Note over S,U: Source contains call setEnabled at line 302 - order unresolved
    Note over S,U: Source contains call setChannel at line 303 - order unresolved
    Note over S,U: Source contains call preventDefault at line 311 - order unresolved
    Note over S,U: Source contains call setConsoleConfig at line 312 - order unresolved
    Note over S,U: Source contains call setData at line 316 - order unresolved
    Note over S,U: Source contains call refreshAll at line 317 - order unresolved
```
