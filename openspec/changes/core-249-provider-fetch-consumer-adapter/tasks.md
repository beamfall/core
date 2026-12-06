## 1. Adapter

- [x] 1.1 Specify the receipt-validating, secret-blind structural client seam
- [x] 1.2 Implement the adapter without importing an untagged SDK revision
- [x] 1.3 Keep production composition and provider activation absent

## 2. Evidence

- [x] 2.1 Exercise account, category, catalogue and XMLTV purposes over the real Core transport
- [x] 2.2 Exercise empty/stale/revoked authority, redirects, private peers, successful
  secret/origin reflection and leak resistance
- [x] 2.3 Exercise cancellation, response limits and receipt mismatches with no partial bytes

## 3. Verification and release

- [ ] 3.1 Run focused tests, race, vet, architecture checks and strict OpenSpec validation
- [ ] 3.2 Run the full Core gate when a build slot is available
- [ ] 3.3 Obtain independent security review before any production composition
- [ ] 3.4 After the SDK contract is reviewed and tagged, assert the adapter against that exact pin
