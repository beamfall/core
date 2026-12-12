## ADDED Requirements

### Requirement: A playback session has independent picture and sound layers

The core layered playback model SHALL keep, per layer, its own queue, current entry, position,
pause, volume, mute and repeat mode. Starting one layer SHALL NOT stop or move the other layer, and
SHALL give the started layer focus. Next and previous SHALL act only on the layer they name.

#### Scenario: A picture queue over a sound queue

- **WHEN** the sound layer is heard and the picture layer is started
- **THEN** the sound layer keeps its entry and position and stays heard
- **AND** the picture layer plays muted and takes focus

#### Scenario: Separate next controls

- **WHEN** next is applied to the picture layer and then to the sound layer
- **THEN** each layer moves one entry and the other layer's entry is unchanged

### Requirement: Ending either layer leaves the other playing

When a layer passes its last entry without repeat all, the model SHALL idle that layer and leave
the other layer's entry, position and pause unchanged, give it focus, and unmute it when the ended
layer was the heard one. With no picture entry and the sound layer playing, the picture surface
SHALL render the Visual.

#### Scenario: The picture queue ends

- **WHEN** the last picture entry ends while the sound layer plays
- **THEN** the sound layer keeps playing and is heard
- **AND** the picture surface renders the Visual

#### Scenario: The sound queue ends

- **WHEN** the last sound entry ends while a muted picture layer plays
- **THEN** the picture layer keeps playing and is heard

### Requirement: Per-layer mute and swap

Each layer SHALL be mutable on its own; unmuting both SHALL mix them. Swap SHALL mute the heard
layer and unmute the other, and SHALL need both layers playing.

#### Scenario: One-tap swap

- **WHEN** the sound layer is heard over a muted picture layer and the person swaps
- **THEN** the picture layer is heard and the sound layer is muted

### Requirement: Existing session-control verbs map onto the layers

Until a layered wire exists, the model SHALL apply `pause`, `resume`, `stop`, `mute` and `unmute`
to the whole session, and `skip-media`, `seek` and `set-volume` to the focused layer, after the
existing session-control argument validation. Session mute SHALL keep each layer's own mute so
unmute restores the mix.

#### Scenario: Remote next on a two-layer session

- **WHEN** a remote sends `skip-media` with no direction while the picture layer has focus
- **THEN** only the picture layer moves to its next entry
