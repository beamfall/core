## ADDED Requirements

### Requirement: The grid is stable and has no oracle

The server SHALL derive four options per PIN position, one of them correct, with a keyed HMAC over Profile, position and character. Decoys SHALL share the correct character's class and case. A position SHALL NOT depend on any other position.

#### Scenario: The same PIN is set again

- **WHEN** a Profile's PIN is changed and then set back
- **THEN** the grid equals the original grid

### Requirement: The grid follows the PIN

The server SHALL store a grid when an entry PIN is set, and SHALL backfill a missing grid on the next successful verification. It SHALL NOT serve a grid made for another verifier.

#### Scenario: A PIN that predates grids

- **WHEN** the person enters that PIN correctly
- **THEN** later reads return its grid

### Requirement: Only a Device that can switch Profiles reads the grid

`profilePinGrid` SHALL answer only enrolled, unbound, non-fixed Device sessions, and SHALL return null when no grid is available. The server SHALL NOT log the grid or the PIN.

#### Scenario: A bound player display asks

- **WHEN** a player-bound session reads `profilePinGrid`
- **THEN** the server refuses it

### Requirement: Grid guesses are budgeted per Device and capped per Profile

The server SHALL count wrong entry PINs whose every character is offered by the grid, against the authenticated Device, Profile and verifier. At 10 for a Device, or 20 across Devices, within 24 hours it SHALL refuse grid-consistent entries as throttled and withhold the grid.

Callers with no Device share one budget. A success does not reset a count; a changed PIN does. `switchProfile` answers `profile PIN guess limit throttled`.

#### Scenario: One Device spends its budget

- **WHEN** one TV made 10 grid-consistent wrong entries in the last 24 hours
- **THEN** that TV is refused and another TV still gets the grid and enters the correct PIN

#### Scenario: Devices are rotated

- **WHEN** 20 grid-consistent wrong entries were made across Devices in the last 24 hours
- **THEN** a further Device, a new session or a Device-less caller is refused too

### Requirement: Reveal guesses from the grid spend the same budgets

A Profile may use one PIN for entry and Reveal. A reveal PIN guess the grid offers therefore SHALL spend the same budgets, reserved before the check. Once they are spent, the server SHALL refuse such a guess with the ordinary reveal throttle, right or wrong. A Profile without a grid is unaffected.

#### Scenario: The grid is tried against Reveal

- **WHEN** a Device made 10 grid-consistent wrong Reveal guesses in the last 24 hours
- **THEN** a further grid-consistent guess is throttled, whether or not the entry and reveal PINs match
