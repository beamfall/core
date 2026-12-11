# Manage artwork slots and candidates — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:162629d2a5437184156d26a846172605 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/ArtworkPage\.tsx:24; symbol: ArtworkPage; span SHA256: 4de7fcc23356a35273de7275a550023fc96b76a9ce3b9990683a7e6a851f080d.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 2ee85e517ea59a2a44c6f1b91291d7fd
    Note over S,U: Source contains call useT at line 25 - order unresolved
    Note over S,U: Source contains call useState at line 26 - order unresolved
    Note over S,U: Source contains call useState at line 27 - order unresolved
    Note over S,U: Source contains call useState at line 30 - order unresolved
    Note over S,U: Source contains call useState at line 31 - order unresolved
    Note over S,U: Source contains call useRef at line 34 - order unresolved
    Note over S,U: Source contains call useT at line 150 - order unresolved
    Note over S,U: Source contains call Set at line 151 - order unresolved
    Note over S,U: Source contains call t at line 156 - order unresolved
    Note over S,U: Source contains call t at line 158 - order unresolved
    Note over S,U: Source contains call t at line 160 - order unresolved
    Note over S,U: Source contains call map at line 170 - order unresolved
    Note over S,U: Source contains call isRelativePreviewURL at line 176 - order unresolved
    Note over S,U: Source contains call has at line 176 - order unresolved
    Note over S,U: Source contains call setBroken at line 181 - order unresolved
    Note over S,U: Source contains call Set at line 181 - order unresolved
    Note over S,U: Source contains call add at line 181 - order unresolved
    Note over S,U: Source contains call t at line 185 - order unresolved
    Note over S,U: Source contains call provenance at line 191 - order unresolved
    Note over S,U: Source contains call provenance at line 193 - order unresolved
    Note over S,U: Source contains call t at line 193 - order unresolved
    Note over S,U: Source contains call t at line 196 - order unresolved
    Note over S,U: Source contains call onPin at line 204 - order unresolved
    Note over S,U: Source contains call t at line 206 - order unresolved
    Note over S,U: Source contains call async at line 36 - order unresolved
    Note over S,U: Source contains call fetchArtworkCandidates at line 39 - order unresolved
    Note over S,U: Source contains call setSlots at line 40 - order unresolved
    Note over S,U: Source contains call setSlots at line 43 - order unresolved
    Note over S,U: Source contains call async at line 47 - order unresolved
    Note over S,U: Source contains call setError at line 48 - order unresolved
    Note over S,U: Source contains call trim at line 49 - order unresolved
    Note over S,U: Source contains call setLoadedID at line 52 - order unresolved
    Note over S,U: Source contains call setSlots at line 53 - order unresolved
    Note over S,U: Source contains call all at line 54 - order unresolved
    Note over S,U: Source contains call map at line 54 - order unresolved
    Note over S,U: Source contains call loadSlot at line 54 - order unresolved
    Note over S,U: Source contains call async at line 57 - order unresolved
    Note over S,U: Source contains call setError at line 58 - order unresolved
    Note over S,U: Source contains call setPinningID at line 59 - order unresolved
    Note over S,U: Source contains call pinArtworkCandidate at line 61 - order unresolved
    Note over S,U: Source contains call setMediaFieldLock at line 63 - order unresolved
    Note over S,U: Source contains call catch at line 63 - order unresolved
    Note over S,U: Source contains call loadSlot at line 66 - order unresolved
    Note over S,U: Source contains call setError at line 68 - order unresolved
    Note over S,U: Source contains call t at line 68 - order unresolved
    Note over S,U: Source contains call setPinningID at line 70 - order unresolved
```
