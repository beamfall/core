# Match the web sleep fade to the shared design

Ticket: CORE-3648 (`queue:core:main`). Design: `core-private/docs/design/audiobooks.md` §9, decision 5.

## Why

The web fade introduced in CORE-3358 uses 45 seconds. The shared design sets a 10-second fade.

## What changes

- Cap the equal-power web fade at 10 seconds. Keep the quarter-duration rule for shorter timers,
  so the fade consumes only the final quarter when the timer starts with less than 40 seconds left.
- Verify with fake timers that volume stays at the listener's level through the 10-second boundary,
  drops during the fade, and is restored when playback pauses at expiry.
- Apple timer work is covered by CORE-3359. Rolling back this change restores the previous web cap.
