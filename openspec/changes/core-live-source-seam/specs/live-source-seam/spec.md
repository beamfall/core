## ADDED Requirements

### Requirement: Lineup normalization

Core SHALL normalize a plugin-supplied lineup before storing it: each Live Source key SHALL be a
non-empty printable token of at most 128 bytes, keys SHALL be unique, the lineup SHALL hold at
most 5000 Live Sources, each locator SHALL be at most 4096 bytes, text fields SHALL be trimmed, and the result SHALL be ordered by display
number in natural order and then by title. A lineup that breaks a key or size rule SHALL be
refused as a whole.

#### Scenario: Natural number order

- **WHEN** a provider supplies Live Sources numbered "10", "2.1" and "2"
- **THEN** the normalized lineup orders them "2", "2.1", "10"

#### Scenario: Duplicate key

- **WHEN** two Live Sources in one lineup share a key
- **THEN** normalization refuses the lineup and names the duplicate key

### Requirement: Schedule window bounds

Core SHALL normalize Schedule Slots against a window of at most 6 hours back plus 14 days ahead. Slots with an end at or
before their start, slots for a Live Source missing from the lineup, and slots wholly outside the
window SHALL be dropped, and slots crossing a window edge SHALL be clipped to it. Each Live Source
SHALL hold at most 2000 slots in a window.

#### Scenario: Unknown Live Source

- **WHEN** a slot names a Live Source that is not in the lineup
- **THEN** the slot is dropped and counted as dropped

#### Scenario: Slot crossing the window start

- **WHEN** a slot starts before the window and ends inside it
- **THEN** the slot is kept with its start moved to the window start

### Requirement: Schedule overlap repair

Within one Live Source, a slot that starts before the previous slot ends SHALL truncate the
previous slot, and a slot that shares a start with the previous slot SHALL be dropped.

#### Scenario: Overlapping airings

- **WHEN** a Live Source has a slot from 20:00 to 21:00 and another from 20:30 to 21:30
- **THEN** the first slot ends at 20:30 and the second is kept

### Requirement: Now and next

Core SHALL return, for a Live Source and an instant, the slot airing at that instant (start at or
before it, end after it) and the first slot starting after it.

#### Scenario: Gap in the guide

- **WHEN** no slot covers the instant and a slot starts later
- **THEN** now is empty and next is that later slot
