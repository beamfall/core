# Viewer My Data / privacy: summary, event log, sessions, stream tokens, export — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:acc362561c516ccec31539cb78cf4958 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/viewer/pages/MyDataPage\.tsx:57; symbol: ALL\_LIBRARIES; span SHA256: eb3f07ba74a0fc603288f92ab1ebcf39cb6f259d1a28387ee36024bb03f48ee7.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow f8d45946aa49284f1b86ebef0c980b98
    Note over S,U: Source contains call useT at line 711 - order unresolved
    Note over S,U: Source contains call t at line 714 - order unresolved
    Note over S,U: Source contains call t at line 716 - order unresolved
    Note over S,U: Source contains call t at line 717 - order unresolved
    Note over S,U: Source contains call mediaPath at line 724 - order unresolved
    Note over S,U: Source contains call libraryName at line 730 - order unresolved
    Note over S,U: Source contains call formatDateTime at line 734 - order unresolved
    Note over S,U: Source contains call useT at line 612 - order unresolved
    Note over S,U: Source contains call t at line 620 - order unresolved
    Note over S,U: Source contains call t at line 623 - order unresolved
    Note over S,U: Source contains call t at line 629 - order unresolved
    Note over S,U: Source contains call map at line 630 - order unresolved
    Note over S,U: Source contains call libraryName at line 632 - order unresolved
    Note over S,U: Source contains call t at line 639 - order unresolved
    Note over S,U: Source contains call onFromChange at line 644 - order unresolved
    Note over S,U: Source contains call t at line 649 - order unresolved
    Note over S,U: Source contains call onToChange at line 654 - order unresolved
    Note over S,U: Source contains call t at line 661 - order unresolved
    Note over S,U: Source contains call t at line 664 - order unresolved
    Note over S,U: Source contains call t at line 672 - order unresolved
    Note over S,U: Source contains call map at line 675 - order unresolved
    Note over S,U: Source contains call t at line 683 - order unresolved
    Note over S,U: Source contains call t at line 692 - order unresolved
    Note over S,U: Source contains call t at line 695 - order unresolved
    Note over S,U: Source contains call useT at line 67 - order unresolved
    Note over S,U: Source contains call useSession at line 68 - order unresolved
    Note over S,U: Source contains call useMemo at line 71 - order unresolved
    Note over S,U: Source contains call Map at line 72 - order unresolved
    Note over S,U: Source contains call map at line 72 - order unresolved
    Note over S,U: Source contains call useCallback at line 75 - order unresolved
    Note over S,U: Source contains call get at line 76 - order unresolved
    Note over S,U: Source contains call t at line 76 - order unresolved
    Note over S,U: Source contains call useState at line 85 - order unresolved
    Note over S,U: Source contains call useState at line 86 - order unresolved
    Note over S,U: Source contains call useState at line 107 - order unresolved
    Note over S,U: Source contains call useState at line 109 - order unresolved
    Note over S,U: Source contains call useT at line 741 - order unresolved
    Note over S,U: Source contains call push at line 743 - order unresolved
    Note over S,U: Source contains call formatDateTime at line 744 - order unresolved
    Note over S,U: Source contains call push at line 745 - order unresolved
    Note over S,U: Source contains call join at line 753 - order unresolved
    Note over S,U: Source contains call t at line 756 - order unresolved
    Note over S,U: Source contains call useT at line 367 - order unresolved
    Note over S,U: Source contains call t at line 370 - order unresolved
    Note over S,U: Source contains call t at line 371 - order unresolved
    Note over S,U: Source contains call t at line 372 - order unresolved
    Note over S,U: Source contains call t at line 373 - order unresolved
    Note over S,U: Source contains call t at line 374 - order unresolved
    Note over S,U: Source contains call max at line 377 - order unresolved
    Note over S,U: Source contains call map at line 377 - order unresolved
    Note over S,U: Source contains call t at line 379 - order unresolved
    Note over S,U: Source contains call map at line 384 - order unresolved
    Note over S,U: Source contains call toLocaleString at line 386 - order unresolved
    Note over S,U: Source contains call t at line 393 - order unresolved
    Note over S,U: Source contains call formatDate at line 394 - order unresolved
    Note over S,U: Source contains call formatDate at line 395 - order unresolved
    Note over S,U: Source contains call t at line 397 - order unresolved
    Note over S,U: Source contains call t at line 401 - order unresolved
    Note over S,U: Source contains call map at line 403 - order unresolved
    Note over S,U: Source contains call libraryName at line 407 - order unresolved
    Note over S,U: Source contains call stringify at line 827 - order unresolved
    Note over S,U: Source contains call Blob at line 828 - order unresolved
    Note over S,U: Source contains call createObjectURL at line 829 - order unresolved
    Note over S,U: Source contains call createElement at line 830 - order unresolved
    Note over S,U: Source contains call appendChild at line 834 - order unresolved
    Note over S,U: Source contains call click at line 836 - order unresolved
    Note over S,U: Source contains call remove at line 838 - order unresolved
    Note over S,U: Source contains call setTimeout at line 839 - order unresolved
    Note over S,U: Source contains call revokeObjectURL at line 839 - order unresolved
    Note over S,U: Source contains call Date at line 869 - order unresolved
    Note over S,U: Source contains call isNaN at line 870 - order unresolved
    Note over S,U: Source contains call getTime at line 870 - order unresolved
    Note over S,U: Source contains call toLocaleDateString at line 871 - order unresolved
    Note over S,U: Source contains call Date at line 861 - order unresolved
    Note over S,U: Source contains call isNaN at line 862 - order unresolved
    Note over S,U: Source contains call getTime at line 862 - order unresolved
    Note over S,U: Source contains call toLocaleString at line 863 - order unresolved
    Note over S,U: Source contains call localDateBound at line 159 - order unresolved
    Note over S,U: Source contains call localDateBound at line 160 - order unresolved
    Note over S,U: Source contains call setApplied at line 163 - order unresolved
    Note over S,U: Source contains call setOffset at line 164 - order unresolved
    Note over S,U: Source contains call setDraftLibrary at line 168 - order unresolved
    Note over S,U: Source contains call setDraftFrom at line 169 - order unresolved
    Note over S,U: Source contains call setDraftTo at line 170 - order unresolved
    Note over S,U: Source contains call setApplied at line 171 - order unresolved
    Note over S,U: Source contains call setOffset at line 172 - order unresolved
    Note over S,U: Source contains call setDeleteError at line 194 - order unresolved
    Note over S,U: Source contains call setDeleteMsg at line 195 - order unresolved
    Note over S,U: Source contains call confirm at line 198 - order unresolved
    Note over S,U: Source contains call t at line 198 - order unresolved
    Note over S,U: Source contains call deleteMyEngagement at line 202 - order unresolved
    Note over S,U: Source contains call finishDeleteSuccess at line 203 - order unresolved
    Note over S,U: Source contains call toLowerCase at line 206 - order unresolved
    Note over S,U: Source contains call includes at line 206 - order unresolved
    Note over S,U: Source contains call setPinDialogError at line 208 - order unresolved
    Note over S,U: Source contains call setPinDialogOpen at line 209 - order unresolved
    Note over S,U: Source contains call setDeleteError at line 212 - order unresolved
    Note over S,U: Source contains call t at line 212 - order unresolved
    Note over S,U: Source contains call setExportError at line 176 - order unresolved
    Note over S,U: Source contains call setExportMsg at line 177 - order unresolved
    Note over S,U: Source contains call fetchMyEngagement at line 179 - order unresolved
    Note over S,U: Source contains call downloadJSON at line 180 - order unresolved
    Note over S,U: Source contains call setExportMsg at line 181 - order unresolved
    Note over S,U: Source contains call t at line 181 - order unresolved
    Note over S,U: Source contains call setExportError at line 183 - order unresolved
    Note over S,U: Source contains call t at line 183 - order unresolved
    Note over S,U: Source contains call useCallback at line 111 - order unresolved
    Note over S,U: Source contains call async at line 111 - order unresolved
    Note over S,U: Source contains call setSessionsError at line 112 - order unresolved
    Note over S,U: Source contains call setInfo at line 114 - order unresolved
    Note over S,U: Source contains call fetchMySessions at line 114 - order unresolved
    Note over S,U: Source contains call setSessionsError at line 116 - order unresolved
    Note over S,U: Source contains call t at line 116 - order unresolved
    Note over S,U: Source contains call useCallback at line 129 - order unresolved
    Note over S,U: Source contains call async at line 129 - order unresolved
    Note over S,U: Source contains call setLogError at line 130 - order unresolved
    Note over S,U: Source contains call setLogPage at line 132 - order unresolved
    Note over S,U: Source contains call fetchMyEngagementLog at line 133 - order unresolved
    Note over S,U: Source contains call setLogError at line 140 - order unresolved
    Note over S,U: Source contains call t at line 140 - order unresolved
    Note over S,U: Source contains call useCallback at line 120 - order unresolved
    Note over S,U: Source contains call async at line 120 - order unresolved
    Note over S,U: Source contains call setSummaryError at line 121 - order unresolved
    Note over S,U: Source contains call setSummary at line 123 - order unresolved
    Note over S,U: Source contains call fetchMyDataSummary at line 123 - order unresolved
    Note over S,U: Source contains call setSummaryError at line 125 - order unresolved
    Note over S,U: Source contains call t at line 125 - order unresolved
```
