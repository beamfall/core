## 1. Store

- [x] 1.1 Append catalog migration 0158 with the `media_upload_grant` table.
- [x] 1.2 Mint, list, revoke and verify grants; hash the secret, compare in constant time.
- [x] 1.3 Stage and commit under a grant: own sessions only, prefix-bound, keep both, refuse
      Encrypted and Custodial Libraries.

## 2. Server

- [x] 2.1 Accept `X-Beamfall-Upload-Grant` on create, status, append and commit; refuse it elsewhere.
- [x] 2.2 Add the grant mint, list and revoke routes for Admin Sessions and classify them.
- [x] 2.3 Audit mint, revoke and each use.

## 3. Tests

- [x] 3.1 Store tests: prefix commits, keep both, other Library or prefix, revoked, expired,
      session mismatch, Custodial and Encrypted Libraries.
- [x] 3.2 HTTP tests: uploads past the admin window, refusals, non-admin mint, revoke, audit.

## 4. Follow-up

- [ ] 4.1 Console list and revoke UI.
- [ ] 4.2 iOS and Android importers request a grant and send the header.
