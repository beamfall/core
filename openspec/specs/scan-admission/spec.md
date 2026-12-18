# scan-admission Specification

## Purpose

Keep folder scans within the media classes declared by each plugin and use embedded episode tags when cataloguing local podcasts.

## Requirements

### Requirement: Scan only declared media classes
The scanner SHALL exclude positively identified audio or video outside the active bundle's declared classes before importing or grouping it. Video takes precedence over a soundtrack. An absent declaration or inconclusive probe SHALL retain existing fallback behavior. Skipping a file SHALL preserve its prior catalogue row.

#### Scenario: Mixed folder
- **WHEN** a folder in an audio library contains two audio parts and a video with a soundtrack
- **THEN** only the audio files participate in grouping and import

#### Scenario: Existing file changes class
- **WHEN** a previously imported path now probes as an unsupported class
- **THEN** the previous row remains present and the new bytes are not imported

### Requirement: Local episode metadata
The server SHALL activate the Podcasts parser and hydration mapper for local files in active Podcasts libraries.

#### Scenario: Tagged local episode
- **WHEN** embedded episode tags disagree with filename hints
- **THEN** tag title, show and ordinals take precedence and repeat scans do not duplicate the item
