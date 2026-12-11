# Viewer reveal and relock of restricted content — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:155aa66bc436e5243a600319294accf5 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/viewer/components/RevealControls\.tsx:116; symbol: RevealControls; span SHA256: af47a5d0f814e0002788bd166a6a35cbe7e495208ec4ff0bb72fe2686a99cc24.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 4c275a3142cb19d221f107631a2a5676
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 117 - order unresolved
    Note over S,U: Source contains call useSession in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 118 - order unresolved
    Note over S,U: Source contains call usePlayerHost in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 119 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 122 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 125 - order unresolved
    Note over S,U: Source contains call usePending in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 126 - order unresolved
    Note over S,U: Source contains call usePending in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 127 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 131 - order unresolved
    Note over S,U: Source contains call carry in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 133 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 134 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 134 - order unresolved
    Note over S,U: Source contains call setOpen in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 135 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 138 - order unresolved
    Note over S,U: Source contains call carry in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 140 - order unresolved
    Note over S,U: Source contains call setRelockError in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 141 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 141 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 144 - order unresolved
    Note over S,U: Source contains call setRelockError in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 145 - order unresolved
    Note over S,U: Source contains call signalOrCommitted in internal/web/app/src/lib/graphql/viewer.ts at line 237 - order unresolved
    Note over S,U: Source contains call rebindCompatibility in internal/web/app/src/lib/graphql/viewer.ts at line 238 - order unresolved
    Note over S,U: Source contains call rebindCompatibility in internal/web/app/src/lib/graphql/viewer.ts at line 211 - order unresolved
    Note over S,U: Source contains call stop in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 170 - order unresolved
    Note over S,U: Source contains call setRelockError in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 171 - order unresolved
    Note over S,U: Source contains call carry in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 172 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 173 - order unresolved
    Note over S,U: Source contains call prepareRenderFocusRestore in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 175 - order unresolved
    Note over S,U: Source contains call relock in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 176 - order unresolved
    Note over S,U: Source contains call carry in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 178 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 180 - order unresolved
    Note over S,U: Source contains call setError in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 149 - order unresolved
    Note over S,U: Source contains call carry in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 150 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 151 - order unresolved
    Note over S,U: Source contains call prepareRenderFocusRestore in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 153 - order unresolved
    Note over S,U: Source contains call reveal in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 154 - order unresolved
    Note over S,U: Source contains call setOpen in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 156 - order unresolved
    Note over S,U: Source contains call carry in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 158 - order unresolved
    Note over S,U: Source contains call carry in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 161 - order unresolved
    Note over S,U: Source contains call revealErrorKey in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 161 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/viewer/components/RevealControls.tsx at line 163 - order unresolved
```
