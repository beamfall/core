## ADDED Requirements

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
