# Count every offline finish and keep an unfinished offline rewatch

Ticket: CORE-5144 (`queue:core:main`). Changes the merge rules CORE-3182 added (ADR-0157 Amendment
B, section B7).

## Why

Replay counted a play only when a title went from unwatched to watched. A title finished, restarted
and finished again while offline therefore counted once, and a rewatch left unfinished offline lost
its position. The same viewing online counts twice and keeps the position.

## What Changes

- Each offline finish counts one play, in whatever order Devices deliver them.
- An offline finish the server already has is not counted again: a manual mark or an online finish by
  the same Device at or after the time it was played, the same instant resent by a Device that came back
  under another ID, or a finish by the same Device within a quarter of the title's length, which is one
  play that passed the watched threshold and then reached the end. An online finish is dated by when it
  was played, not by when its report arrived.
- An unfinished offline rewatch keeps the title watched and its plays, and stores where it stopped
  as the resume position when that is the latest position. The new position drops the import labels of
  the one it replaces.
- Scrobble services hear of each counted finish at the time it was played.

## Non-goals

- Online reports are unchanged. An unfinished online rewatch still makes the title unwatched, and
  an unfinished offline one still does not, so it does not return to Continue Watching.
- Plays an earlier replay did not count are not recovered.
- Clients send no ID that ties an online report to an offline event, so one play whose end follows the
  watched threshold after a longer pause still counts twice.

## Failure modes

A resent event is a duplicate in the ledger and changes nothing. The replayed play is logged as an
ordinary engagement event marked as a rewatch, so a projection rebuild gives the same row.

## Rollback

Revert the change. Play counts and positions already stored stay. A projection rebuild by the older
version would refuse a Profile whose log holds a rewatch event, and change nothing.
