## ADDED Requirements

### Requirement: Copy-video BANDWIDTH is a measured segment peak

The server SHALL advertise copy-video HLS BANDWIDTH from a measured per-segment peak bound to the
source content fingerprint and algorithm version. It SHALL NOT advertise a fixed ladder-derived value
for copied video, and SHALL omit AVERAGE-BANDWIDTH unless measured for the served variant.

#### Scenario: VBR source with an oversized keyframe-bounded segment

- **WHEN** a copied source has a segment above 200 Mbit/s
- **THEN** the playbackInfo rung and the HTTP master advertise at least that measured peak, identically

### Requirement: Absent or untrusted evidence never copies

When evidence is missing, stale, zero, negative or overflowing, the server SHALL choose a bounded
transcode or refuse; it SHALL NOT copy video under a guessed bandwidth.

#### Scenario: Source replaced after the scan

- **WHEN** the file's fingerprint no longer matches the stored fact
- **THEN** the decision does not use copy-video
