## 1. Protocol and crypto

- [x] 1.1 Specify BFKW v2 suite, envelope, transcript and hybrid recipient key identifier
- [x] 1.2 Implement HPKE ML-KEM-768+P-256 wrap and strict unwrap/parse dispatch
- [x] 1.3 Keep BFKW v1 read/write behavior byte-for-byte compatible

## 2. Capability rollout

- [x] 2.1 Add optional suite and hybrid public-key request fields
- [x] 2.2 Write v2 only after explicit client opt-in and matching attested P-256 component
- [x] 2.3 Serve and validate both envelope versions without length-based downgrade ambiguity

## 3. Evidence

- [x] 3.1 Add deterministic cross-language golden vectors and negative algorithm-confusion cases
- [x] 3.2 Add focused normal/race tests and 2 KiB/25 ms/1 MiB reference budgets for slower NASes
- [ ] 3.3 Run strict OpenSpec validation and the canonical Core gate
