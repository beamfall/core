# Remove plaintext Entity artwork of a Sealed Library at startup

Ticket: CORE-3799 (`queue:core:main`), follow-up from the CORE-3788 security review.

## Why

CORE-3788 purges the shared-plane artwork of Entities exclusive to an Encrypted Library at the
backing flip, at startup and at unseal. It finds those Entities in the shared catalog and in the
open Encrypted Library planes. A passphrase-mode Library that was encrypted, given plane Entities
and sealed before CORE-3788 has Entities in neither while it is Sealed, so their plaintext artwork
stays on disk until the operator unseals it.

## What Changes

- At boot, before the boot unseal and before any worker starts, the server removes every Entity
  artwork directory named for no Entity of the shared catalog or an open Encrypted Library plane.
- The decision is an orphan sweep rather than recording exclusive Entity ids in the catalog at
  encrypt time: a Library sealed before this change has no recorded ids, and its plane Entity ids
  are unreadable without the key, so only the sweep reaches it without unsealing.
- Safety: every Entity lives in the shared catalog or a plane, and a plane refuses relations into
  another Library. A directory the sweep removes therefore belongs to a plane-only Entity, which
  the unseal reconcile already treats as exclusive and purges, or to no Entity at all. Entities of
  plaintext Libraries, and Entities shared with them, are in the shared catalog and keep their
  artwork. Entity artwork regenerates from providers, library files and Media posters, so a wrong
  removal costs a re-fetch; a missed one leaves plaintext at rest.

## Non-goals

- No schema change and no change to the flip or unseal reconcile.
