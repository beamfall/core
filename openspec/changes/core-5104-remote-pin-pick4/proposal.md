# Unlock a Profile from a TV remote with a pick-from-four grid

Ticket CORE-5104.

## Why

Typing an entry PIN on a TV keypad shows it to everyone watching the screen.

## What changes

- For each PIN character a TV offers four options mapped to up, down, left and right. Core derives them with a keyed HMAC over Profile, position and character, so they are the same on every TV and every time.
- Core adds the `profilePinGrid(profileID)` query. The chosen characters are verified by the existing entry-PIN path (`switchProfile`).
- Core limits wrong entries drawn entirely from the grid to 10 per 24 hours per Profile and PIN.

## Grid storage, backup and export

A grid narrows a six-character PIN to 4,096 candidates, which would make an offline search of the verifier trivial. It is kept in a `0600` file under `<data-dir>/pin-grid`, outside the database, and is not part of backups or exports. The HMAC secret is in the catalog and is backed up, so the grid rebuilt after a restore matches the old one. After a restore the TV uses normal entry until the next successful PIN check.

## Limits

- The grid protects against watching the screen, not against seeing the remote presses.
- The PIN length and each character's class and case are visible to a paired Device.
- A paired Device can spend the guess budget and block entry to a Profile for up to 24 hours. Changing the PIN restarts the budget. The unchanged per-Device and per-Profile throttle alone allowed more than 1,000 guesses a day, enough to exhaust 4,096 in about three days.
- Only Profile entry PINs made of ASCII letters and digits, 6 to 20 characters long, have a grid. The Restrictions PIN has none.
