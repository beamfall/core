## 1. Plane storage

- [x] 1.1 Add `encrypted_library` `0032_subscription_plane.sql` (indexes, `subscription_poll_state`, cascade trigger) and bump the plane schema freeze
- [x] 1.2 Route Subscription, back-catalogue, policy, poll state, health and receipt reads and writes to the owning plane; refuse sealed planes; read legacy catalog rows as not found

## 2. Downloads and retention

- [x] 2.1 Add `StoreEncryptedSubscriptionEnclosure` (two-pass ciphertext, no plaintext at rest) and wire the poller's enclosure cipher from libencrypt in `internal/app`
- [x] 2.2 Apply retention on each unsealed plane by retiring the download's file row and ciphertext object

## 3. Tests

- [x] 3.1 Store: subscribe, poll, download, retention, unsubscribe cascade, sealed refusal, legacy rows
- [x] 3.2 Ingest: encrypted poll downloads ciphertext once; legacy rows refused before fetch
- [x] 3.3 Graph: subscribe, list, unsubscribe and sealed refusal through the API
