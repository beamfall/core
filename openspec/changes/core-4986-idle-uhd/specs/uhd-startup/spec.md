## ADDED Requirements

### Requirement: Prepare UHD playback on idle focus

The system SHALL reduce initial waiting for UHD on-demand transcodes. Allow an authenticated live UHD request to prepare a short buffer only with no active playback or transcodes. Decline concurrent attempts and unknown activity. Preserve normal playback admission.

#### Scenario: Start a UHD stream

- **WHEN** an authorized preparation request arrives while another stream is active
- **THEN** the server MUST refuse preparation without starting an encoder
