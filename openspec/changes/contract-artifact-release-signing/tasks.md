## 1. Signing

- [x] 1.1 Envelope, statement, key id and reference verifier in `tools/wire-contract/artifactsign`
- [x] 1.2 Operator command `cmd/sign-artifact` with keychain and env key sources
- [x] 1.3 Fixture tests: accept, corpus and pin replaced together, swapped key, tamper, absent envelope

## 2. Gate and docs

- [x] 2.1 Key-free registry-wide signature check in `internal/conformance`
- [x] 2.2 Release runbook and docs index entry
- [ ] 2.3 Operator provisions the release key, signs the W-series corpus, records `releaseSigning`
