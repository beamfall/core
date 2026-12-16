## MODIFIED Requirements

### Requirement: The viewer can switch the visualizer off

The web player SHALL offer Artwork, Ambient and Visualizer. Artwork SHALL be the default for absent or invalid choices and existing Off choices. It SHALL show the artwork stage without mounting Oscillux or analysing audio for it. Ambient SHALL use only Cover Drift. Visualizer SHALL offer Waveform, Ribbons, Filament, Drift, Spectrum, Seismograph and Photo Veil. The browser SHALL retain compatible choices. Automatic picks SHALL exclude image-dependent effects.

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

- **WHEN** reduced motion or the OLED override is active, or an image effect lacks artwork
- **THEN** the stage omits the animated visual without discarding the preference

### Requirement: The viewer can step to the next or previous visual

The player SHALL step through the curated Visualizer list with wrapping and pin the result. From Artwork or Ambient a step SHALL enter Visualizer at the last eligible selection or Waveform.

#### Scenario: Next visual

- **WHEN** stepping forward from Waveform
- **THEN** Ribbons is pinned

#### Scenario: Previous visual

- **WHEN** stepping back from Waveform
- **THEN** Photo Veil is pinned

#### Scenario: Reduced motion

- **WHEN** reduced motion is enabled
- **THEN** the stage stays static

#### Scenario: Turning the visualizer back on

- **WHEN** stepping from Artwork for the first time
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

- **WHEN** V is pressed outside controls
- **THEN** the next visual is selected

#### Scenario: Typing

- **WHEN** v is typed in a field
- **THEN** the choice is unchanged

#### Scenario: Changing modes

- **WHEN** the listener selects Artwork while a visual plays
- **THEN** the effect stops without interrupting playback
