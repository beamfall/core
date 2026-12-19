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

#### Scenario: Moving the pointer away from a visual switch
- **WHEN** the listener selects another visual and keeps moving the pointer
- **THEN** the player continues the requested change during the gesture, deferring alternate draws at 60 Hz to leave time for controls
- **AND** a stable picture can again be held after the change finishes

### Requirement: Visual switches fit the device's frame budget
The player SHALL predict each switch's GPU cost from per-visual, blend and fixed-pass times it measures on the device with fences it polls without waiting. A switch whose prediction exceeds a 60 Hz frame SHALL render both visuals and the blend at a lower render scale that fits, never below half, for that switch only. Detail, trails, audio response and the passes at the canvas size SHALL be unchanged.

#### Scenario: A switch between light visuals
- **WHEN** the listener changes between two visuals whose predicted switch fits the frame budget
- **THEN** the switch renders both visuals at the current render size, as before

#### Scenario: A switch between heavy visuals at 4K
- **WHEN** the listener changes between two visuals whose predicted switch exceeds the frame budget
- **THEN** both visuals and the blend render at a lower render scale for the 1.2 s switch, no lower than half
- **AND** detail, the presentation passes and the flash limiter are unchanged
- **AND** after the switch the incoming visual renders at the current render size from its last frame

#### Scenario: A later switch over budget
- **WHEN** an earlier switch at the same render size left lower-scale targets and a later switch over budget fits them
- **THEN** the later switch renders into those targets rather than allocating new ones as it starts
- **AND** it allocates only when it needs fewer pixels than those targets hold

#### Scenario: Timing a frame
- **WHEN** the player measures a frame's GPU time
- **THEN** it times the frame from when its first pass is flushed to the GPU, or from the end of the frame the GPU was still drawing, to the end of its own passes
- **AND** discards a time it saw only after a late poll, or that it cannot tell from the frame before

#### Scenario: A visual not yet measured
- **WHEN** either visual of a switch has not been measured on this device, including after a rapid change
- **THEN** the player assumes it costs as much as the costliest visual it has measured, and renders at the current render size only when nothing has been measured
- **AND** learns its cost from its own frames
- **AND** once the incoming visual's own frames are measured, the switch frames it recorded tell the passes at the canvas size apart from the visuals as one measurement

#### Scenario: Telling the blend apart from the passes at the canvas size
- **WHEN** the player has measured switches at two or more render scales
- **THEN** it fits the passes at the canvas size and the blend, which renders at the switch's scale, as separate costs from those switches
- **AND** it predicts a switch at any scale with the blend's cost at that scale

#### Scenario: Switches measured at one render scale only
- **WHEN** every switch the player has measured ran at the same render scale, so the blend and the passes at the canvas size cannot be told apart
- **THEN** it predicts a switch at another scale with whichever share between them costs more at that scale, so the prediction never errs low

#### Scenario: A light visual against the passes at the canvas size
- **WHEN** the estimate of the passes at the canvas size leaves a visual's measured frame little or nothing of its own
- **THEN** the player counts at least a quarter of that frame as the visual's own cost, so no visual is predicted free
