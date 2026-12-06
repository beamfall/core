## 1. Capability contract

- [x] 1.1 Add opaque capability issuance, lookup, expiry, revocation and binding validation
- [x] 1.2 Add closed purpose schemas, strict parameter validation and secret-epoch checks
- [x] 1.3 Add per-purpose plus service/owner/origin admission and secret-keyed redacted receipts
- [x] 1.4 Bound secret resolution and transport with one caller/capability/deadline context

## 2. Hardened transport

- [x] 2.1 Add internal structured request assembly without relaxing public URL validation
- [x] 2.2 Pin exact origin, disable redirects/proxies and retain DNS-rebinding defence
- [x] 2.3 Enforce status, content type/encoding, byte, timeout and cancellation limits

## 3. Evidence

- [x] 3.1 Add real-Core synthetic endpoint tests for allowed purposes
- [x] 3.2 Add hostile redirect, peer, raw-URL, leak, cancellation, concurrency and limit tests
- [ ] 3.3 Run focused, race, vet, strict OpenSpec and full gate validation

## 4. Completion

- [ ] 4.1 Obtain independent security review before consumer activation
- [ ] 4.2 After landing, archive `structured-provider-fetch` and commit the archive
