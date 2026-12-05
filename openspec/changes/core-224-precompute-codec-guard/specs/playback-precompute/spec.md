## ADDED Requirements

### Requirement: Precompute metadata matches the implemented encoder

The server SHALL accept a precomputed video rendition request only when its codec
is exactly `h264`, the codec produced by the precompute generator and declared by
its master playlist. It SHALL reject every other codec before enqueueing work or
publishing rendition state.

#### Scenario: Supported codec

- **WHEN** a precompute request names `h264`
- **THEN** the request may proceed through the existing validation and job flow

#### Scenario: Unsupported codec

- **WHEN** a precompute request names `hevc`, an unknown codec, or a differently
  cased spelling
- **THEN** validation rejects it before enqueueing a job
