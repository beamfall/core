## 1. Core

- [x] 1.1 `libencrypt` PIN enrollment, memory-only arm, attempt limit and back-off
- [x] 1.2 Re-arm on unlock; clear on rewrap and Erase
- [x] 1.3 GraphQL mutations and status fields with audit events and error codes
- [x] 1.4 Regenerate wire goldens and management manifest (wire version not published)

## 2. Web

- [x] 2.1 Lock card on Console Libraries: PIN or passphrase unlock, set, change and remove PIN
- [x] 2.2 Strings in en, fr, de, es and pt

## 3. Tests

- [x] 3.1 Enroll needs an unlocked Library; correct PIN unlocks; wrong PIN counts down and wipes
- [x] 3.2 Passphrase change invalidates the PIN; hidden and other-profile Libraries refused
