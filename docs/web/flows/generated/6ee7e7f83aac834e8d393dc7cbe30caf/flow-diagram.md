# Server event stream \(/api/events\) with reconnect backoff — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:668267b9c9893804cca270345daa77af -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/lib/eventStream\.ts:12; symbol: EventStreamHandlers; span SHA256: c8e518ab943975eb1d0e2f58f99e04cd4b60d99eeb877fc9e1484ff655608d7a.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 6ee7e7f83aac834e8d393dc7cbe30caf
    Note over S,U: Source contains call AbortController at line 95 - order unresolved
    Note over S,U: Source contains call onFrame at line 54 - order unresolved
    Note over S,U: Source contains call join at line 54 - order unresolved
    Note over S,U: Source contains call startsWith at line 60 - order unresolved
    Note over S,U: Source contains call indexOf at line 61 - order unresolved
    Note over S,U: Source contains call slice at line 62 - order unresolved
    Note over S,U: Source contains call slice at line 63 - order unresolved
    Note over S,U: Source contains call startsWith at line 64 - order unresolved
    Note over S,U: Source contains call slice at line 64 - order unresolved
    Note over S,U: Source contains call EventFrameTooLargeError at line 68 - order unresolved
    Note over S,U: Source contains call push at line 69 - order unresolved
    Note over S,U: Source contains call includes at line 70 - order unresolved
    Note over S,U: Source contains call async at line 100 - order unresolved
    Note over S,U: Source contains call fetch at line 104 - order unresolved
    Note over S,U: Source contains call json at line 112 - order unresolved
    Note over S,U: Source contains call catch at line 112 - order unresolved
    Note over S,U: Source contains call onRefused at line 114 - order unresolved
    Note over S,U: Source contains call json at line 117 - order unresolved
    Note over S,U: Source contains call catch at line 117 - order unresolved
    Note over S,U: Source contains call onAuthError at line 119 - order unresolved
    Note over S,U: Source contains call Error at line 120 - order unresolved
    Note over S,U: Source contains call get at line 122 - order unresolved
    Note over S,U: Source contains call includes at line 123 - order unresolved
    Note over S,U: Source contains call Error at line 124 - order unresolved
    Note over S,U: Source contains call createEventStreamParser at line 128 - order unresolved
    Note over S,U: Source contains call onEvent at line 133 - order unresolved
    Note over S,U: Source contains call MessageEvent at line 134 - order unresolved
    Note over S,U: Source contains call getReader at line 137 - order unresolved
    Note over S,U: Source contains call TextDecoder at line 138 - order unresolved
    Note over S,U: Source contains call read at line 141 - order unresolved
    Note over S,U: Source contains call feed at line 143 - order unresolved
    Note over S,U: Source contains call decode at line 143 - order unresolved
    Note over S,U: Source contains call cancel at line 148 - order unresolved
    Note over S,U: Source contains call catch at line 148 - order unresolved
    Note over S,U: Source contains call clearTimeout at line 166 - order unresolved
    Note over S,U: Source contains call removeEventListener at line 167 - order unresolved
    Note over S,U: Source contains call resolve at line 168 - order unresolved
```
