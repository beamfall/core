## 1. Leaf package & architecture

- [x] 1.1 Register `"oidc": {}` as a pure stdlib leaf in `internal/conformance/arch_test.go`
- [x] 1.2 Implement endpoint validation, config normalization, and OIDC Discovery in `internal/oidc/oidc.go`
- [x] 1.3 Implement thread-safe single-use PKCE `S256` `TransactionStore`, `AuthorizeURL`, and `ExchangeCode`
- [x] 1.4 Implement cached/rate-limited JWKS verification (`RS*`, `PS*`, `ES*`, `EdDSA`), anti-confusion checks, and `SubjectKey`

## 2. Verification

- [x] 2.1 Add unit and concurrency (`-race`) tests covering discovery, PKCE replay, key rotation, attack headers, all signature families, and claims validation in `internal/oidc/oidc_test.go`
- [ ] 2.2 Verify CI `gate` and `race` workflows pass on PR
