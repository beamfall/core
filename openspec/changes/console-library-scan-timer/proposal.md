# Console Libraries: a per-Library scan timer and interval

Tickets: CORE-1134 (`queue:core:main`)

## Why

Every folder Library has a scan Schedule, `scan:<libraryID>` (ADR-0032), that rescans it every
12 hours, and `updateSchedule` already lets a manager turn it off or change its trigger. The only
place to do that is the generic Schedules table in Manage → Operations, where an owner has to know
that `scan:<id>` belongs to a Library. On the Library itself, Console → Libraries shows only
whether the file watcher picks up new files, so a Library on a network share that the watcher
cannot follow reads "Rescan after adding files" even while its timer rescans it.

## What changes

- Each folder Library's card in Console → Libraries gains a "Scan on a timer" switch in its
  options, bound to the Library's `scan:<id>` Schedule through `updateSchedule`'s enabled flag.
- While the timer is on, a "How often" picker sets the trigger to every 1, 6, 12 or 24 hours
  (`kind: every`, `unit: hours`). A trigger set elsewhere that is every some other number of hours
  is offered as its own choice; any other trigger shows as a custom schedule and stays until a
  new interval is picked.
- The card's auto-scan line follows both: the watcher's "Picks up new files automatically" when it
  watches, otherwise "Rescans every N hours" while the timer is on, otherwise "Rescan after adding
  files".
- A refused write shows an error on the card and leaves the switch and interval as they were.
- Live-source Libraries have no folders and no scan Schedule, so they get neither control.
- No server, wire or migration change: the schedule query and mutation exist. The timer stays on by
  default, as ADR-0032 makes it the correctness backstop for mounts the watcher cannot follow.
