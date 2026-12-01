# Unlock an encrypted Library with a PIN

Ticket: CORE-3837

## Why

The owner asked for a quicker way to unlock an encrypted Library than typing the passphrase. ADR-0045
§2.4 says nothing on disk may be enough to unwrap a passphrase-mode Library's data key, so a PIN
cannot be a second persisted wrap of the key: six digits are too few to resist an offline attack on
a stolen disk.

## What Changes

- A PIN of 6 to 12 digits can be enrolled while the Library is unlocked. The stored enrollment holds
  the Argon2id-stretched PIN wrapped under a key derived from the data key, so it is useless without
  the data key. No database migration; the record lives in the libencrypt secret store.
- The PIN arm itself is memory-only: the data key wrapped under a key derived from the stretched PIN
  and a per-process secret. A restart drops the arm; the next passphrase, Recovery Key or KEK unlock
  re-arms it.
- Five consecutive wrong or malformed PINs erase the arm and the enrollment, with doubling back-off
  from one second between attempts. A passphrase change or Erase removes the PIN.
- GraphQL mutations `enrollLibraryPin`, `unlockLibraryWithPin` and `removeLibraryPin`, gated like
  `unsealEncryptedLibrary`, and `pinEnrolled`, `pinArmed`, `pinAttemptsRemaining` on the status.
- A lock card on the Console Libraries page unlocks with the PIN or passphrase and manages the PIN.
