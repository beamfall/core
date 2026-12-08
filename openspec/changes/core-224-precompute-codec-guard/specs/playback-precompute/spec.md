## ADDED Requirements

### Requirement: Precompute metadata matches the implemented encoder

The server SHALL accept a precomputed video rendition request only when its codec
is exactly `h264`, the codec produced by the precompute generator and declared by
its master playlist. It SHALL reject every other codec before enqueueing work or
publishing rendition state.

#### Scenario: Initialization section is verified before publication

- **WHEN** a rendition is about to be published
- **THEN** the server reads the fMP4 initialization section through one bounded rooted file descriptor
- **AND** fails closed unless it contains exactly one `moov`, one video track and one H.264
  VisualSampleEntry whose declared entry count is exact and whose single `avcC`
  record contains structurally valid SPS and PPS parameter sets

#### Scenario: Supported codec

- **WHEN** a precompute request names `h264`
- **THEN** the request may proceed through the existing validation and job flow

#### Scenario: Unsupported codec

- **WHEN** a precompute request names `hevc`, an unknown codec, or a differently
  cased spelling
- **THEN** validation rejects it before enqueueing a job

#### Scenario: Generator emits a different codec

- **GIVEN** an H.264 request and an already Ready rendition
- **WHEN** staged verification fails because the initialization section is
  absent, malformed, ambiguous or names a non-H.264 video sample entry
- **THEN** publication is rejected and staging is removed
- **AND** a prior Ready artifact remains selected only while its source
  fingerprint, job lease and encrypted-library revocation state are current
