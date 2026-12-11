# Unlock an encrypted Library with a PIN

Ticket: CORE-3837

## Why

The owner asked for a quicker way to unlock an encrypted Library than typing the passphrase. ADR-0045
§2.4 says nothing on disk may be enough to unwrap a passphrase-mode Library's data key, so a PIN
cannot be a second persisted wrap of the key: six digits are too few to resist an offline attack on
a stolen disk.

## What Changes

- A PIN of 6 to 12 digits can be enrolled only on an unlocked passphrase-mode Library, and only
  with the passphrase or Recovery Key presented again and checked by unwrapping the key bundle: an
  admin session on an unlocked Library is not enough. Auto (KEK) mode is refused, because a disk that
  holds the KEK would let an attacker test PINs offline against the stored record. The stored
  enrollment holds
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
  Setting or changing the PIN asks for the current passphrase; PIN fields opt out of password
  managers.
- The argon2id parameters read back from a stored enrollment are bounded (at most 10 passes, 1 GiB,
  16 threads, a 32-byte key); a record outside the bounds is treated as corrupt and cleared.

## Accepted risk

While a PIN is armed, the in-memory arm is only PIN-strength against a capture of the server
process's memory (a core dump or an attached debugger), since the process secret sits next to the
data key wrapped under it. An unlocked Library already has its data key in that memory, so this adds
exposure only while the Library is locked with a PIN armed. ADR-0045 §2.4 still holds for the disk.
