# Unlock a Profile from a TV remote with a pick-from-four grid

Ticket CORE-5104.

## Why

Typing an entry PIN on a TV keypad shows it to everyone watching the screen.

## What changes

- For each PIN character a TV offers four options mapped to up, down, left and right. Core derives them with a keyed HMAC over Profile, position and character, so they are the same on every TV and every time.
- Core adds the `profilePinGrid(profileID)` query. The chosen characters are verified by the existing entry-PIN path (`switchProfile`).
- Core limits wrong entries drawn entirely from the grid to 10 per 24 hours per Device, Profile and PIN, and 20 per 24 hours per Profile and PIN across Devices.

## Grid storage, backup and export

A grid narrows a six-character PIN to 4,096 candidates, which would make an offline search of the verifier trivial. It is kept in a `0600` file under `<data-dir>/pin-grid`, outside the database, and is not part of backups or exports. The HMAC secret is in the catalog and is backed up, so the grid rebuilt after a restore matches the old one. After a restore the TV uses normal entry until the next successful PIN check.

## Limits

- The grid protects against watching the screen, not against seeing the remote presses.
- The PIN length and each character's class and case are visible to a paired Device.
- One paired Device can spend only its own budget. Two can spend the cap and block grid-consistent entry to a Profile, the correct PIN included, for up to 24 hours; changing the PIN restarts both. The Device is the server-authenticated one, so headers and new sessions buy nothing, and the cap bounds newly enrolled Devices. Callers with no Device, such as integration sign-in, share one Device budget.
- The unchanged short backoff also applies: its per-Profile lane can delay another Device by up to 5 minutes. On its own it allowed more than 1,000 guesses a day, enough to exhaust 4,096 in about three days.
- Only Profile entry PINs made of ASCII letters and digits, 6 to 20 characters long, have a grid. The Restrictions PIN has none.
