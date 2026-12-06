## 1. Identity foundation

- [x] 1.1 Append catalog schema for the stable server scope and versioned Live Source identity aliases
- [x] 1.2 Implement strong first-use provisioning, strict protected-file validation, atomic persistence, and fixed redacted failures
- [x] 1.3 Replace the public-hash projection with domain-separated HMAC scoped by server, Library, plugin/provider, and source schema

## 2. Lifecycle

- [x] 2.1 Preserve identifiers across encrypted Backup Set restore and fail closed on partial/wrong-scope restore
- [x] 2.2 Implement one-generation dual-read rotation, bounded alias migration, rollback, and guarded retirement
- [x] 2.3 Keep connector activation dormant and document the recovery/retirement boundary

## 3. Verification

- [x] 3.1 Add hostile enumeration, cross-scope unlinkability, repeat-ingest, concurrent-first-use, malformed-material, permissions, and redaction tests
- [x] 3.2 Add restore, bounded migration, dependent-state preservation, rollback, retirement, and collision tests
- [ ] 3.3 Run focused tests, race, vet, affected/security gates, strict OpenSpec validation, and the full gate
- [x] 3.4 Obtain an independent security/correctness subreview before opening a draft PR
