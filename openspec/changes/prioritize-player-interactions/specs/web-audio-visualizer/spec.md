## ADDED Requirements

### Requirement: Player controls have priority during interaction
During active pointer, keyboard or scrolling interaction, the player SHALL defer new background visual frames when it can hold the limited picture safely. Audio and input handling SHALL remain active. The visual SHALL resume from the current audio after input quiets without treating time deliberately held as rendering cost.

#### Scenario: Scrubbing over a stable visual
- **WHEN** the listener drags a control during playback
- **THEN** the player holds the displayed visual while the control updates
- **AND** on release and a brief quiet interval it renders against the current audio using elapsed wall time for the limiter

#### Scenario: The slot changes during interaction
- **WHEN** the held picture no longer fits the measured slot or a safety transition is in progress
- **THEN** the existing geometry and flash-limiting rules continue to apply
