# Session spine: compat handshake, session renewal, identity epoch, request guard — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:1c78e8002cd5e62eb276606e42946313 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/lib/api\.ts:222; symbol: ADMIN\_SESSION\_REQUIRED; span SHA256: fc3499cc96d72c65475ea9616779522bb2676ba3c5790775fa9a1c64e87522a1.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow cc107bfc4b52832e04e348aec13c10e4
    Note over S,U: Source contains call constructor in internal/web/app/src/lib/api.ts at line 273 - order unresolved
    Note over S,U: Source contains call super in internal/web/app/src/lib/api.ts at line 278 - order unresolved
    Note over S,U: Source contains call constructor in internal/web/app/src/lib/api.ts at line 252 - order unresolved
    Note over S,U: Source contains call super in internal/web/app/src/lib/api.ts at line 256 - order unresolved
    Note over S,U: Source contains call constructor in internal/web/app/src/lib/api.ts at line 179 - order unresolved
    Note over S,U: Source contains call super in internal/web/app/src/lib/api.ts at line 184 - order unresolved
    Note over S,U: Source contains call constructor in internal/web/app/src/lib/api.ts at line 194 - order unresolved
    Note over S,U: Source contains call super in internal/web/app/src/lib/api.ts at line 198 - order unresolved
    Note over S,U: Source contains call constructor in internal/web/app/src/lib/api.ts at line 262 - order unresolved
    Note over S,U: Source contains call super in internal/web/app/src/lib/api.ts at line 267 - order unresolved
    Note over S,U: Source contains call httpURLs in internal/web/app/src/lib/api.ts at line 631 - order unresolved
    Note over S,U: Source contains call clientTimeZone in internal/web/app/src/lib/api.ts at line 736 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/lib/api.ts at line 244 - order unresolved
    Note over S,U: Source contains call trim in internal/web/app/src/lib/api.ts at line 245 - order unresolved
    Note over S,U: Source contains call toLowerCase in internal/web/app/src/lib/api.ts at line 245 - order unresolved
    Note over S,U: Source contains call hasOwn in internal/web/app/src/lib/api.ts at line 246 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/lib/api.ts at line 248 - order unresolved
    Note over S,U: Source contains call validateRequestBound in internal/web/app/src/lib/api.ts at line 302 - order unresolved
    Note over S,U: Source contains call validateRequestBound in internal/web/app/src/lib/api.ts at line 303 - order unresolved
    Note over S,U: Source contains call some in internal/web/app/src/lib/api.ts at line 554 - order unresolved
    Note over S,U: Source contains call trim in internal/web/app/src/lib/api.ts at line 554 - order unresolved
    Note over S,U: Source contains call toLowerCase in internal/web/app/src/lib/api.ts at line 554 - order unresolved
    Note over S,U: Source contains call parse in internal/web/app/src/lib/api.ts at line 422 - order unresolved
    Note over S,U: Source contains call TextDecoder in internal/web/app/src/lib/api.ts at line 422 - order unresolved
    Note over S,U: Source contains call decode in internal/web/app/src/lib/api.ts at line 422 - order unresolved
    Note over S,U: Source contains call parse in internal/web/app/src/lib/api.ts at line 414 - order unresolved
    Note over S,U: Source contains call TextDecoder in internal/web/app/src/lib/api.ts at line 414 - order unresolved
    Note over S,U: Source contains call decode in internal/web/app/src/lib/api.ts at line 414 - order unresolved
    Note over S,U: Source contains call ApiMalformedResponseError in internal/web/app/src/lib/api.ts at line 416 - order unresolved
    Note over S,U: Source contains call any in internal/web/app/src/lib/api.ts at line 48 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/lib/compat.ts at line 132 - order unresolved
    Note over S,U: Source contains call startsWith in internal/web/app/src/lib/compat.ts at line 133 - order unresolved
    Note over S,U: Source contains call resolve in internal/web/app/src/lib/compat.ts at line 81 - order unresolved
    Note over S,U: Source contains call then in internal/web/app/src/lib/compat.ts at line 86 - order unresolved
    Note over S,U: Source contains call has in internal/web/app/src/lib/compat.ts at line 90 - order unresolved
    Note over S,U: Source contains call listener in internal/web/app/src/lib/compat.ts at line 92 - order unresolved
    Note over S,U: Source contains call catch in internal/web/app/src/lib/compat.ts at line 100 - order unresolved
    Note over S,U: Source contains call advanceCompatibilityEpoch in internal/web/app/src/lib/compat.ts at line 122 - order unresolved
    Note over S,U: Source contains call performHandshake in internal/web/app/src/lib/compat.ts at line 123 - order unresolved
    Note over S,U: Source contains call isBlocked in internal/web/app/src/lib/compat.ts at line 124 - order unresolved
    Note over S,U: Source contains call Error in internal/web/app/src/lib/compat.ts at line 124 - order unresolved
    Note over S,U: Source contains call loadAppearance in internal/web/app/src/lib/register.tsx at line 76 - order unresolved
    Note over S,U: Source contains call useSystemLight in internal/web/app/src/lib/register.tsx at line 78 - order unresolved
    Note over S,U: Source contains call useContext in internal/web/app/src/lib/register.tsx at line 146 - order unresolved
    Note over S,U: Source contains call Error in internal/web/app/src/lib/register.tsx at line 147 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/lib/session.tsx at line 151 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/lib/session.tsx at line 152 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/lib/session.tsx at line 153 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/lib/session.tsx at line 165 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/lib/session.tsx at line 166 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/lib/session.tsx at line 167 - order unresolved
    Note over S,U: Source contains call fetchCurrentSession in internal/web/app/src/lib/session.tsx at line 60 - order unresolved
    Note over S,U: Source contains call isUnauthorized in internal/web/app/src/lib/session.tsx at line 62 - order unresolved
    Note over S,U: Source contains call renewSession in internal/web/app/src/lib/session.tsx at line 63 - order unresolved
    Note over S,U: Source contains call fetchCurrentSession in internal/web/app/src/lib/session.tsx at line 64 - order unresolved
    Note over S,U: Source contains call useContext in internal/web/app/src/lib/session.tsx at line 578 - order unresolved
    Note over S,U: Source contains call Error in internal/web/app/src/lib/session.tsx at line 579 - order unresolved
    Note over S,U: Source contains call viewerIdentityKey in internal/web/app/src/lib/session.tsx at line 569 - order unresolved
    Note over S,U: Source contains call useContext in internal/web/app/src/lib/session.tsx at line 569 - order unresolved
    Note over S,U: Source contains call clear in internal/web/app/src/lib/viewerCache.ts at line 81 - order unresolved
    Note over S,U: Source contains call delete in internal/web/app/src/lib/viewerCache.ts at line 65 - order unresolved
    Note over S,U: Source contains call entryKey in internal/web/app/src/lib/viewerCache.ts at line 65 - order unresolved
    Note over S,U: Source contains call entryKey in internal/web/app/src/lib/viewerCache.ts at line 42 - order unresolved
    Note over S,U: Source contains call has in internal/web/app/src/lib/viewerCache.ts at line 43 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/lib/viewerCache.ts at line 44 - order unresolved
    Note over S,U: Source contains call delete in internal/web/app/src/lib/viewerCache.ts at line 46 - order unresolved
    Note over S,U: Source contains call set in internal/web/app/src/lib/viewerCache.ts at line 47 - order unresolved
    Note over S,U: Source contains call entryKey in internal/web/app/src/lib/viewerCache.ts at line 71 - order unresolved
    Note over S,U: Source contains call startsWith in internal/web/app/src/lib/viewerCache.ts at line 74 - order unresolved
    Note over S,U: Source contains call push in internal/web/app/src/lib/viewerCache.ts at line 74 - order unresolved
    Note over S,U: Source contains call slice in internal/web/app/src/lib/viewerCache.ts at line 74 - order unresolved
    Note over S,U: Source contains call stringify in internal/web/app/src/lib/viewerCache.ts at line 22 - order unresolved
    Note over S,U: Source contains call entryKey in internal/web/app/src/lib/viewerCache.ts at line 53 - order unresolved
    Note over S,U: Source contains call delete in internal/web/app/src/lib/viewerCache.ts at line 54 - order unresolved
    Note over S,U: Source contains call set in internal/web/app/src/lib/viewerCache.ts at line 55 - order unresolved
    Note over S,U: Source contains call keys in internal/web/app/src/lib/viewerCache.ts at line 57 - order unresolved
    Note over S,U: Source contains call next in internal/web/app/src/lib/viewerCache.ts at line 57 - order unresolved
    Note over S,U: Source contains call delete in internal/web/app/src/lib/viewerCache.ts at line 59 - order unresolved
    Note over S,U: Source contains call postJSON in internal/web/app/src/lib/graphql/auth.ts at line 112 - order unresolved
    Note over S,U: Source contains call rebindCompatibility in internal/web/app/src/lib/graphql/auth.ts at line 113 - order unresolved
    Note over S,U: Source contains call postJSON in internal/web/app/src/lib/graphql/auth.ts at line 124 - order unresolved
    Note over S,U: Source contains call settleRebind in internal/web/app/src/lib/graphql/auth.ts at line 128 - order unresolved
    Note over S,U: Source contains call rebindCompatibility in internal/web/app/src/lib/graphql/auth.ts at line 28 - order unresolved
    Note over S,U: Source contains call signalOrCommitted in internal/web/app/src/lib/graphql/viewer.ts at line 237 - order unresolved
    Note over S,U: Source contains call rebindCompatibility in internal/web/app/src/lib/graphql/viewer.ts at line 238 - order unresolved
    Note over S,U: Source contains call rebindCompatibility in internal/web/app/src/lib/graphql/viewer.ts at line 211 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/lib/session.tsx at line 169 - order unresolved
    Note over S,U: Source contains call abort in internal/web/app/src/lib/session.tsx at line 170 - order unresolved
    Note over S,U: Source contains call advanceCompatibilityEpoch in internal/web/app/src/lib/session.tsx at line 171 - order unresolved
    Note over S,U: Source contains call AbortController in internal/web/app/src/lib/session.tsx at line 172 - order unresolved
    Note over S,U: Source contains call setIdentityEpochSignal in internal/web/app/src/lib/session.tsx at line 174 - order unresolved
    Note over S,U: Source contains call clearViewerCache in internal/web/app/src/lib/session.tsx at line 175 - order unresolved
    Note over S,U: Source contains call setSession in internal/web/app/src/lib/session.tsx at line 176 - order unresolved
    Note over S,U: Source contains call setManifest in internal/web/app/src/lib/session.tsx at line 177 - order unresolved
    Note over S,U: Source contains call setProfiles in internal/web/app/src/lib/session.tsx at line 178 - order unresolved
    Note over S,U: Source contains call setNeedsEnroll in internal/web/app/src/lib/session.tsx at line 179 - order unresolved
    Note over S,U: Source contains call setAccessEnded in internal/web/app/src/lib/session.tsx at line 180 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/lib/session.tsx at line 181 - order unresolved
    Note over S,U: Source contains call setLoading in internal/web/app/src/lib/session.tsx at line 182 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/lib/session.tsx at line 281 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/lib/session.tsx at line 281 - order unresolved
    Note over S,U: Source contains call loadEpoch in internal/web/app/src/lib/session.tsx at line 281 - order unresolved
    Note over S,U: Source contains call beginEpoch in internal/web/app/src/lib/session.tsx at line 281 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/lib/session.tsx at line 186 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/lib/session.tsx at line 186 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/lib/session.tsx at line 473 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/lib/session.tsx at line 473 - order unresolved
    Note over S,U: Source contains call setProfiles in internal/web/app/src/lib/session.tsx at line 478 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/lib/session.tsx at line 479 - order unresolved
    Note over S,U: Source contains call fetchProfiles in internal/web/app/src/lib/session.tsx at line 484 - order unresolved
    Note over S,U: Source contains call setProfiles in internal/web/app/src/lib/session.tsx at line 485 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/lib/session.tsx at line 452 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/lib/session.tsx at line 452 - order unresolved
    Note over S,U: Source contains call beginEpoch in internal/web/app/src/lib/session.tsx at line 453 - order unresolved
    Note over S,U: Source contains call relockMutation in internal/web/app/src/lib/session.tsx at line 455 - order unresolved
    Note over S,U: Source contains call loadEpoch in internal/web/app/src/lib/session.tsx at line 457 - order unresolved
```
