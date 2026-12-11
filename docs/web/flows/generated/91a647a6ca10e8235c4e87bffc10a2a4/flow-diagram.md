# Console server and transcode configuration — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:b89e56ddc682034d64055b3467b90caa -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/Config\.tsx:688; symbol: Config; span SHA256: cf87b5d0b3c2a8081c41ce54a5f24e8c47b3f6572dfc88925186ee95c34fa071.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 91a647a6ca10e8235c4e87bffc10a2a4
    Note over S,U: Source contains call useT at line 110 - order unresolved
    Note over S,U: Source contains call useAsync at line 111 - order unresolved
    Note over S,U: Source contains call useState at line 113 - order unresolved
    Note over S,U: Source contains call useState at line 114 - order unresolved
    Note over S,U: Source contains call useState at line 115 - order unresolved
    Note over S,U: Source contains call useState at line 116 - order unresolved
    Note over S,U: Source contains call useState at line 119 - order unresolved
    Note over S,U: Source contains call useEffect at line 123 - order unresolved
    Note over S,U: Source contains call setForm at line 125 - order unresolved
    Note over S,U: Source contains call setCap at line 126 - order unresolved
    Note over S,U: Source contains call max at line 126 - order unresolved
    Note over S,U: Source contains call max at line 133 - order unresolved
    Note over S,U: Source contains call trim at line 139 - order unresolved
    Note over S,U: Source contains call useT at line 544 - order unresolved
    Note over S,U: Source contains call useAsync at line 545 - order unresolved
    Note over S,U: Source contains call useState at line 547 - order unresolved
    Note over S,U: Source contains call useState at line 549 - order unresolved
    Note over S,U: Source contains call useState at line 550 - order unresolved
    Note over S,U: Source contains call useEffect at line 552 - order unresolved
    Note over S,U: Source contains call setClips at line 553 - order unresolved
    Note over S,U: Source contains call map at line 553 - order unresolved
    Note over S,U: Source contains call useT at line 414 - order unresolved
    Note over S,U: Source contains call useAsync at line 415 - order unresolved
    Note over S,U: Source contains call setPickerNode at line 166 - order unresolved
    Note over S,U: Source contains call setPickerError at line 167 - order unresolved
    Note over S,U: Source contains call requestAnimationFrame at line 168 - order unresolved
    Note over S,U: Source contains call focus at line 168 - order unresolved
    Note over S,U: Source contains call setClips at line 557 - order unresolved
    Note over S,U: Source contains call setSaved at line 558 - order unresolved
    Note over S,U: Source contains call setPickerBusy at line 142 - order unresolved
    Note over S,U: Source contains call setPickerError at line 143 - order unresolved
    Note over S,U: Source contains call setPickerNode at line 145 - order unresolved
    Note over S,U: Source contains call browseServerFolders at line 145 - order unresolved
    Note over S,U: Source contains call setPickerError at line 148 - order unresolved
    Note over S,U: Source contains call t at line 148 - order unresolved
    Note over S,U: Source contains call setPickerBusy at line 151 - order unresolved
    Note over S,U: Source contains call splice at line 563 - order unresolved
    Note over S,U: Source contains call splice at line 564 - order unresolved
    Note over S,U: Source contains call edit at line 565 - order unresolved
    Note over S,U: Source contains call preventDefault at line 569 - order unresolved
    Note over S,U: Source contains call trim at line 570 - order unresolved
    Note over S,U: Source contains call setResults at line 571 - order unresolved
    Note over S,U: Source contains call search at line 571 - order unresolved
    Note over S,U: Source contains call catch at line 571 - order unresolved
    Note over S,U: Source contains call setConsoleConfig at line 418 - order unresolved
    Note over S,U: Source contains call setData at line 419 - order unresolved
    Note over S,U: Source contains call trim at line 158 - order unresolved
    Note over S,U: Source contains call loadPickerFolder at line 159 - order unresolved
    Note over S,U: Source contains call loadPickerFolder at line 160 - order unresolved
    Note over S,U: Source contains call setPickerError at line 161 - order unresolved
    Note over S,U: Source contains call t at line 161 - order unresolved
```
