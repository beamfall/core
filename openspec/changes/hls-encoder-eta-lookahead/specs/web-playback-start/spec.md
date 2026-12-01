## ADDED Requirements

### Requirement: hls.js starts on a sustainable rung

The web player SHALL start hls.js on the highest advertised rendition within the bitrate the device
declared to the server (the remembered quality step), else on the lowest advertised rendition, and
SHALL seed hls.js's bandwidth estimate so that rung holds until real samples arrive. A stream whose
renditions name no bitrate SHALL keep hls.js's own start.

#### Scenario: No declared bitrate

- **WHEN** the viewer plays a transcode advertising 480p, 720p and 1080p rungs under Auto quality
- **THEN** hls.js starts on the 480p level

#### Scenario: Remembered quality step

- **WHEN** the remembered quality step declares 5 Mbit/s and the rungs are 1.5, 4 and 8 Mbit/s
- **THEN** hls.js starts on the 4 Mbit/s level

### Requirement: hls.js switches up only with sustained headroom

The web player SHALL configure hls.js with an up-switch factor below hls.js's default, because every
rung switch restarts the server's encoder and one fast segment from an encoder that is ahead is not
sustained headroom.

#### Scenario: Transcode stream

- **WHEN** the web player creates hls.js for a transcode stream
- **THEN** its up-switch factor is below hls.js's default of 0.7
