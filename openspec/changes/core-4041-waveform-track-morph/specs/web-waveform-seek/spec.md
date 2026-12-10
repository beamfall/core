## ADDED Requirements

### Requirement: Waveform morphs between tracks

When the waveform seek bar's peaks change, the web player SHALL move each bar from the height it
shows to its new height over at most 600 ms, staggered from left to right, easing the played fill
over the same span. No bar SHALL be drawn below the placeholder height.

#### Scenario: Next song with peaks ready

- **WHEN** playback moves to a track whose peaks are cached
- **THEN** the bars morph from the previous track's peaks to the new ones, left to right

#### Scenario: Peaks still loading

- **WHEN** playback moves to a track whose peaks have not arrived
- **THEN** the bars settle to the flat placeholder and morph to the peaks once they arrive

#### Scenario: Skipping quickly

- **WHEN** the track changes again while a morph is running
- **THEN** the bars head for the newest peaks from the heights currently drawn, without a jump

#### Scenario: Reduced motion

- **WHEN** the user's system asks for reduced motion and the track changes
- **THEN** the bars show the new peaks immediately
