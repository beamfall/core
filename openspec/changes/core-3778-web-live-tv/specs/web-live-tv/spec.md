## ADDED Requirements

### Requirement: Live library lineup

The web viewer SHALL show a Live TV area, not the poster grid, for a library whose bound plugin
declares the `live-source` capability, listing each channel with its number, mark, current
programme with progress and minutes left, and the next programme.

#### Scenario: Live library opens the lineup

- **WHEN** the viewer opens a library bound to a plugin with the `live-source` capability
- **THEN** it shows the "On now" lineup with now and next for each channel
- **AND** locked channels are shown but cannot be opened

### Requirement: Bounded time-grid guide

The guide SHALL request one bounded schedule window at a time, page earlier and later by a fixed
step, mark the current time, and let pointer and keyboard users move between slots and open a
slot detail.

#### Scenario: Guide reads a bounded window

- **WHEN** the viewer switches to the Guide view
- **THEN** it requests the schedule with explicit `from` and `to` bounds and a limit

#### Scenario: Keyboard navigation

- **WHEN** a slot has focus and the user presses an arrow, Home or End key
- **THEN** focus moves to the adjacent, first or last slot without leaving the grid

### Requirement: Withheld slots stay generic

A slot the server withholds SHALL render with a generic label and SHALL NOT show its title,
summary or artwork in the grid, the lineup or the detail panel.

#### Scenario: Withheld slot detail

- **WHEN** the user opens a withheld slot
- **THEN** the detail shows the generic label and time only

### Requirement: Live player

Opening an unlocked channel, or an airing slot, SHALL open a full-screen live player that tunes
through a single client seam, releases the tune on exit, shows no seek bar, and offers a
"Go to live" control when playback is behind the live edge.

#### Scenario: Tune failure

- **WHEN** tuning fails because the channel is locked or gone
- **THEN** the player shows a calm alert without a retry
- **AND** a busy or unavailable failure offers "Try again"

#### Scenario: Behind live

- **WHEN** playback falls behind the live edge
- **THEN** the Live badge is replaced by "Go to live", which returns to the edge
