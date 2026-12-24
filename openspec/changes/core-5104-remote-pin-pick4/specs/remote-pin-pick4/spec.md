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

### Requirement: Grid guesses are budgeted

The server SHALL count wrong entry PINs whose every character is offered by the grid, across all Devices. A success SHALL NOT reset the count. At 10 within 24 hours it SHALL refuse grid-consistent entries as throttled and withhold the grid. A changed PIN SHALL start a new count.

#### Scenario: The budget is spent

- **WHEN** 10 grid-consistent wrong entries were made in the last 24 hours
- **THEN** the next one is refused as throttled before it is checked
