# web-audio-visualizer Specification

## Purpose
Show artwork by default and let the listener choose an Oscillux backdrop without interrupting playback.

## Requirements

### Requirement: The visual's image input is the playing track's artwork

The Web Viewer SHALL use only decoded, same-origin artwork for the current item as image input.
Cover Drift and Photo Veil SHALL wait for that artwork. An explicitly selected Drift SHALL use
a neutral tint until artwork is ready. Missing, cross-origin or failed artwork SHALL leave
playback and the listener's selection intact.

#### Scenario: Track with artwork

- **WHEN** motion is enabled and the current item's same-origin artwork decodes for a selected image effect
- **THEN** the visual is drawn with that artwork as its image input

#### Scenario: Next track

- **WHEN** playback advances to an item with different artwork
- **THEN** the previous image is no longer used for the new item, even while its artwork loads

#### Scenario: Optional tint

- **WHEN** Drift is selected with motion enabled and no usable artwork
- **THEN** Drift keeps drawing with a neutral tint

#### Scenario: Required artwork unavailable

- **WHEN** Cover Drift or Photo Veil lacks a decoded cover
- **THEN** the stage keeps the static backdrop until usable artwork becomes available

### Requirement: The visualizer blends between visuals with the Oscillux switch pass

When a running renderer switches between two drawable visuals, it SHALL blend the
outgoing visual into the incoming one through the switch pass vendored unchanged from the pinned
Oscillux release, with the progress timed by the Oscillux transition scheduler, instead of
replacing the visual in one frame. Core SHALL NOT supply its own transition shader. Under
`prefers-reduced-motion` the player SHALL omit the animated renderer and its transitions.

#### Scenario: Album change

- **WHEN** per-album selection changes the visual while the renderer is running
- **THEN** both visuals draw while the switch pass blends from the outgoing one to the incoming
  one, and the outgoing visual is dropped once the switch ends

#### Scenario: Same artwork

- **WHEN** a running visual remains drawable and selected across a track change
- **THEN** the visual keeps drawing with no switch

#### Scenario: Reduced motion

- **WHEN** the visual changes while the user prefers reduced motion
- **THEN** the stage stays static and no switch pass runs

#### Scenario: Change during a switch

- **WHEN** another visual is requested while a switch is running
- **THEN** it starts once the running switch ends

### Requirement: The visualizer scales render size and detail with the Oscillux quality governor

The Web Viewer visualizer SHALL drive its visual render size and detail reduction from the
Oscillux quality governor in the pinned wasm core, using the reference web host's quality ladder,
so that frame pacing holds on displays the GPU cannot fill at full size. Core SHALL NOT implement
its own quality heuristics. The present pass and the frame flash limiter SHALL keep running at
the full canvas size.

#### Scenario: Slow frames

- **WHEN** frame intervals stay above the governor's target
- **THEN** the governor demotes the level and the visual renders at the smaller scale with more
  detail reduction, while the canvas keeps its size

#### Scenario: Headroom returns

- **WHEN** frame intervals stay well under the target
- **THEN** the governor promotes the level back toward full size and full detail

#### Scenario: Switch running

- **WHEN** a switch between visuals is running
- **THEN** its frames are not fed to the governor and the level does not change until it ends

### Requirement: The viewer can switch the visualizer off

The web player SHALL offer Artwork, Ambient and Visualizer. Artwork SHALL be the default for absent or invalid choices and existing Off choices. It SHALL show the artwork stage without mounting Oscillux or analysing audio for it. Ambient SHALL use only Cover Drift. Visualizer SHALL offer Waveform, Ribbons, Filament, Drift, Spectrum, Seismograph and Photo Veil. The browser SHALL retain compatible choices. Automatic picks SHALL exclude every image input, including Drift's optional tint.

#### Scenario: Off chosen

- **WHEN** Artwork is selected
- **THEN** the artwork backdrop replaces the visual

#### Scenario: Off kept

- **WHEN** a browser with Off saved reloads
- **THEN** Artwork remains selected

#### Scenario: First play

- **WHEN** a listener plays audio without a stored choice
- **THEN** Artwork is selected without a visualizer canvas

#### Scenario: Ambient

- **WHEN** a listener chooses Ambient with available artwork and motion enabled
- **THEN** Cover Drift stays selected across tracks without rotation

#### Scenario: Motion or artwork unavailable

- **WHEN** reduced motion or the OLED override is active, or Cover Drift or Photo Veil lacks usable artwork
- **THEN** the stage omits the animated visual without discarding the preference

### Requirement: The viewer can step to the next or previous visual

The player SHALL step through the curated Visualizer list with wrapping and pin the result,
regardless of artwork availability. Under reduced motion it SHALL select only calm visuals
and keep the stage static. From Artwork or Ambient, either direction SHALL restore the last
pinned visual or the last effect from automatic selection, falling back to Waveform if the
selection is unknown or ineligible for the motion preference.

#### Scenario: Next visual

- **WHEN** stepping forward from Waveform
- **THEN** Ribbons is pinned

#### Scenario: Previous visual

- **WHEN** stepping back from Waveform
- **THEN** Photo Veil is pinned

#### Scenario: Reduced motion

- **WHEN** stepping forward from Drift under reduced motion
- **THEN** the selection skips Spectrum and pins Seismograph while the stage stays static

#### Scenario: Turning the visualizer back on

- **WHEN** stepping from Artwork with no previous Visualizer selection
- **THEN** Waveform is selected

#### Scenario: Wrap

- **WHEN** the user steps forward from Photo Veil
- **THEN** Waveform is pinned

### Requirement: The audio transport carries a visualizer control and shortcuts

The audio transport SHALL offer a mode chooser on capable browsers and previous and next controls in Visualizer. V and Shift+V SHALL continue to step outside fields and controls.

#### Scenario: Control on an audio item

- **WHEN** an audio item plays on a capable browser
- **THEN** the mode chooser is available

#### Scenario: Shortcut

- **WHEN** V is pressed in Visualizer outside fields and controls
- **THEN** the next visual is selected

#### Scenario: Typing

- **WHEN** v is typed in a field
- **THEN** the choice is unchanged

#### Scenario: Changing modes

- **WHEN** the listener selects Artwork while a visual plays
- **THEN** the effect stops without interrupting playback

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
