# web-listening-controls Specification

## Purpose
Defines how the web client's listening controls, such as the sleep timer, end playback gently and give way to the listener.

## Requirements

### Requirement: Sleep timer fades gradually

The web sleep timer SHALL fade the volume out with an equal-power curve over its final 10 seconds,
or over a quarter of a timer set with less than 40 seconds left, then pause and restore the
listener's volume. The fade SHALL NOT be shown or saved as the listener's volume.

#### Scenario: Minutes timer

- **WHEN** a 15-minute timer counts down to its final 10 seconds
- **THEN** the volume stays at the listener's level until the fade starts at 10 seconds remaining,
  is about 71% of that level with 5 seconds remaining, and returns to the listener's level when
  playback pauses at expiry

### Requirement: Sleep fade yields to the listener

Cancelling or extending the sleep timer during its fade SHALL restore the volume at once. A volume
the listener sets, a pause, a play or a skip during the fade SHALL end that fade without changing
the listener's level, and the time left SHALL fade afresh from that level.

#### Scenario: Timer cancelled mid-fade

- **WHEN** the listener turns the timer off during the fade
- **THEN** the volume returns to the listener's level at once and playback continues

#### Scenario: Listener sets the volume mid-fade

- **WHEN** the listener sets the volume to 50% with 5 seconds left
- **THEN** the volume stays at 50%, fades from there over the remaining 5 seconds, and is 50%
  again after the pause

### Requirement: Per-Media speed for resumable audio

Every client SHALL resolve an item's playback speed from the Profile client pref
`playback.speed.media.<Media ID>` first, then the container override, then
`playback.speed-default`, then 1.0×. The web audio stage SHALL store a speed chosen on resumable
audio under the item's Media key while the container override is off, and SHALL leave the Profile
default unchanged.

#### Scenario: Speed for one book roams

- **WHEN** the listener sets 1.75× on a book on the web
- **THEN** that book starts at 1.75× on any client of the Profile that reads the Media key

#### Scenario: Other books keep the default

- **WHEN** one book has its own speed and another has none
- **THEN** the other book plays at the container override or the Profile default

#### Scenario: Container override on

- **WHEN** the listener turns on "Use for <container>" for a book with its own speed
- **THEN** the speed moves to the container key and the book's Media key is cleared
