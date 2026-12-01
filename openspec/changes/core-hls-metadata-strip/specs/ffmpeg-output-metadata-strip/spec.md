## ADDED Requirements

### Requirement: Client-bound FFmpeg output carries no location or device metadata

Every FFmpeg command whose output is sent to a client (HLS renditions, pipe transcodes and
renditions, preview sample clips and offline pack downloads) SHALL NOT copy the source's global
metadata or chapters, and SHALL delete per-stream location, device and capture-time tags. It SHALL
keep per-stream `language`, `title` and `handler_name` tags.

#### Scenario: Phone video streamed over HLS

- **WHEN** a client streams a QuickTime video whose container holds `location` and
  `com.apple.quicktime.location.ISO6709` tags and whose audio track is tagged `language=spa`
- **THEN** the HLS `init.mp4` holds no location, make, model or creation time tag
- **AND** its audio track is still tagged `language=spa`

#### Scenario: Offline pack download

- **WHEN** an offline pack transcodes a GPS-tagged video
- **THEN** the downloaded MP4 holds no location or device tag

### Requirement: Library conversions keep the owner's metadata

A managed-file conversion, which replaces the owner's Library file, SHALL keep the source's
metadata.

#### Scenario: Owner converts a phone video

- **WHEN** the owner converts a GPS-tagged video with a conversion preset
- **THEN** the FFmpeg command does not disable metadata copying
