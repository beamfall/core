# Create a Media from an unmatched record and upload artwork — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:807561dd4a10701ef7f48396cf60ca6c -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/unmatched/CreateMediaForm\.tsx:26; symbol: ARTWORK\_SLOT; span SHA256: 8e67075a8aab38f7bf5c9b674127821fdd38583d97555893a5165ab87cc49be3.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 6c5316a98e80fcee0fad200be1034235
    Note over S,U: Source contains call useT at line 93 - order unresolved
    Note over S,U: Source contains call useState at line 94 - order unresolved
    Note over S,U: Source contains call useState at line 95 - order unresolved
    Note over S,U: Source contains call useState at line 96 - order unresolved
    Note over S,U: Source contains call useState at line 98 - order unresolved
    Note over S,U: Source contains call useState at line 99 - order unresolved
    Note over S,U: Source contains call useState at line 100 - order unresolved
    Note over S,U: Source contains call useState at line 101 - order unresolved
    Note over S,U: Source contains call useRef at line 111 - order unresolved
    Note over S,U: Source contains call useEffect at line 112 - order unresolved
    Note over S,U: Source contains call setTargetLibraryID at line 113 - order unresolved
    Note over S,U: Source contains call useEffect at line 115 - order unresolved
    Note over S,U: Source contains call trim at line 64 - order unresolved
    Note over S,U: Source contains call Number at line 66 - order unresolved
    Note over S,U: Source contains call Date at line 67 - order unresolved
    Note over S,U: Source contains call getFullYear at line 67 - order unresolved
    Note over S,U: Source contains call test at line 68 - order unresolved
    Note over S,U: Source contains call getIdentityEpochSignal at line 130 - order unresolved
    Note over S,U: Source contains call async at line 137 - order unresolved
    Note over S,U: Source contains call captureGeneration at line 138 - order unresolved
    Note over S,U: Source contains call trim at line 139 - order unresolved
    Note over S,U: Source contains call validateYear at line 140 - order unresolved
    Note over S,U: Source contains call setTitleError at line 141 - order unresolved
    Note over S,U: Source contains call t at line 141 - order unresolved
    Note over S,U: Source contains call setYearError at line 142 - order unresolved
    Note over S,U: Source contains call t at line 142 - order unresolved
    Note over S,U: Source contains call setBusy at line 147 - order unresolved
    Note over S,U: Source contains call setSaveError at line 148 - order unresolved
    Note over S,U: Source contains call createMediaFromUnmatched at line 150 - order unresolved
    Note over S,U: Source contains call uploadArtwork at line 158 - order unresolved
    Note over S,U: Source contains call current at line 162 - order unresolved
    Note over S,U: Source contains call setArtworkError at line 166 - order unresolved
    Note over S,U: Source contains call current at line 174 - order unresolved
    Note over S,U: Source contains call onCreated at line 175 - order unresolved
    Note over S,U: Source contains call current at line 177 - order unresolved
    Note over S,U: Source contains call setSaveError at line 180 - order unresolved
    Note over S,U: Source contains call t at line 180 - order unresolved
    Note over S,U: Source contains call current at line 182 - order unresolved
    Note over S,U: Source contains call setBusy at line 182 - order unresolved
    Note over S,U: Source contains call async at line 186 - order unresolved
    Note over S,U: Source contains call captureGeneration at line 191 - order unresolved
    Note over S,U: Source contains call setBusy at line 192 - order unresolved
    Note over S,U: Source contains call uploadArtwork at line 194 - order unresolved
    Note over S,U: Source contains call current at line 195 - order unresolved
    Note over S,U: Source contains call onCreated at line 196 - order unresolved
    Note over S,U: Source contains call current at line 198 - order unresolved
    Note over S,U: Source contains call setArtworkError at line 199 - order unresolved
    Note over S,U: Source contains call current at line 205 - order unresolved
    Note over S,U: Source contains call setBusy at line 205 - order unresolved
```
