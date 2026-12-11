# Manage area shell: route table, nav groups, admin lock — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:6d8542ad14b6a67b4e935b8d909e9802 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/index\.tsx:330; symbol: AdminUnlocked; span SHA256: 2fbb9c781a0203abe431258f0a69e258cc97a537c32fb8a006ec511fe1ae2a91.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 6236381b2381a125e7d325200023a2b4
    Note over S,U: Source contains call useEffect at line 331 - order unresolved
    Note over S,U: Source contains call onChange at line 332 - order unresolved
    Note over S,U: Source contains call onChange at line 333 - order unresolved
    Note over S,U: Source contains call useLocation at line 261 - order unresolved
    Note over S,U: Source contains call useRegister at line 339 - order unresolved
    Note over S,U: Source contains call useSession at line 340 - order unresolved
    Note over S,U: Source contains call useLocation at line 341 - order unresolved
    Note over S,U: Source contains call useT at line 342 - order unresolved
    Note over S,U: Source contains call useEffect at line 348 - order unresolved
    Note over S,U: Source contains call setRegister at line 348 - order unresolved
    Note over S,U: Source contains call t at line 353 - order unresolved
    Note over S,U: Source contains call t at line 365 - order unresolved
    Note over S,U: Source contains call useState at line 270 - order unresolved
    Note over S,U: Source contains call useRef at line 271 - order unresolved
    Note over S,U: Source contains call matchRoutes at line 222 - order unresolved
    Note over S,U: Source contains call useCallback at line 274 - order unresolved
    Note over S,U: Source contains call splice at line 275 - order unresolved
    Note over S,U: Source contains call resolve at line 275 - order unresolved
```
