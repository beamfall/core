## ADDED Requirements

### Requirement: Video location stripping in photo Libraries

While `stripPhotoMetadata` is on, the direct byte route and the bulk photo export SHALL remove
location and device metadata (`©xyz`, `loci`, XMP, sensitive `mdta` values, sensitive `mebx` sample
items) from QuickTime and MP4 files that are a Live Photo's motion part or a video-class Media in a
photo Library. Videos in other Libraries SHALL be unchanged.

#### Scenario: Live Photo motion part with a location

- **WHEN** the setting is on and a Live Photo's `.mov` motion part carries `©xyz` and a mebx
  location track
- **THEN** the served and exported motion part has the same length, no location bytes, and
  unchanged video samples

#### Scenario: Video outside a photo Library

- **WHEN** the setting is on and a video-class Media in a Library whose plugin does not declare the
  image class is served
- **THEN** its bytes are the original bytes

### Requirement: Video location stripping keeps the file layout

The video location rewrite SHALL keep the file length and the offset of every byte it does not
blank, so sample tables stay valid and Range requests stay exact, and SHALL refuse a movie it
cannot parse instead of serving or exporting it.

#### Scenario: Unparseable movie while stripping

- **WHEN** the setting is on and a movie that must be stripped is truncated, compressed (`cmov`) or
  fragmented with a location track
- **THEN** the byte route answers 404 and the export fails without writing the file
