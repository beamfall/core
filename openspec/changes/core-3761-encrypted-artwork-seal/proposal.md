# Seal encrypted Library artwork at the encrypt transition

Ticket: CORE-3761 (`queue:core:main`)

## Why

Encrypting a Library left its active artwork (slot originals and resized buckets) and kept upload
originals as plaintext under `artwork/<mediaID>/` until a later derivative pass. Anyone with disk
access could read artwork that belongs to an encrypted Library.

## What Changes

- The first keyed unseal of an encrypted Library (provisioning), and every later unseal, seals each
  active slot original and kept upload original in place under the Library key, as class
  `generated-asset`, before derivative reconciliation runs. Each seal is an atomic same-directory
  replace, and members that already carry a sealed header are skipped, so an interrupted pass
  resumes safely on the next unseal.
- The plaintext purge keeps sealed originals and removes every remaining plaintext file: buckets,
  temporaries and unsealed leftovers.
- Encrypted artwork reads serve the sealed original for every requested size.
- A Library key rotation rewraps sealed artwork for Media with live files.

## Non-goals

- Closing the window between the backing flip and provisioning, when no key exists yet.
- Changing rollback: a rollback is only possible before provisioning, while artwork is still
  plaintext, and it keeps that artwork.
