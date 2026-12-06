## 1. Registry & Group state

- [x] 1.1 Add hashed join code state to `conductor.Group` (`conductor.go`) and `joinCodes` index + cleanup helpers (`registry.go`, `party.go`)
- [x] 1.2 Ensure `reapAbandoned`, `Leave`, `leaveParty`, and `EndParty` clear group join codes under `r.mu -> g.mu`

## 2. Join code lifecycle

- [x] 2.1 Implement `NormalizeJoinCode`, `IssueJoinCode`, `RevokeJoinCode`, `LookupJoinCode`, and `JoinByCode` in `internal/conductor/party_code.go`

## 3. Verification

- [x] 3.1 Add unit and concurrency (`-race`) tests in `internal/conductor/party_code_test.go`
- [ ] 3.2 Verify CI `gate` and `race` workflows pass on PR
