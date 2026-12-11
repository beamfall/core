## ADDED Requirements

### Requirement: Console Libraries sets each Library's scan timer

Console → Libraries SHALL show, on each folder Library's card, a switch bound to the enabled flag
of the Library's `scan:<libraryID>` Schedule and, while it is on, an interval picker that sets the
Schedule's trigger to every 1, 6, 12 or 24 hours. Each change SHALL be written through
`updateSchedule`. A refused write SHALL show an error on the card and leave the controls as they
were. A live-source Library SHALL show neither control.

#### Scenario: Turning the timer off

- **WHEN** a manager turns off "Scan on a timer" on a Library whose watcher is unavailable
- **THEN** `updateSchedule` is sent for `scan:<libraryID>` with enabled false
- **AND** the interval picker is hidden and the card reads "Rescan after adding files"

#### Scenario: Changing the interval

- **WHEN** a manager picks "Every 6 hours" for a Library whose timer runs every 12 hours
- **THEN** `updateSchedule` is sent for `scan:<libraryID>` with trigger every 6 hours
- **AND** the picker shows "Every 6 hours"

#### Scenario: A refused change

- **WHEN** the server refuses the switch change
- **THEN** the card shows "The scan timer was not saved. Try again." and the switch stays on

### Requirement: The Library card says how new files are picked up

The auto-scan line on a Library's card SHALL read "Picks up new files automatically" while the
watcher watches the Library, otherwise "Rescans every N hours" while its scan timer runs every N
hours (or "Rescans on a schedule" for another trigger), otherwise "Rescan after adding files".

#### Scenario: Timer without a watcher

- **WHEN** a Library's watcher is unavailable and its scan timer runs every 12 hours
- **THEN** the card reads "Rescans every 12 hours"
