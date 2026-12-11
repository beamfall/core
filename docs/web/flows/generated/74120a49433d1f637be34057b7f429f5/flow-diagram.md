# Backups: history, verify manifest, restore and export — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:b42224772cc1a8bd498b67110696ffb1 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/BackupExportPage\.tsx:118; symbol: BackupExportPage; span SHA256: 9eae9d9d39c2b3071703d4e5f17a9f203efd54f5aefaebeb878dab0d3c1ed978.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 74120a49433d1f637be34057b7f429f5
    Note over S,U: Source contains call useState at line 121 - order unresolved
    Note over S,U: Source contains call useState at line 124 - order unresolved
    Note over S,U: Source contains call setLabel at line 131 - order unresolved
    Note over S,U: Source contains call setStatusRefresh at line 141 - order unresolved
    Note over S,U: Source contains call useT at line 167 - order unresolved
    Note over S,U: Source contains call useState at line 168 - order unresolved
    Note over S,U: Source contains call useState at line 169 - order unresolved
    Note over S,U: Source contains call useState at line 170 - order unresolved
    Note over S,U: Source contains call useState at line 171 - order unresolved
    Note over S,U: Source contains call useEpochRequest at line 181 - order unresolved
    Note over S,U: Source contains call useT at line 759 - order unresolved
    Note over S,U: Source contains call useState at line 760 - order unresolved
    Note over S,U: Source contains call useState at line 762 - order unresolved
    Note over S,U: Source contains call useEpochRequest at line 764 - order unresolved
    Note over S,U: Source contains call useT at line 415 - order unresolved
    Note over S,U: Source contains call t at line 419 - order unresolved
    Note over S,U: Source contains call t at line 420 - order unresolved
    Note over S,U: Source contains call t at line 424 - order unresolved
    Note over S,U: Source contains call t at line 430 - order unresolved
    Note over S,U: Source contains call t at line 434 - order unresolved
    Note over S,U: Source contains call manifestPath at line 436 - order unresolved
    Note over S,U: Source contains call formatDateTime at line 439 - order unresolved
    Note over S,U: Source contains call formatBytes at line 439 - order unresolved
    Note over S,U: Source contains call t at line 450 - order unresolved
    Note over S,U: Source contains call t at line 452 - order unresolved
    Note over S,U: Source contains call useT at line 465 - order unresolved
    Note over S,U: Source contains call t at line 468 - order unresolved
    Note over S,U: Source contains call t at line 472 - order unresolved
    Note over S,U: Source contains call t at line 474 - order unresolved
    Note over S,U: Source contains call t at line 475 - order unresolved
    Note over S,U: Source contains call t at line 476 - order unresolved
    Note over S,U: Source contains call t at line 477 - order unresolved
    Note over S,U: Source contains call t at line 482 - order unresolved
    Note over S,U: Source contains call t at line 484 - order unresolved
    Note over S,U: Source contains call t at line 486 - order unresolved
    Note over S,U: Source contains call t at line 491 - order unresolved
    Note over S,U: Source contains call t at line 493 - order unresolved
    Note over S,U: Source contains call useT at line 390 - order unresolved
    Note over S,U: Source contains call t at line 392 - order unresolved
    Note over S,U: Source contains call t at line 395 - order unresolved
    Note over S,U: Source contains call t at line 397 - order unresolved
    Note over S,U: Source contains call min at line 112 - order unresolved
    Note over S,U: Source contains call floor at line 112 - order unresolved
    Note over S,U: Source contains call log at line 112 - order unresolved
    Note over S,U: Source contains call String at line 114 - order unresolved
    Note over S,U: Source contains call toFixed at line 114 - order unresolved
    Note over S,U: Source contains call split at line 383 - order unresolved
    Note over S,U: Source contains call filter at line 383 - order unresolved
    Note over S,U: Source contains call useRef at line 77 - order unresolved
    Note over S,U: Source contains call useEffect at line 79 - order unresolved
    Note over S,U: Source contains call abort at line 83 - order unresolved
    Note over S,U: Source contains call useCallback at line 88 - order unresolved
    Note over S,U: Source contains call abort at line 89 - order unresolved
    Note over S,U: Source contains call AbortController at line 90 - order unresolved
    Note over S,U: Source contains call withAdminEpoch at line 93 - order unresolved
    Note over S,U: Source contains call useCallback at line 183 - order unresolved
    Note over S,U: Source contains call async at line 183 - order unresolved
    Note over S,U: Source contains call trim at line 184 - order unresolved
    Note over S,U: Source contains call setError at line 186 - order unresolved
    Note over S,U: Source contains call t at line 186 - order unresolved
    Note over S,U: Source contains call beginRequest at line 189 - order unresolved
    Note over S,U: Source contains call setError at line 190 - order unresolved
    Note over S,U: Source contains call setLoading at line 191 - order unresolved
    Note over S,U: Source contains call fetchBackupHistory at line 193 - order unresolved
    Note over S,U: Source contains call current at line 194 - order unresolved
    Note over S,U: Source contains call setEntries at line 195 - order unresolved
    Note over S,U: Source contains call setLoaded at line 196 - order unresolved
    Note over S,U: Source contains call some at line 198 - order unresolved
    Note over S,U: Source contains call setSelected at line 199 - order unresolved
    Note over S,U: Source contains call current at line 202 - order unresolved
    Note over S,U: Source contains call setError at line 203 - order unresolved
    Note over S,U: Source contains call t at line 203 - order unresolved
    Note over S,U: Source contains call current at line 205 - order unresolved
    Note over S,U: Source contains call setLoading at line 205 - order unresolved
    Note over S,U: Source contains call Blob at line 786 - order unresolved
    Note over S,U: Source contains call stringify at line 786 - order unresolved
    Note over S,U: Source contains call createObjectURL at line 789 - order unresolved
    Note over S,U: Source contains call createElement at line 790 - order unresolved
    Note over S,U: Source contains call click at line 793 - order unresolved
    Note over S,U: Source contains call revokeObjectURL at line 794 - order unresolved
    Note over S,U: Source contains call async at line 766 - order unresolved
    Note over S,U: Source contains call beginRequest at line 767 - order unresolved
    Note over S,U: Source contains call setError at line 768 - order unresolved
    Note over S,U: Source contains call setBusy at line 769 - order unresolved
    Note over S,U: Source contains call fetchMetadataExport at line 771 - order unresolved
    Note over S,U: Source contains call current at line 772 - order unresolved
    Note over S,U: Source contains call setExportData at line 773 - order unresolved
    Note over S,U: Source contains call current at line 775 - order unresolved
    Note over S,U: Source contains call setError at line 776 - order unresolved
    Note over S,U: Source contains call t at line 776 - order unresolved
    Note over S,U: Source contains call current at line 778 - order unresolved
    Note over S,U: Source contains call setBusy at line 778 - order unresolved
    Note over S,U: Source contains call async at line 209 - order unresolved
    Note over S,U: Source contains call trim at line 210 - order unresolved
    Note over S,U: Source contains call setError at line 212 - order unresolved
    Note over S,U: Source contains call t at line 212 - order unresolved
    Note over S,U: Source contains call setError at line 215 - order unresolved
    Note over S,U: Source contains call setRunning at line 216 - order unresolved
    Note over S,U: Source contains call runBackup at line 218 - order unresolved
    Note over S,U: Source contains call onStatusChanged at line 219 - order unresolved
    Note over S,U: Source contains call loadHistory at line 221 - order unresolved
    Note over S,U: Source contains call setError at line 223 - order unresolved
    Note over S,U: Source contains call t at line 223 - order unresolved
    Note over S,U: Source contains call setRunning at line 225 - order unresolved
    Note over S,U: Source contains call async at line 229 - order unresolved
    Note over S,U: Source contains call setError at line 230 - order unresolved
    Note over S,U: Source contains call setVerifying at line 231 - order unresolved
    Note over S,U: Source contains call setVerifyResult at line 232 - order unresolved
    Note over S,U: Source contains call verifyBackup at line 234 - order unresolved
    Note over S,U: Source contains call manifestPath at line 234 - order unresolved
    Note over S,U: Source contains call setVerifyResult at line 235 - order unresolved
    Note over S,U: Source contains call setEntries at line 241 - order unresolved
    Note over S,U: Source contains call map at line 242 - order unresolved
    Note over S,U: Source contains call onStatusChanged at line 246 - order unresolved
    Note over S,U: Source contains call setError at line 248 - order unresolved
    Note over S,U: Source contains call t at line 248 - order unresolved
    Note over S,U: Source contains call setVerifying at line 250 - order unresolved
```
