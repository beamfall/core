## MODIFIED Requirements

### Requirement: The viewer can switch the visualizer off

The web player SHALL offer Artwork, Ambient and Visualizer. Artwork SHALL be the default for absent or invalid choices and existing Off choices. It SHALL show the artwork stage without mounting Oscillux or analysing audio for it. Ambient SHALL use only Cover Drift. Visualizer SHALL offer only the curated visuals. The browser SHALL retain compatible choices. Automatic picks SHALL exclude every image input, including Drift's optional tint.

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

#### Scenario: Curated visuals

- **WHEN** a listener opens the Visualizer choices
- **THEN** in the Christmas season they are Waveform, Ribbons, Filament, Drift, Spectrum, Seismograph, Fireplace, Festive Fireplace and Photo Veil, in that order

#### Scenario: Festive Fireplace out of season

- **WHEN** the viewer's local date is outside December 1 to January 6 inclusive
- **THEN** Festive Fireplace is absent from the choices, stepping, rotation and per-album picks, and Fireplace remains

#### Scenario: Festive Fireplace saved when the season ends

- **WHEN** Festive Fireplace is the saved choice and the season is over
- **THEN** Fireplace is used in its place, and the saved choice applies again next season unless the listener picks another

#### Scenario: Season changes on an open page

- **WHEN** the season ends while Festive Fireplace is playing as the chosen or per-album visual
- **THEN** the player moves to Fireplace within about a minute without another action, the choices update, and the saved choice is kept; a rotation moves on at its next turn

#### Scenario: Fireplace chosen

- **WHEN** Fireplace, or Festive Fireplace in season, is selected with motion enabled
- **THEN** that visual draws without needing artwork, and the choice survives a reload

#### Scenario: Fireplace under reduced motion

- **WHEN** Fireplace or Festive Fireplace is selected and the user prefers reduced motion
- **THEN** the stage stays static and the choice is kept
