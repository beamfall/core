## 1. featurecheck

- [ ] 1.1 Compute release progress once and derive the strict failures from it
- [ ] 1.2 Add `-report` and `-json`
- [ ] 1.3 Add the ratchet `release` section check and `-record-release-ratchet`
- [ ] 1.4 Unit tests for report counts, JSON schema, floor, ceiling and the strict exit

## 2. Targets and docs

- [ ] 2.1 Add `release-progress`, `release-feature-gate` and `release-ratchet-record`
- [ ] 2.2 Document the flags in `cmd/featurecheck`, the `testing/features.yaml` header and the coverage docs

## 3. Verify and close

- [ ] 3.1 Run `go test ./cmd/featurecheck`, gofmt, golangci-lint and `openspec validate --all --strict`
- [ ] 3.2 Run the gate manifest test (the gate step command is unchanged), then `make gate` at landing
- [ ] 3.3 `openspec archive core-3592-release-feature-gate` after landing, then complete the ticket
