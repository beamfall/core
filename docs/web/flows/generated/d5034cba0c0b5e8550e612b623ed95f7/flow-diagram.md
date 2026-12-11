# Console overview: owner tasks, setup checklist, needs\-attention queue — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:9bb6966184c644d1449ead9efd2b1b95 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/OwnerTasks\.tsx:66; symbol: OwnerTasks; span SHA256: 0ad919b5f193d62405ffe6f8ed8bdf75a839aba68215e40ceedbd74362b07101.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow d5034cba0c0b5e8550e612b623ed95f7
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/OwnerTasks.tsx at line 67 - order unresolved
    Note over S,U: Source contains call useAnyRescanActive in internal/web/app/src/areas/console/OwnerTasks.tsx at line 68 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/OwnerTasks.tsx at line 69 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/OwnerTasks.tsx at line 70 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/OwnerTasks.tsx at line 71 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/OwnerTasks.tsx at line 72 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/OwnerTasks.tsx at line 73 - order unresolved
    Note over S,U: Source contains call every in internal/web/app/src/areas/console/OwnerTasks.tsx at line 76 - order unresolved
    Note over S,U: Source contains call libraryPluginIDs in internal/web/app/src/areas/console/OwnerTasks.tsx at line 80 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/console/OwnerTasks.tsx at line 83 - order unresolved
    Note over S,U: Source contains call flatMap in internal/web/app/src/areas/console/OwnerTasks.tsx at line 84 - order unresolved
    Note over S,U: Source contains call groupProviderKeys in internal/web/app/src/areas/console/OwnerTasks.tsx at line 84 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/console/OwnerTasks.tsx at line 85 - order unresolved
    Note over S,U: Source contains call keyNeededForLibraries in internal/web/app/src/areas/console/OwnerTasks.tsx at line 85 - order unresolved
    Note over S,U: Source contains call unmatchedTotal in internal/web/app/src/areas/console/OwnerTasks.tsx at line 89 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 97 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 98 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 102 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 106 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 116 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 117 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 122 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 123 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 127 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 135 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 136 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 141 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 142 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 150 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 151 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 156 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 157 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/OwnerTasks.tsx at line 158 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/index.tsx at line 134 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/index.tsx at line 135 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/index.tsx at line 140 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/index.tsx at line 141 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/index.tsx at line 142 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/index.tsx at line 146 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/index.tsx at line 147 - order unresolved
    Note over S,U: Source contains call firstValueOpen in internal/web/app/src/areas/console/index.tsx at line 154 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/console/index.tsx at line 168 - order unresolved
    Note over S,U: Source contains call unresolvedFailedJobs in internal/web/app/src/areas/console/index.tsx at line 169 - order unresolved
    Note over S,U: Source contains call healthAttention in internal/web/app/src/areas/console/index.tsx at line 170 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 183 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 184 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 188 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 189 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/index.tsx at line 193 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 195 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 207 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/index.tsx at line 218 - order unresolved
    Note over S,U: Source contains call libraryFoldersLink in internal/web/app/src/areas/console/index.tsx at line 222 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 225 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 227 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/index.tsx at line 230 - order unresolved
    Note over S,U: Source contains call libraryFoldersLink in internal/web/app/src/areas/console/index.tsx at line 237 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 242 - order unresolved
    Note over S,U: Source contains call jobKindLabel in internal/web/app/src/areas/console/index.tsx at line 242 - order unresolved
    Note over S,U: Source contains call jobTargetDetail in internal/web/app/src/areas/console/index.tsx at line 243 - order unresolved
    Note over S,U: Source contains call jobTargetDetail in internal/web/app/src/areas/console/index.tsx at line 245 - order unresolved
    Note over S,U: Source contains call redactJobLogPayload in internal/web/app/src/areas/console/index.tsx at line 250 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 254 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/index.tsx at line 257 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 260 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 262 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/index.tsx at line 265 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 267 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/index.tsx at line 268 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 166 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 167 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 168 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 171 - order unresolved
    Note over S,U: Source contains call migrationResumeJob in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 172 - order unresolved
    Note over S,U: Source contains call firstValueProgress in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 174 - order unresolved
    Note over S,U: Source contains call fetchSourceItems in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 99 - order unresolved
    Note over S,U: Source contains call Set in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 150 - order unresolved
    Note over S,U: Source contains call getItem in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 151 - order unresolved
    Note over S,U: Source contains call split in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 152 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 153 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 156 - order unresolved
    Note over S,U: Source contains call has in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 160 - order unresolved
    Note over S,U: Source contains call fetchUnmatchedQueuePages in internal/web/app/src/lib/graphql/manage.ts at line 1969 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 183 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 184 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 185 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 186 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/SetupChecklist.tsx at line 187 - order unresolved
```
