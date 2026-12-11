# Enroll a browser with a pairing code — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:f0990662dc3d6a908622cc8299903ec4 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/enroll/EnrollPage\.tsx:64; symbol: EnrollPage; span SHA256: c47f9fbfc591d8600ffb4e5bf8ad928e38cf084157f16d18d570897e045204fa.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 5e8a562af7af514eb8f5ec046fdb0d99
    Note over S,U: Source contains call useT in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 65 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 66 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 67 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 68 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 69 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 70 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 73 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 74 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 77 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 79 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 81 - order unresolved
    Note over S,U: Source contains call useAskToJoin in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 89 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 91 - order unresolved
    Note over S,U: Source contains call test in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 92 - order unresolved
    Note over S,U: Source contains call replaceState in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 93 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 101 - order unresolved
    Note over S,U: Source contains call URLSearchParams in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 102 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 103 - order unresolved
    Note over S,U: Source contains call hasOwn in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 105 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 106 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 106 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 108 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 108 - order unresolved
    Note over S,U: Source contains call delete in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 110 - order unresolved
    Note over S,U: Source contains call toString in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 111 - order unresolved
    Note over S,U: Source contains call replaceState in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 112 - order unresolved
    Note over S,U: Source contains call defaultDeviceName in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 119 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 121 - order unresolved
    Note over S,U: Source contains call fetchSetupStatus in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 123 - order unresolved
    Note over S,U: Source contains call then in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 123 - order unresolved
    Note over S,U: Source contains call setSecurityMode in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 124 - order unresolved
    Note over S,U: Source contains call fetchOIDCStatus in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 126 - order unresolved
    Note over S,U: Source contains call then in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 126 - order unresolved
    Note over S,U: Source contains call setOidcStatus in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 127 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/enroll/PairingCodeHelp.tsx at line 8 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/areas/enroll/PairingCodeHelp.tsx at line 9 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/enroll/PairingCodeHelp.tsx at line 13 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/enroll/PairingCodeHelp.tsx at line 17 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/enroll/PairingCodeHelp.tsx at line 19 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/enroll/PairingCodeHelp.tsx at line 20 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/enroll/PairingCodeHelp.tsx at line 23 - order unresolved
    Note over S,U: Source contains call postJSON in internal/web/app/src/lib/graphql/auth.ts at line 101 - order unresolved
    Note over S,U: Source contains call settleRebind in internal/web/app/src/lib/graphql/auth.ts at line 102 - order unresolved
    Note over S,U: Source contains call rebindCompatibility in internal/web/app/src/lib/graphql/auth.ts at line 28 - order unresolved
    Note over S,U: Source contains call toUpperCase in internal/web/app/src/areas/enroll/AuthShell.tsx at line 14 - order unresolved
    Note over S,U: Source contains call replace in internal/web/app/src/areas/enroll/AuthShell.tsx at line 14 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 375 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 378 - order unresolved
    Note over S,U: Source contains call isArray in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 393 - order unresolved
    Note over S,U: Source contains call URL in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 396 - order unresolved
    Note over S,U: Source contains call replace in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 404 - order unresolved
    Note over S,U: Source contains call normalizePairingCode in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 405 - order unresolved
    Note over S,U: Source contains call URLSearchParams in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 405 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 405 - order unresolved
    Note over S,U: Source contains call slice in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 405 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 181 - order unresolved
    Note over S,U: Source contains call requestAnimationFrame in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 182 - order unresolved
    Note over S,U: Source contains call focus in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 183 - order unresolved
    Note over S,U: Source contains call select in internal/web/app/src/areas/enroll/EnrollPage.tsx at line 184 - order unresolved
```
