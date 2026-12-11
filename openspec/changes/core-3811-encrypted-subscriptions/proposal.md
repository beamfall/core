# Encrypted Library Subscriptions and feed downloads on the Library's plane

Ticket: CORE-3811 (`queue:core:main`).
Design: `ADR-0045` (dual catalog planes), follows `CORE-0706` (private ingest plane).

## Why

An Encrypted Library could not hold Subscriptions: `CORE-0706` refused them because their feed
URL, title, entry GUIDs and poll state would otherwise land in the shared `catalog.db`, and their
downloads would be plaintext files on disk.

## What Changes

- `encrypted_library` migration `0032_subscription_plane.sql` adds the plane's Subscription
  indexes, a `subscription_poll_state` table and a cascade trigger that removes every entry,
  receipt, collision, item-state import and poll state row of a removed Subscription.
- Subscription, back-catalogue, download policy, poll state, health, receipt and retention reads
  and writes route to the owning Library's plane. A sealed plane refuses them; a Subscription an
  Encrypted Library left in `catalog.db` reads as not found.
- An Encrypted Library Subscription's downloads go to a store-managed folder named by an opaque
  owner ID. The enclosure is streamed through the Library's object cipher twice (a staging object
  to learn its fingerprint, then the final object bound to it), so no plaintext is written.
- Retention runs on each unsealed plane. Encrypted Media has no recoverable trash, so a retired
  download's file row is marked missing and its ciphertext object deleted.
- The poller downloads encrypted entries through an enclosure cipher the app wires from libencrypt.

## Not in scope

- Container and document publishing, follow routing, new-episode notifications and item-state
  imports stay off for encrypted Subscriptions.
- Migrating a Subscription that was created before its Library was encrypted.

## Impact

- No wire contract change. `internal/store`, `internal/ingest`, `internal/app`.
