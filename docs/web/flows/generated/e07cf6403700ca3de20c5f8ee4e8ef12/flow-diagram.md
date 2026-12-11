# Manage subscriptions and retention kinds — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:3812876bea2833d22454b7951b6e7f21 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/SubscriptionsPage\.tsx:38; symbol: SubscriptionsPage; span SHA256: 882acfccc430b9f86b4a21317df8134e7852ba52a286af6b19fec9c98fcf38ad.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow e07cf6403700ca3de20c5f8ee4e8ef12
    Note over S,U: Source contains call useT at line 39 - order unresolved
    Note over S,U: Source contains call useSession at line 40 - order unresolved
    Note over S,U: Source contains call async at line 145 - order unresolved
    Note over S,U: Source contains call setError at line 146 - order unresolved
    Note over S,U: Source contains call removeSubscription at line 148 - order unresolved
    Note over S,U: Source contains call load at line 149 - order unresolved
    Note over S,U: Source contains call setError at line 151 - order unresolved
    Note over S,U: Source contains call t at line 151 - order unresolved
```
