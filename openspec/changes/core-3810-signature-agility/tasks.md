## 1. Contract

- [x] 1.1 Define the strict versioned multi-signature container and domain-separated signing input
- [x] 1.2 Publish cross-language schema and golden vectors with size/performance budgets
- [x] 1.3 Add optional format seams without changing current Ed25519 acceptance or writes

## 2. Negative coverage

- [x] 2.1 Reject missing, duplicate, unknown, unsorted and oversized signature entries
- [x] 2.2 Reject algorithm/key substitution, domain confusion, reordering ambiguity and rollback
- [x] 2.3 Prove legacy release, plugin, integration and offline statement readers remain unchanged

## 3. Validation

- [x] 3.1 Run focused normal and race tests after the shared heavy gate lane is released
- [x] 3.2 Validate the OpenSpec change strictly
- [ ] 3.3 Run the canonical Core gate before merge
