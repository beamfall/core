# Add trusted freshness receipts to backup restore

Ticket: CORE-231 (`queue:core:main`).

## Why

BBK1 authenticates an envelope's contents, recipient and immutable backup identity, but a valid
older envelope remains valid forever. An attacker who can replace bucket objects can therefore
replay an older v4 envelope under the same backup ID, or replace a post-upgrade v4 envelope with a
valid historical v1-v3 envelope. Ciphertext authentication and wall-clock timestamps cannot
distinguish those cases.

## What Changes

- Define a bounded, canonical freshness receipt that binds an authority, authority key epoch,
  backup ID, strictly positive generation, envelope SHA-256, and minimum accepted BBK1 version.
- Verify receipt proofs through a closed consumer-supplied trust policy and compare a candidate
  against a trusted monotonic high-water receipt without using clocks.
- Fail closed when trusted freshness state is missing, reject generation replay, same-generation
  equivocation, envelope substitution, authority/key-epoch rollback and BBK1 downgrade, and expose
  a separate explicit historical-recovery mode that never lowers the high-water mark.
- Define the trusted-state seam for an account service or an owner-controlled local store outside
  the replaceable backup/data set. Core does not pretend that a receipt stored beside ciphertext is
  a trusted freshness anchor.

## Non-goals and coordination dependencies

- This slice does not choose the account/cloud signing algorithm, operate authority keys, or add
  account code to AGPL Core. The verifier must bind an accepted key ID to the named authority and
  exact key epoch, including revocation and bounded rotation overlap.
- This slice does not implement an on-disk high-water store inside the Core data directory. Such a
  store would be rolled back by restore and would not protect a replacement install. Cloud/account
  and offline installer consumers must provide monotonic compare-and-advance storage outside the
  restore set and export/import recovery UX before default restore can enable the protocol.
- A fresh install cannot discover "latest" from an attacker-controlled bucket alone. It must import
  an independently trusted high-water receipt or explicitly enter historical/offline recovery.
- Receipt publication and envelope replacement need consumer-owned transactional ordering. A
  failed or concurrent publication must not advance the trusted generation to an unavailable
  object or publish an object without its committed high-water receipt.

