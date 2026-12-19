## ADDED Requirements

### Requirement: The web Play Queue explores eligible related audio during listening

The Play Queue panel SHALL allow the listener to explore credit-based related audio for the
currently playing item without mutating the queue while browsing. Discovery SHALL include only
eligible audio Media (unlocked, class `audio`, not `playsAlone`, excluding the currently playing
item) and SHALL discard results immediately when the active Profile or Reveal identity changes.

#### Scenario: Browsing related audio makes no queue edits

- **WHEN** the listener opens the Play Queue and switches to the Related tab for the current item
- **THEN** the panel reads credit-based related audio for that item and filters out locked,
  non-audio, plays-alone and current items
- **AND** zero queue mutations are sent

#### Scenario: Identity changes while viewing related audio

- **WHEN** the listener switches Profiles or relocks while the Related tab is open
- **THEN** discovered titles from the retired identity disappear immediately

### Requirement: Related audio selections explicitly append through the existing queue

Selecting an eligible related audio item in the Play Queue SHALL explicitly append it through the
existing queue edit path while preserving ongoing playback and open lyrics.

#### Scenario: Appending a related track during playback

- **WHEN** the listener clicks Add to queue on an eligible related audio item while a track is
  playing
- **THEN** the item is appended to the queue through the existing queue mutation path
- **AND** current playback and any open lyrics panel continue uninterrupted
