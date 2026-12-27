## ADDED Requirements

### Requirement: Album segments show relative track length

The web audio stage SHALL size individual queue segments in proportion to the known positive durations in playback order, subject to a minimum of 24 CSS pixels per button. Missing or invalid durations SHALL use the mean known length, or equal widths when no lengths are known. If the full set of buttons cannot fit, the stage SHALL keep the existing keyboard-accessible queue slider.

#### Scenario: Album with a short interlude

- **WHEN** a track twice as long as another and a short interlude appear together with room for individual buttons
- **THEN** the longer track draws twice as much bar as the shorter one when neither needs the minimum
- **AND** the interlude has a target at least 24 CSS pixels wide and can be selected by pointer or keyboard

#### Scenario: Missing lengths

- **WHEN** one track has no usable duration
- **THEN** it remains selectable and retains its place in the queue
- **AND** a queue with no usable durations keeps evenly spaced segments

#### Scenario: Not enough room for buttons

- **WHEN** the available space falls below 24 CSS pixels per track
- **THEN** the listener can still select each track with the queue slider

### Requirement: The Playlist shows track lengths

Each item in the audio Playlist SHALL display its known positive runtime beside its title. The times SHALL line up at the end of the rows, stay readable when a title is long and remain part of the same track control.

#### Scenario: Comparing track lengths

- **WHEN** the Playlist shows a current track of 203 seconds and a longer item of 3723 seconds
- **THEN** their rows show 3:23 and 1:02:03 respectively
- **AND** selecting the longer item's time selects that item

#### Scenario: Missing runtime

- **WHEN** a row has no usable duration
- **THEN** its title and selection remain available without an invented runtime
