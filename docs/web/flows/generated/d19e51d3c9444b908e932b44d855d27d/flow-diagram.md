# Console libraries: add a library, roots, preview clips, skip detection — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:ab09d2fb07cd933e1fc69d6d1e56da09 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/AddLibrary\.tsx:42; symbol: AddLibrary; span SHA256: ab9e95397d7ea3dbc166cab13fb5e5af59c6450dda53e1165bc373941260ee2f.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow d19e51d3c9444b908e932b44d855d27d
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 58 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 59 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 60 - order unresolved
    Note over S,U: Source contains call libraryTypeOptions in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 61 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 62 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 63 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 65 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 66 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 67 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 68 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 77 - order unresolved
    Note over S,U: Source contains call isLiveSourcePlugin in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 78 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/areas/console/sections/AddLibrary.tsx at line 78 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Libraries.tsx at line 579 - order unresolved
    Note over S,U: Source contains call useSession in internal/web/app/src/areas/console/sections/Libraries.tsx at line 580 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/Libraries.tsx at line 581 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/Libraries.tsx at line 582 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/Libraries.tsx at line 583 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/Libraries.tsx at line 584 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/Libraries.tsx at line 585 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Libraries.tsx at line 586 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/areas/console/sections/Libraries.tsx at line 589 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Libraries.tsx at line 590 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/console/sections/Libraries.tsx at line 593 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/console/sections/Libraries.tsx at line 595 - order unresolved
    Note over S,U: Source contains call queueMicrotask in internal/web/app/src/areas/console/sections/Libraries.tsx at line 599 - order unresolved
    Note over S,U: Source contains call focus in internal/web/app/src/areas/console/sections/Libraries.tsx at line 599 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Libraries.tsx at line 162 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/areas/console/sections/Libraries.tsx at line 163 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Libraries.tsx at line 168 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/console/sections/Libraries.tsx at line 169 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/console/sections/Libraries.tsx at line 171 - order unresolved
    Note over S,U: Source contains call setSavedRoots in internal/web/app/src/areas/console/sections/Libraries.tsx at line 172 - order unresolved
    Note over S,U: Source contains call useLocation in internal/web/app/src/areas/console/sections/Libraries.tsx at line 177 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/console/sections/Libraries.tsx at line 178 - order unresolved
    Note over S,U: Source contains call getElementById in internal/web/app/src/areas/console/sections/Libraries.tsx at line 179 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Libraries.tsx at line 181 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Libraries.tsx at line 182 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Libraries.tsx at line 183 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Libraries.tsx at line 185 - order unresolved
    Note over S,U: Source contains call useRescanState in internal/web/app/src/areas/console/sections/Libraries.tsx at line 186 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/areas/console/sections/Libraries.tsx at line 188 - order unresolved
    Note over S,U: Source contains call isLiveSourcePlugin in internal/web/app/src/areas/console/sections/Libraries.tsx at line 192 - order unresolved
    Note over S,U: Source contains call isBeamfallAppStoreHost in internal/web/app/src/areas/console/sections/Libraries.tsx at line 193 - order unresolved
    Note over S,U: Source contains call useLibraryIconSymbol in internal/web/app/src/areas/console/sections/Libraries.tsx at line 194 - order unresolved
    Note over S,U: Source contains call join in internal/web/app/src/areas/console/sections/Libraries.tsx at line 198 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/console/sections/Libraries.tsx at line 199 - order unresolved
    Note over S,U: Source contains call split in internal/web/app/src/areas/console/sections/Libraries.tsx at line 201 - order unresolved
    Note over S,U: Source contains call all in internal/web/app/src/areas/console/sections/Libraries.tsx at line 202 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/Libraries.tsx at line 202 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/areas/console/sections/Libraries.tsx at line 202 - order unresolved
    Note over S,U: Source contains call probeRoot in internal/web/app/src/areas/console/sections/Libraries.tsx at line 202 - order unresolved
    Note over S,U: Source contains call then in internal/web/app/src/areas/console/sections/Libraries.tsx at line 202 - order unresolved
    Note over S,U: Source contains call setRootProblems in internal/web/app/src/areas/console/sections/Libraries.tsx at line 207 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/areas/console/sections/Libraries.tsx at line 112 - order unresolved
    Note over S,U: Source contains call split in internal/web/app/src/areas/console/sections/Libraries.tsx at line 91 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/console/sections/Libraries.tsx at line 91 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/areas/console/sections/Libraries.tsx at line 215 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/areas/console/sections/Libraries.tsx at line 215 - order unresolved
    Note over S,U: Source contains call setScanFolders in internal/web/app/src/areas/console/sections/Libraries.tsx at line 217 - order unresolved
    Note over S,U: Source contains call setScanRoot in internal/web/app/src/areas/console/sections/Libraries.tsx at line 218 - order unresolved
    Note over S,U: Source contains call fetchFolderTree in internal/web/app/src/areas/console/sections/Libraries.tsx at line 222 - order unresolved
    Note over S,U: Source contains call all in internal/web/app/src/areas/console/sections/Libraries.tsx at line 609 - order unresolved
    Note over S,U: Source contains call refresh in internal/web/app/src/areas/console/sections/Libraries.tsx at line 609 - order unresolved
    Note over S,U: Source contains call setSavingRoots in internal/web/app/src/areas/console/sections/Libraries.tsx at line 248 - order unresolved
    Note over S,U: Source contains call setRootsError in internal/web/app/src/areas/console/sections/Libraries.tsx at line 249 - order unresolved
    Note over S,U: Source contains call setLibraryRoots in internal/web/app/src/areas/console/sections/Libraries.tsx at line 251 - order unresolved
    Note over S,U: Source contains call setSavedRoots in internal/web/app/src/areas/console/sections/Libraries.tsx at line 252 - order unresolved
    Note over S,U: Source contains call onChanged in internal/web/app/src/areas/console/sections/Libraries.tsx at line 253 - order unresolved
    Note over S,U: Source contains call setRootsError in internal/web/app/src/areas/console/sections/Libraries.tsx at line 256 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Libraries.tsx at line 256 - order unresolved
    Note over S,U: Source contains call setSavingRoots in internal/web/app/src/areas/console/sections/Libraries.tsx at line 260 - order unresolved
    Note over S,U: Source contains call push in internal/web/app/src/areas/console/sections/Libraries.tsx at line 225 - order unresolved
    Note over S,U: Source contains call forEach in internal/web/app/src/areas/console/sections/Libraries.tsx at line 226 - order unresolved
```
