# Manage curation: fields, relations and files of a Media — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:7f169a212dc9701d4b5063f9b7ce8da6 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/CurationPage\.tsx:54; symbol: CurationPage; span SHA256: 787a5d250ba7be37e9ed701cd3b7ee65a118836277f33067c79d3c7d8fe41370.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 3d8432e8a48564693b1c5b210720b534
    Note over S,U: Source contains call useI18n at line 55 - order unresolved
    Note over S,U: Source contains call useSearchParams at line 56 - order unresolved
    Note over S,U: Source contains call get at line 57 - order unresolved
    Note over S,U: Source contains call trim at line 57 - order unresolved
    Note over S,U: Source contains call get at line 58 - order unresolved
```
