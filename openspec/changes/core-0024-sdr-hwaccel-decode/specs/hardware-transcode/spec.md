## ADDED Requirements

### Requirement: SDR sources decode on the device only after a verified probe

For an 8-bit SDR h264, hevc or av1 source, the server SHALL decode on the hardware device only
when the SDR device-decode probe for that backend, codec and FFmpeg build reports `working`. Any
other verdict SHALL keep the software decode argv.

#### Scenario: Verified decoder

- **WHEN** the device decode of the sample matches the software control
- **THEN** the probe reports `working` and new transcodes of that codec decode on the device

#### Scenario: VideoToolbox stays on the device

- **WHEN** a VideoToolbox transcode of a verified SDR source starts
- **THEN** decode, scale and encode use VideoToolbox frames without a download to system memory

### Requirement: The SDR decode probe runs the shipped chain against a software control

The probe SHALL run the transcode's own device input options and filters on an encoded sample and
compare the picture with a software decode of the same sample. A device leg that fails, times
out, or returns a short or different frame SHALL report `configured-but-failed`. A sample or
control that cannot be produced SHALL report `unavailable`.

#### Scenario: Device leg fails

- **WHEN** the device leg exits with an error
- **THEN** the probe reports `configured-but-failed` and the transcode decodes in software
