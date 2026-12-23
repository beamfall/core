# Turn watch history off for one Library

Ticket: CORE-5034, `queue:core:main`.

## Why

Every play is recorded for every Library. An owner who wants history for some Libraries but not for
others, such as personal recordings, has no way to say so short of deleting history afterwards.

## What Changes

- Each Library has a `watchHistory` setting, on by default and on for every existing Library.
- Console › Libraries shows it as a switch beside Show on Home. The admin mutation
  `setLibraryWatchHistory` writes it and records it in Activity.
- While it is off, plays from that Library leave nothing behind: no history entry, resume position,
  automatic watched mark, play count or scrobble. This holds for online reports, offline replay and
  plays on a shared Player. The play queue is not history: it keeps its current entry until it is
  cleared.
- History already kept is not deleted, and a person can still mark an item watched, rate it or
  favorite it. Live sessions still show what is playing now.

## Impact

One defaulted catalog column (migration 0198), an additive wire field and mutation, five languages.
Because no position is stored, an item in such a Library starts from the beginning, or from the
position kept before the setting was turned off.
