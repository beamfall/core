# listening-playback Specification

## Purpose

Defines listening controls for spoken-word playback: separate forward and back skip intervals, and a short automatic rewind when playback resumes after a pause so the listener regains context.

## Requirements

### Requirement: Directional playback skips

The player SHALL resolve each skip direction independently from the profile preference, falling back to the legacy symmetric preference while that direction is unset. A direction explicitly reset to its media default SHALL ignore the legacy profile value. The existing collection override SHALL retain priority. Spoken-word playback SHALL default to 15 seconds back and 30 seconds forward. Other playback SHALL default to 10 seconds in each direction.

#### Scenario: Default skip distances

- **WHEN** a listener has no applicable skip preferences
- **THEN** the player SHALL skip 15 seconds back and 30 seconds forward for spoken-word media and 10 seconds each way for other media

#### Scenario: Upgrade a legacy skip choice

- **WHEN** a profile with a legacy 45-second skip sets a 15-second backward skip
- **THEN** the player SHALL skip 15 seconds back and 45 seconds forward unless a collection override applies

#### Scenario: Consistent web transport

- **WHEN** a listener uses a skip button, keyboard shortcut or Media Session skip action
- **THEN** the player SHALL use the resolved distance for that direction

### Requirement: Smart rewind after pause

On resume from a pause of the current item, spoken-word playback SHALL rewind by two seconds when `0 < pausedMS < 10000`, five seconds from 10 seconds to under five minutes, 15 seconds from five minutes to under one hour, and 30 seconds from one hour onward. The resulting position SHALL be at or after the beginning of the item. The profile preference SHALL default to enabled and allow the listener to disable it.

#### Scenario: Resume after a ten-minute pause

- **WHEN** spoken-word playback resumes ten minutes after pausing at 90 seconds
- **THEN** playback SHALL resume at 75 seconds

#### Scenario: Resume near the start

- **WHEN** spoken-word playback resumes ten minutes after pausing at five seconds
- **THEN** playback SHALL resume at the beginning of the item

#### Scenario: Resume with smart rewind disabled

- **WHEN** playback resumes with smart rewind disabled or the current media is outside the spoken-word category
- **THEN** the player SHALL keep the existing resume position
