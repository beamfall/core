# Console library health: dimensions, drilldowns, bulk remediation — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:14ce4f588cdaccb3c45c9e9c6e03edfe -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/Health\.tsx:133; symbol: CountCell; span SHA256: 7755a284d71063c1849828a63924ea2de0812913970f2d5dc57e5a2ff7667eda.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow f3c227244d89f121fb0275b6a0484107
    Note over S,U: Source contains call String at line 151 - order unresolved
    Note over S,U: Source contains call useT at line 391 - order unresolved
    Note over S,U: Source contains call useAsync at line 392 - order unresolved
    Note over S,U: Source contains call useT at line 191 - order unresolved
    Note over S,U: Source contains call Set at line 192 - order unresolved
    Note over S,U: Source contains call useAsync at line 199 - order unresolved
    Note over S,U: Source contains call resolve at line 202 - order unresolved
    Note over S,U: Source contains call fetchHealthDrilldown at line 203 - order unresolved
    Note over S,U: Source contains call useAsync at line 210 - order unresolved
    Note over S,U: Source contains call fetchDuplicateGroups at line 213 - order unresolved
    Note over S,U: Source contains call resolve at line 214 - order unresolved
    Note over S,U: Source contains call flatMap at line 222 - order unresolved
    Note over S,U: Source contains call slice at line 222 - order unresolved
    Note over S,U: Source contains call Boolean at line 224 - order unresolved
    Note over S,U: Source contains call setDrill at line 415 - order unresolved
    Note over S,U: Source contains call setDrill at line 419 - order unresolved
    Note over S,U: Source contains call refresh at line 420 - order unresolved
    Note over S,U: Source contains call setDrill at line 402 - order unresolved
    Note over S,U: Source contains call bulkBlockedReason at line 410 - order unresolved
    Note over S,U: Source contains call runHealthBulkOp at line 397 - order unresolved
    Note over S,U: Source contains call refresh at line 398 - order unresolved
    Note over S,U: Source contains call from at line 262 - order unresolved
    Note over S,U: Source contains call runHealthBulkOpSelected at line 264 - order unresolved
    Note over S,U: Source contains call onDone at line 265 - order unresolved
    Note over S,U: Source contains call setChecked at line 240 - order unresolved
    Note over S,U: Source contains call Set at line 240 - order unresolved
    Note over S,U: Source contains call setChecked at line 242 - order unresolved
    Note over S,U: Source contains call Set at line 242 - order unresolved
    Note over S,U: Source contains call map at line 242 - order unresolved
    Note over S,U: Source contains call setChecked at line 247 - order unresolved
    Note over S,U: Source contains call Set at line 248 - order unresolved
    Note over S,U: Source contains call every at line 249 - order unresolved
    Note over S,U: Source contains call has at line 249 - order unresolved
    Note over S,U: Source contains call delete at line 252 - order unresolved
    Note over S,U: Source contains call add at line 254 - order unresolved
    Note over S,U: Source contains call setChecked at line 227 - order unresolved
    Note over S,U: Source contains call Set at line 228 - order unresolved
    Note over S,U: Source contains call has at line 229 - order unresolved
    Note over S,U: Source contains call delete at line 230 - order unresolved
    Note over S,U: Source contains call add at line 232 - order unresolved
```
