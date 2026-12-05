## ADDED Requirements

### Requirement: Precompute metadata matches the implemented encoder

The server SHALL accept a precomputed video rendition request only when its codec
is exactly `h264`, the codec produced by the precompute generator and declared by
its master playlist. It SHALL reject every other codec before enqueueing work or
publishing rendition state. Before publication it SHALL inspect the bounded fMP4
initialization section and fail closed unless its video sample entry is H.264.

#### Scenario: Supported codec

- **WHEN** a precompute request names `h264`
- **THEN** the request may proceed through the existing validation and job flow

#### Scenario: Unsupported codec

- **WHEN** a precompute request names `hevc`, an unknown codec, or a differently
  cased spelling
- **THEN** validation rejects it before enqueueing a job

#### Scenario: Generator emits a different codec

- **GIVEN** an H.264 request and an already Ready rendition
- **WHEN** the staged output's bounded fMP4 initialization section names a
  non-H.264 video sample entry
- **THEN** publication is rejected, staging is removed, and the prior Ready
  artifact remains selected
