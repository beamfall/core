## 1. Contract and key persistence

- [x] 1.1 Specify the versioned hybrid suite, authenticated context and dual-read migration
- [x] 1.2 Derive the hybrid recipient from the existing human Backup Key with domain separation
- [x] 1.3 Persist the additive public hybrid recipient and bind it to the legacy public key
- [x] 1.4 Make hybrid installation crash-consistent and fence legacy-only binary rollback

## 2. Envelope implementation

- [x] 2.1 Write hybrid HPKE wraps for newly provisioned context-bound backups and Backup Sets
- [x] 2.2 Restore BBK1 v1-v3 and the new hybrid version without rewriting old ciphertext
- [x] 2.3 Fail closed on unknown suites, mixed fields, key substitution, downgrade and truncation

## 3. Evidence

- [x] 3.1 Add deterministic cross-version golden vectors and adversarial tests
- [x] 3.2 Record wrap/unwrap performance and allocation budgets on a single-core slower-NAS profile
- [x] 3.3 Run focused normal tests and strict OpenSpec validation
- [x] 3.4 Run focused race tests
- [x] 3.5 Run the canonical full gate before merge
